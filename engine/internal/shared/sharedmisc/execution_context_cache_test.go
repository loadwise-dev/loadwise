package sharedmisc

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type executionJobFS struct {
	vfs.FS
	program *rule.Program
	probes  int
}

func (files *executionJobFS) LoadwiseProgram() *rule.Program { return files.program }

func (files *executionJobFS) FileExists(path string) bool {
	files.probes++
	return files.FS.FileExists(path)
}

func TestExecutionFilesSharedByProgram(t *testing.T) {
	const source = "/repo/tests/pkg/a.ts"
	files := &executionJobFS{FS: vfstest.FromMap(map[string]string{
		"/repo/package.json": `{"dependencies":{"next":"1"}}`,
		source:               "",
	}, true)}
	scan := &rule.Scan{CurrentDirectory: "/repo"}
	files.program = &rule.Program{Scan: scan, FS: files}
	context := &rule.Context{Scan: scan, Program: files.program}
	if TestPathKindInProject(files, source, nil) != TestPathTestDirectory || !PackageUsesNext(files, source) {
		t.Fatal("expected the original workspace and manifest")
	}
	probes := files.probes
	if TestPathKindInProjectOf(context, source, nil) != TestPathTestDirectory ||
		TestPathKindInProject(files, source, nil) != TestPathTestDirectory ||
		WorkspaceScopedPath(files, source, nil) != "tests/pkg/a.ts" || !PackageUsesNext(files, source) ||
		files.probes != probes {
		t.Fatal("the context and the job file system should reuse workspace probes")
	}

	files.FS = vfstest.FromMap(map[string]string{
		"/repo/package.json":           `{"dependencies":{"next":"1"}}`,
		"/repo/tests/pkg/package.json": "{}",
		source:                         "",
	}, true)
	files.program = &rule.Program{Scan: &rule.Scan{CurrentDirectory: "/repo"}, FS: files}
	if TestPathKindInProject(files, source, nil) != TestPathNone || PackageUsesNext(files, source) {
		t.Fatal("a new scan should see the nested project's own manifest")
	}
}

func TestExecutionFilesKeepFallbacksLocal(t *testing.T) {
	const source = "/unowned/a.ts"
	files := &executionJobFS{FS: vfstest.FromMap(map[string]string{source: ""}, true)}
	files.program = &rule.Program{Scan: &rule.Scan{CurrentDirectory: "/repo"}, FS: files}
	if TestPathKindInProject(files, source, func(string) string { return "tests/a.ts" }) != TestPathTestDirectory ||
		TestPathKindInProject(files, source, func(string) string { return "src/a.ts" }) != TestPathNone {
		t.Fatal("a markerless path must use the current caller's fallback")
	}

	files.program = nil
	if PackageUsesNext(files, source) {
		t.Fatal("expected no manifest")
	}
	files.FS = vfstest.FromMap(map[string]string{
		"/unowned/package.json": `{"dependencies":{"next":"1"}}`,
		source:                  "",
	}, true)
	if !PackageUsesNext(files, source) {
		t.Fatal("an untracked file system must read the current snapshot")
	}
}

func TestExecutionFilesDoNotShareAcrossOverlaysOrCompilerPrograms(t *testing.T) {
	const source = "/repo/a.ts"
	files := &executionJobFS{FS: vfstest.FromMap(map[string]string{"/repo/package.json": "{}"}, true)}
	files.program = &rule.Program{Scan: &rule.Scan{CurrentDirectory: "/repo"}, FS: files, TS: &compiler.Program{}}
	overlay := &executionJobFS{
		FS:      vfstest.FromMap(map[string]string{"/repo/package.json": `{"dependencies":{"next":"1"}}`}, true),
		program: files.program,
	}
	if PackageUsesNext(files, source) || !PackageUsesNext(overlay, source) {
		t.Fatal("an overlay may expose a different package manifest")
	}
	cache := executionFilesForFS(files, files.program.TS)
	if cache != executionFilesForFS(files, nil) || cache == executionFilesForFS(files, &compiler.Program{}) {
		t.Fatal("only the owning compiler's classifications belong in the program cache")
	}
}
