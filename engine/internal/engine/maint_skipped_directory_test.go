package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestAnUnlistedDirectoryIsReportedAndKeepsUnusedDependenciesUnjudged(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"package.json": `{"name":"sample","private":true,"dependencies":{"left-pad":"^1.0.0"}}`,
		"index.ts":     "export const value = 1;\n",
		// Only an installed package can be judged unused.
		"node_modules/left-pad/package.json": `{"name":"left-pad"}`,
	}
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	scan := func(skips []model.SkippedFile, changed []string) (unused int, skipped int) {
		request := protocol.MaintRequest{Root: root, Inventory: []string{"index.ts", "package.json"}, ChangedFiles: changed}
		linked := false
		request.InventorySkips, request.InventorySkippedLink = skips, &linked
		request.Policy.Limits.LargeClassMembers = 30
		request.Policy.Limits.LargeModuleLines = 600
		request.Policy.Limits.LongParameterCount = 5
		encoded, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		reply := runReplies(t, &protocol.Request{Version: protocol.Version, CurrentDirectory: root,
			Scans: []protocol.ScanRequest{{Kind: "maint", Payload: encoded}}})[1]
		var result struct {
			Findings     []struct{ RuleID string }
			SkippedFiles []model.SkippedFile
		}
		if err := json.Unmarshal(reply.Result, &result); err != nil {
			t.Fatalf("%+v: %v", reply, err)
		}
		for _, finding := range result.Findings {
			if finding.RuleID == "unused-dependency" {
				unused++
			}
		}
		return unused, len(result.SkippedFiles)
	}
	if unused, _ := scan(nil, nil); unused != 1 {
		t.Fatalf("complete listing: %d unused dependencies", unused)
	}
	skips := []model.SkippedFile{{File: "locked", Reason: "Could not list directory (EACCES)"}}
	for name, changed := range map[string][]string{"full": nil, "changed files": {"index.ts"}} {
		if unused, skipped := scan(skips, changed); unused != 0 || skipped != 1 {
			t.Errorf("%s: %d unused dependencies, %d skipped", name, unused, skipped)
		}
	}
}
