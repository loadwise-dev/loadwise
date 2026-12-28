package sharedmisc_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type scannedFS struct {
	vfs.FS
	program *rule.Program
}

func (files *scannedFS) LoadwiseProgram() *rule.Program { return files.program }
func (files *scannedFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }

// A file named explicitly from outside the scan folder, with no manifest above it, keeps its folder's test exemption.
func TestMarkerlessFilesOutsideTheScanFolderKeepTestExemptions(t *testing.T) {
	const root = "/loadwise-markerless-source-fixture"
	files := &scannedFS{FS: vfstest.FromMap(map[string]string{root + "/e2e/service/package.json": "{}"}, true)}
	scan := &rule.Scan{CurrentDirectory: "/repo"}
	files.program = &rule.Program{Scan: scan, FS: files}
	context := &rule.Context{Scan: scan, Program: files.program}
	for file, exempt := range map[string]bool{
		root + "/src/request.ts":             false,
		root + "/e2e/setup.ts":               true,
		root + "/e2e/service/src/request.ts": false,
	} {
		kind := sharedmisc.TestPathKindInProjectOf(context, file, func(name string) string {
			return requestnode.TestRelativePath(files, name)
		})
		if (kind != sharedmisc.TestPathNone) != exempt {
			t.Errorf("%s: %q", file, kind)
		}
	}
}
