package architecture

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type failingGraphFS struct{ vfs.FS }

func (files failingGraphFS) ReadFile(path string) (string, bool) {
	if strings.HasSuffix(path, "source05.ts") {
		panic("synthetic graph failure")
	}
	return files.FS.ReadFile(path)
}

func TestPackageGraphPropagatesWorkerPanic(t *testing.T) {
	sources := map[string]string{}
	for index := range 16 {
		sources[fmt.Sprintf("/proj/source%02d.ts", index)] = "export const loaded = true"
	}
	files := failingGraphFS{vfstest.FromMap(sources, true)}
	defer func() {
		if got := recover(); got != "synthetic graph failure" {
			t.Errorf("caller caught %v", got)
		}
	}()
	buildPackageImportGraph(files, "/proj")
}
