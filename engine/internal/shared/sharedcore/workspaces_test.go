package sharedcore

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestUnconfiguredFolderSourcesDistinguishesJSXFromDeclarations(t *testing.T) {
	t.Cleanup(scanservice.EnableGit())
	root := filepath.ToSlash(t.TempDir())
	for name, text := range map[string]string{
		"src/Card.d.tsx":      "export const Card = () => <div/>",
		"src/Label.d.jsx":     "export const Label = () => <label/>",
		"src/types.d.ts":      "",
		"src/types.d.cts":     "",
		"src/types.d.mts":     "",
		"child/tsconfig.json": "{}",
		"child/Hidden.d.tsx":  "",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := UnconfiguredFolderSources(osvfs.FS(), root, func(string) bool { return false })
	slices.Sort(got)
	if !slices.Equal(got, []string{root + "/src/Card.d.tsx", root + "/src/Label.d.jsx"}) {
		t.Errorf("unconfigured sources = %q", got)
	}
}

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
		{diagnostics.File_0_not_found, "./.wxt/owner's/tsconfig", true},
		{diagnostics.File_0_not_found, "./base", false},
		{diagnostics.Cannot_read_file_0, "/repo/app/.svelte-kit/tsconfig.json", true},
		{diagnostics.Cannot_read_file_0, "/repo/app/owner's/.svelte-kit/tsconfig.json", true},
		{diagnostics.Cannot_read_file_0, "/repo/app/tsconfig.base.json", false},
	} {
		base, tolerated := MissingPackageBase(ast.NewCompilerDiagnostic(testCase.message, testCase.base), "/repo/app")
		if tolerated != testCase.tolerated || tolerated && base != testCase.base {
			t.Errorf("MissingPackageBase(%q) = %q, %v", testCase.base, base, tolerated)
		}
	}
}
