package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMaintPreviewRequiresCompleteSnapshot(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{
		"/project/package.json": `{"private":true}`,
		"/project/owner.ts":     "private search() {}",
		"/project/globals.d.ts": "declare const searcher: number",
	}, true)
	files := &kindFS{scanFS: newScanFS(disk)}
	files.ReadFile("/project/owner.ts")
	request := protocol.MaintRequest{Root: "/project", Inventory: []string{"owner.ts", "owner.ts", "globals.d.ts"}}
	finding := rule.NewFinding("owner.ts", 1, 9, "long-parameter-list", "")
	findings := []*rule.Finding{finding, finding}
	if got := identifierWitnesses(files, &request, findings); got != nil {
		t.Fatal("a declaration never read during the scan must force a fresh lookup")
	}
	files.ReadFile("/project/globals.d.ts")
	want := [][2]any{{"search", []string{"owner.ts", "globals.d.ts"}}}
	if got := identifierWitnesses(files, &request, findings); !reflect.DeepEqual(got, want) {
		t.Fatalf("repeated files and repeated names: got %v, want %v", got, want)
	}
	for len(findings) <= maxPreviewAnchors {
		findings = append(findings, finding)
	}
	if got := identifierWitnesses(files, &request, findings); got != nil {
		t.Fatal("too many candidate locations must fall back")
	}
}

func TestMaintPreviewWitnessesAcrossParts(t *testing.T) {
	texts := map[string]string{"/project/package.json": `{"private":true}`, "/project/owner.ts": "private search() {}"}
	inventory := []string{"owner.ts"}
	for index := range 4 * witnessFilesPerPart {
		file := fmt.Sprintf("file%d.ts", index)
		texts["/project/"+file] = ""
		if index%witnessFilesPerPart == witnessFilesPerPart-1 || index == 3*witnessFilesPerPart+7 {
			texts["/project/"+file] = "search"
		}
		inventory = append(inventory, file)
		if index == 2*witnessFilesPerPart-24 {
			// The first witness again, in the second part.
			inventory = append(inventory, fmt.Sprintf("file%d.ts", witnessFilesPerPart-1))
		}
	}
	files := &kindFS{scanFS: newScanFS(vfstest.FromMap(texts, true))}
	for name := range texts {
		files.ReadFile(name)
	}
	finding := rule.NewFinding("owner.ts", 1, 9, "long-parameter-list", "")
	request := protocol.MaintRequest{Root: "/project", Inventory: inventory[1:]}
	want := [][2]any{{"search", []string{fmt.Sprintf("file%d.ts", witnessFilesPerPart-1), fmt.Sprintf("file%d.ts", 2*witnessFilesPerPart-1)}}}
	if got := identifierWitnesses(files, &request, []*rule.Finding{finding}); !reflect.DeepEqual(got, want) {
		t.Fatalf("witnesses = %v, want %v", got, want)
	}
	request.Inventory = append(inventory[1:], "unread.ts")
	if got := identifierWitnesses(files, &request, []*rule.Finding{finding}); got != nil {
		t.Fatal("a file in the last part that was never read must force a fresh lookup")
	}
}

func maintPreviewResult(t *testing.T, root string, inventory []string, options map[string]any) map[string]json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"root": root, "inventory": inventory, "workerLimit": 2, "options": options,
		"policy": map[string]any{"limits": map[string]int{
			"largeClassMembers": 30, "largeModuleLines": 600, "longParameterCount": 2,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reply := runReplies(t, &protocol.Request{
		Version: protocol.Version, CurrentDirectory: root,
		Scans: []protocol.ScanRequest{{Kind: "maint", Payload: payload}},
	})[1]
	var result map[string]json.RawMessage
	if reply.Kind != "scan" || json.Unmarshal(reply.Result, &result) != nil {
		t.Fatalf("maint scan: %+v", reply)
	}
	return result
}

func TestMaintPreviewIdentifiers(t *testing.T) {
	root := t.TempDir()
	write := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"private":true}`)
	write("app.ts", "\uFEFFexport class App {\r\n private render(a,b,c) {}\r\n /* 😀 */ private onlyHere(a,b,c) {}\r\n}")
	write("consumer.d.ts", "declare const prerendered: boolean;")
	write("extra.mjs", "// render\n")
	inventory := []string{"app.ts", "consumer.d.ts", "extra.mjs", "package.json"}
	legacy := maintPreviewResult(t, root, inventory, map[string]any{"indexIdentifiers": true})
	if legacy["identifierIndex"] == nil || legacy["identifierWitnesses"] != nil {
		t.Fatal("ordinary index request did not return the original full index")
	}
	options := map[string]any{"indexIdentifiers": true, "previewIdentifiers": true}
	preview := maintPreviewResult(t, root, inventory, options)
	if preview["identifierIndex"] != nil {
		t.Fatal("preview also returned the full index")
	}
	want := `[["render",["app.ts","consumer.d.ts"]],["onlyHere",["app.ts"]]]`
	if got := string(preview["identifierWitnesses"]); got != want {
		t.Fatalf("witnesses = %s, want %s", got, want)
	}
	delete(legacy, "identifierIndex")
	delete(preview, "identifierWitnesses")
	if !reflect.DeepEqual(legacy, preview) {
		t.Fatal("the preview changed the report")
	}
	checkFallback := func(reason string, settings map[string]any) {
		t.Helper()
		if result := maintPreviewResult(t, root, inventory, settings); result["identifierWitnesses"] != nil {
			t.Fatalf("returned compact matches despite %s", reason)
		}
	}
	checkFallback("no index requested", map[string]any{"previewIdentifiers": true})
	checkFallback("partial scope", map[string]any{
		"indexIdentifiers": true, "previewIdentifiers": true, "inScope": map[string]bool{"app.ts": true},
	})
	write("consumer.d.ts", "\xFF\xFE/\x00/\x00")
	checkFallback("UTF-16 declaration", options)
	write("consumer.d.ts", "// \xFF")
	checkFallback("invalid UTF-8 declaration", options)
	write("consumer.d.ts", "")
	write("extra.mjs", "const invalid = ;")
	checkFallback("a skipped source", options)
	write("extra.mjs", "")
	write("package.json", `{"private":false}`)
	checkFallback("public package", options)
}
