package analysismodule

import (
	"fmt"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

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
