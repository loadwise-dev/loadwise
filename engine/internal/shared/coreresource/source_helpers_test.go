package coreresource

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type ignoreSourceFS struct {
	vfs.FS
	program *rule.Program
	probes  int
}

func (files *ignoreSourceFS) LoadwiseProgram() *rule.Program { return files.program }

func (files *ignoreSourceFS) FileExists(path string) bool {
	files.probes++
	return files.FS.FileExists(path)
}

func TestIsIgnoredSourceCacheScope(test *testing.T) {
	const sourcePath = "/repo/tests/example.ts"
	const reportedPath = "src/example.ts"
	options := ast.SourceFileParseOptions{FileName: sourcePath, Path: sourcePath}
	source := parser.ParseSourceFile(options, "export const answer = 42", core.ScriptKindTS)
	generated := parser.ParseSourceFile(options, "// @generated\nexport const answer = 42", core.ScriptKindTS)
	files := &ignoreSourceFS{FS: vfstest.FromMap(map[string]string{sourcePath: source.Text()}, true)}
	// Leave Scan unset so the project path helper's own probe cache cannot hide repeated work.
	files.program = &rule.Program{FS: files}
	if IsIgnoredSource(files, source, reportedPath) || files.probes == 0 {
		test.Fatal("a file outside a project should use its reported path and base name")
	}
	probes := files.probes
	if IsIgnoredSource(files, source, reportedPath) || files.probes != probes {
		test.Error("repeated checks of the same source should reuse the decision")
	}
	if !IsIgnoredSource(files, source, "vendor/example.ts") || IsIgnoredSource(files, source, reportedPath) {
		test.Error("the reported path affects whether the source is vendored")
	}
	if !IsIgnoredSource(files, generated, reportedPath) || IsIgnoredSource(files, source, reportedPath) {
		test.Error("different source trees at the same path can have different generated headers")
	}
	overlay := &ignoreSourceFS{
		FS:      vfstest.FromMap(map[string]string{sourcePath: source.Text(), "/repo/package.json": "{}"}, true),
		program: files.program,
	}
	if !IsIgnoredSource(overlay, source, reportedPath) || IsIgnoredSource(files, source, reportedPath) {
		test.Error("a different file system may change which project owns the source")
	}
	files.FS = overlay.FS
	files.program = &rule.Program{FS: files}
	if !IsIgnoredSource(files, source, reportedPath) {
		test.Error("the new program owns tests/example.ts and must recompute the decision")
	}
	if !IsIgnoredSource(files.FS, source, reportedPath) {
		test.Error("standalone checks must still classify project-relative test paths")
	}
}

func TestVendoredFolder(test *testing.T) {
	cases := map[string]bool{
		"src/vendor/a.js":     true,
		"Vendors/a.js":        true,
		"a/third-party/x.ts":  true,
		"third_party/x.ts":    true,
		"public/ASSETS/x.js":  true,
		"compiled/x.js":       true,
		"src/revendor/a.js":   false,
		"src/vendorish/a.js":  false,
		"src/compiled-a/x.js": false,
		"assets.ts":           false,
	}
	for path, expected := range cases {
		if VendoredFolder.Test(path) != expected {
			test.Errorf("VendoredFolder.Test(%q) != %v", path, expected)
		}
	}
}

func TestOperatorKinds(test *testing.T) {
	if !IsAssignmentOperator(ast.KindEqualsToken) || !IsAssignmentOperator(ast.KindCaretEqualsToken) {
		test.Error("assignment range must include = and ^=")
	}
	if IsAssignmentOperator(ast.KindEqualsEqualsToken) || IsAssignmentOperator(ast.KindPlusToken) {
		test.Error("== and + are not assignments")
	}
	if !IsEqualityOperator(ast.KindExclamationEqualsToken) || IsEqualityOperator(ast.KindLessThanToken) {
		test.Error("equality operators")
	}
	if !IsNegatedEquality(ast.KindExclamationEqualsEqualsToken) || IsNegatedEquality(ast.KindEqualsEqualsToken) {
		test.Error("negated equality")
	}
}
