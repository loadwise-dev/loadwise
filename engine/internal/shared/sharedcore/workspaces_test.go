package sharedcore

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestWorkspacePatternCasing(t *testing.T) {
	const root = "/repo"
	const web = "/repo/packages/Web"
	for _, sensitive := range []bool{false, true} {
		fileSystem := vfstest.FromMap(map[string]string{web + "/package.json": "{}"}, sensitive)
		paths := packageDirectories(fileSystem, root, []string{"packages/*", "packages/web"}, "", nil)
		if !slices.Equal(paths, []string{web}) {
			t.Errorf("case-sensitive %v, overlapping paths = %q", sensitive, paths)
		}
		paths = packageDirectories(fileSystem, root, []string{"packages/*", "!packages/web"}, "", nil)
		var want []string
		if sensitive {
			want = []string{web}
		}
		if !slices.Equal(paths, want) {
			t.Errorf("case-sensitive %v, excluded paths = %q, want %q", sensitive, paths, want)
		}
	}
}

func TestMissingPackageBase(t *testing.T) {
	for _, testCase := range []struct {
		message   *diagnostics.Message
		base      string
		tolerated bool
	}{
		{diagnostics.File_0_not_found, "@org/tsconfig/base.json", true},
		{diagnostics.File_0_not_found, "./.wxt/tsconfig", true},
		{diagnostics.File_0_not_found, "./base", false},
		{diagnostics.Cannot_read_file_0, "/repo/app/.svelte-kit/tsconfig.json", true},
		{diagnostics.Cannot_read_file_0, "/repo/app/tsconfig.base.json", false},
	} {
		_, tolerated := MissingPackageBase(ast.NewCompilerDiagnostic(testCase.message, testCase.base), "/repo/app")
		if tolerated != testCase.tolerated {
			t.Errorf("MissingPackageBase(%q) = %v", testCase.base, tolerated)
		}
	}
}
