package fix

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

func findingWithFix(id string, files ...string) *jsv.Object {
	finding := jsv.NewObject(jsv.Member{Key: "id", Value: id})
	if len(files) == 0 {
		return finding
	}
	changes := []any{}
	for _, file := range files {
		changes = append(changes, jsv.NewObject(jsv.Member{Key: "file", Value: file}))
	}
	finding.Set("fix", jsv.NewObject(jsv.Member{Key: "changes", Value: changes}))
	return finding
}

func TestInvalidTextSkipsOnlyItsOwnFile(t *testing.T) {
	root := t.TempDir()
	legacy := []byte("const caf\xe9 = 1;\n")
	for name, contents := range map[string][]byte{
		"legacy.ts": legacy, "other.ts": {0xff}, "safe.ts": []byte("const replaced = '\uFFFD';\n"),
	} {
		if err := os.WriteFile(filepath.Join(root, name), contents, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	access, err := fixwrite.NewProjectAccess([]string{root}, root)
	if err != nil {
		t.Fatal(err)
	}
	result := WithoutInvalidText([]*jsv.Object{
		findingWithFix("safe", "safe.ts"), findingWithFix("legacy", "legacy.ts"), findingWithFix("manual"),
		findingWithFix("shared", "safe.ts", "legacy.ts", "other.ts"), findingWithFix("created", "new.ts"),
		findingWithFix("outside", "../outside.ts"),
	}, access.ReadFile)

	kept := []string{}
	for _, finding := range result.Findings {
		kept = append(kept, finding.Str("id"))
	}
	if got := jsv.MustStringify(kept, 0); got != `["safe","manual","created","outside"]` {
		t.Errorf("kept %s", got)
	}
	if len(result.Refused) != 2 || result.Refused[0].Finding.Str("id") != "legacy" || result.Refused[1].Finding.Str("id") != "shared" {
		t.Errorf("refused %+v", result.Refused)
	}
	if len(result.Skipped) != 2 || result.Skipped[0].File != "legacy.ts" || result.Skipped[1].File != "other.ts" {
		t.Fatalf("skipped %+v", result.Skipped)
	}
	if reason := result.Skipped[0].Object().Str("reason"); reason != result.Refused[0].Reason || reason == "" {
		t.Errorf("reason %q", reason)
	}
	if contents, _ := os.ReadFile(filepath.Join(root, "legacy.ts")); string(contents) != string(legacy) {
		t.Errorf("the skipped file changed: %q", contents)
	}
}
