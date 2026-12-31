package rootowners

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func TestMappedSpecifierRequiresDisjointPrefixAndSuffix(t *testing.T) {
	paths := tsconfig.NewObject()
	paths.Set("@/foo/*/bar", []any{"./src/*"})
	options := tsconfig.NewObject()
	options.Set("paths", paths)
	if mapsSpecifier(options, "@/foo/bar") || !mapsSpecifier(options, "@/foo//bar") || !mapsSpecifier(options, "@/foo/name/bar") {
		t.Fatal("a wildcard can be empty but cannot reuse the prefix's final slash")
	}
}

func TestInnermostConfigFolderOwnsASharedRootAndUnownedRootsStayWithEveryConfig(t *testing.T) {
	repository := t.TempDir()
	at := func(name string) string { return filepath.Join(repository, filepath.FromSlash(name)) }
	core, app, shared, nested := at("core/src/index.ts"), at("app/src/main.ts"), at("shared/util.ts"), at("app/nested/deep.ts")
	appConfig, coreConfig, nestedConfig, rootConfig := at("app/tsconfig.json"), at("core/tsconfig.json"), at("app/nested/tsconfig.json"), at("tsconfig.json")
	roots := map[string][]string{
		appConfig: {app, core, shared, nested}, coreConfig: {core}, nestedConfig: {nested}, rootConfig: {app},
	}
	for _, file := range []string{core, app, shared, nested} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("export const value = 1;\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries := []workspace.ScanEntry{{Config: appConfig}, {Config: coreConfig}, {Config: nestedConfig},
		{Config: rootConfig, ExcludedRoots: map[string]bool{system.FileKey(app): true}}}
	analyzes := New(entries, func(config string) (*tsconfig.Parsed, error) {
		return &tsconfig.Parsed{FileNames: roots[config], Options: tsconfig.NewObject()}, nil
	}, func(file string) (string, bool) {
		text, err := os.ReadFile(file)
		return string(text), err == nil
	})

	for _, test := range []struct {
		config, file string
		analyzed     bool
	}{
		{appConfig, app, true},
		{rootConfig, app, false}, // an excluded root is not claimed
		{appConfig, core, false},
		{coreConfig, core, true},
		{appConfig, nested, false},
		{nestedConfig, nested, true},
		{appConfig, shared, true},
		{coreConfig, shared, true},
	} {
		if got := analyzes(test.config, test.file); got != test.analyzed {
			t.Errorf("%s analyzes %s: %v", test.config, test.file, got)
		}
	}
}
