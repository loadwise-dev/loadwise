package requestnode

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type projectPathFS struct {
	vfs.FS
	program *rule.Program
	probes  int
}

func (files *projectPathFS) LoadwiseProgram() *rule.Program { return files.program }
func (files *projectPathFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }

func (files *projectPathFS) FileExists(path string) bool {
	files.probes++
	return files.FS.FileExists(path)
}

func TestRelativeToProjectSharesJobProbes(t *testing.T) {
	const source = "/repo/Src/a.ts"
	scan := &rule.Scan{CurrentDirectory: "/repo"}
	files := &projectPathFS{FS: vfstest.FromMap(map[string]string{"/repo/package.json": "{}"}, false)}
	files.program = &rule.Program{Scan: scan, FS: files}
	if got := RelativeToProject(files, source, false); got != "Src/a.ts" {
		t.Fatalf("first path = %q", got)
	}
	probes := files.probes
	context := &rule.Context{Scan: scan, Program: files.program}
	if RelativeToProject(files, source, false) != "Src/a.ts" ||
		reviewPaths(context)("/repo/Src/b.ts", false) != "Src/b.ts" ||
		RelativeToProject(files, "Src/c.ts", false) != "Src/c.ts" ||
		files.probes != probes {
		t.Fatal("file and context lookups should reuse the same directory probes")
	}
	if got := RelativeToProject(files, "/repo/src/A.ts", false); got != "src/A.ts" {
		t.Fatalf("case-insensitive filesystem changed the spelling to %q", got)
	}
	probes = files.probes
	files.FS = vfstest.FromMap(map[string]string{"/repo/Src/tsconfig.json": "{}"}, false)
	files.program = &rule.Program{Scan: scan, FS: files}
	if got := RelativeToProject(files, source, false); got != "a.ts" || files.probes == probes {
		t.Fatalf("next job should probe the nested project, got %q", got)
	}
}

func TestRelativeToProjectKeepsStandalonePathsIndependent(t *testing.T) {
	const source = "/repo/src/a.ts"
	scan := &rule.Scan{CurrentDirectory: "/repo"}
	files := &projectPathFS{FS: vfstest.FromMap(map[string]string{}, true)}
	files.program = &rule.Program{Scan: scan, FS: files}
	if RelativeToProject(files, source, false) != "a.ts" || RelativeToProject(files, source, true) != "src/a.ts" {
		t.Fatal("markerless paths must honor each call's working directory fallback")
	}
	overlay := &projectPathFS{program: files.program, FS: vfstest.FromMap(map[string]string{"/repo/package.json": "{}"}, true)}
	if got := RelativeToProject(overlay, source, false); got != "src/a.ts" {
		t.Fatalf("overlay unexpectedly read the job's cached path %q", got)
	}
	if got := RelativeToProject(files.FS, source, false); got != "a.ts" {
		t.Fatalf("standalone filesystem returned %q", got)
	}

	custom := struct {
		*projectPathFS
		paths []string
	}{overlay, []string{source}}
	overlay.program = &rule.Program{Scan: scan, FS: custom}
	if got := RelativeToProject(custom, custom.paths[0], false); got != "src/a.ts" {
		t.Fatalf("non-comparable filesystem returned %q", got)
	}
}
