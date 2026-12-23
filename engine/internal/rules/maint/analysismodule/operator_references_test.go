package analysismodule

import (
	"fmt"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMarkdownReferencesAcrossFences(t *testing.T) {
	doc := "Instructions\r\n~~~sh\r\nnode first.js\r\ncd subdir\r\nnode ignored.js\r\n~~~\r\nRun `node last.js`"
	files := vfstest.FromMap(map[string]string{"/proj/README.md": doc}, true)
	known := jskit.NewSet("first.js", "ignored.js", "last.js")
	found := operatorReferences(files, "/proj", []string{"README.md"}, known, 1)
	if got := found.Commands.Values(); !slices.Equal(got, []string{"first.js", "last.js"}) {
		t.Fatalf("unexpected Markdown commands %v", got)
	}
}

func TestOperatorReferencesKeepInventoryOrderAcrossWorkers(t *testing.T) {
	files := map[string]string{"/proj/Dockerfile": `CMD ["node", "tools/run0.js"]`}
	inventory := []string{"Dockerfile"}
	scripts := []string{}
	want := []string{}
	for index := range 40 {
		script := fmt.Sprintf("tools/run%d.js", index)
		document := fmt.Sprintf("docs%02d.md", index)
		files["/proj/"+document] = "Run `node " + script + "`."
		inventory = append(inventory, document)
		scripts = append(scripts, script)
		want = append(want, script)
	}
	got := operatorReferences(vfstest.FromMap(files, true), "/proj", inventory, jskit.NewSet(scripts...), 8)
	if !slices.Equal(got.Commands.Values(), want) {
		t.Fatalf("commands = %v, want %v", got.Commands.Values(), want)
	}
}

func TestForEachInParallelReportsTheFirstFailureInOrder(t *testing.T) {
	defer func() {
		if failure := recover(); failure != 3 {
			t.Fatalf("recovered %v, want 3", failure)
		}
	}()
	forEachInParallel(20, 4, func(index int) {
		if index >= 3 {
			panic(index)
		}
	})
}
