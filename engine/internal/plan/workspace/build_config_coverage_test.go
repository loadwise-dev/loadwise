package workspace

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWorkspaceBuildConfigsStayInsideSelectedPackage(t *testing.T) {
	files := typedPackage(map[string]string{
		"pnpm-workspace.yaml": "packages:\n  - packages/*\n",
		"packages/ui/package.json": `{"name":"ui","scripts":{
			"build":"tsdown browser/index.ts --tsconfig=./browser/tsconfig.json",
			"build:shared":"tsdown src/index.ts --tsconfig src/tsconfig.json --dts",
			"build:node":"tsdown src/node/index.ts --tsconfig 'src/node/tsconfig.json'",
			"build:duplicate":"tsdown src/index.ts --tsconfig ./src/tsconfig.json"
		}}`,
		"packages/ui/browser/tsconfig.json":  strictTsconfig,
		"packages/ui/browser/index.ts":       quietSource,
		"packages/ui/src/tsconfig.json":      `{"include":[".","../../other"]}`,
		"packages/ui/src/index.ts":           quietSource,
		"packages/ui/src/node/tsconfig.json": strictTsconfig,
		"packages/ui/src/node/index.ts":      quietSource,
	}, "packages/other", "other")
	root := monorepo(t, files)
	options := Options{Project: ".", Workspaces: []string{"ui"}, Lister: newSystemLister(root)}
	source, err := DiscoverSource(root, options, []string{"perf", "rel"})
	if err != nil {
		t.Fatal(err)
	}
	if source.ScriptsLeftOut || len(source.StandaloneExcluded) != 0 || len(source.StandaloneFiles) != 0 {
		t.Fatalf("unexpected coverage gap or fallback: excluded %v, standalone %v, notes %v", source.StandaloneExcluded, source.StandaloneFiles, source.Notes)
	}
	var configs []string
	for _, entry := range source.Entries {
		config := relativePosix(root, entry.Config)
		configs = append(configs, config)
		if entry.Scope != filepath.Dir(entry.Config) {
			t.Errorf("%s scope = %q, want config directory", config, entry.Scope)
		}
	}
	slices.Sort(configs)
	want := []string{"packages/ui/browser/tsconfig.json", "packages/ui/src/node/tsconfig.json", "packages/ui/src/tsconfig.json"}
	if !slices.Equal(configs, want) {
		t.Errorf("configs = %v, want %v", configs, want)
	}
}

func TestWorkspaceBuildConfigsKeepUnclaimedSourcesIncomplete(t *testing.T) {
	files := typedPackage(map[string]string{
		"pnpm-workspace.yaml": "packages:\n  - packages/*\n",
		"packages/ui/package.json": `{"name":"ui","scripts":{
			"build:shared":"tsdown shared/index.ts --tsconfig shared/tsconfig.json",
			"build:outside":"tsdown ../other/index.ts --tsconfig ../other/tsconfig.json",
			"build:dynamic":"tsdown dynamic/index.ts --tsconfig $TARGET/tsconfig.json",
			"test":"tsdown tools/index.ts --tsconfig tools/tsconfig.json"
		}}`,
	}, "packages/other", "other")
	for _, folder := range []string{"shared", "dynamic", "tools", "unused"} {
		files["packages/ui/"+folder+"/tsconfig.json"] = strictTsconfig
		files["packages/ui/"+folder+"/index.ts"] = quietSource
	}
	root := monorepo(t, files)
	options := Options{Project: ".", Workspaces: []string{"ui"}, Lister: newSystemLister(root)}
	source, err := DiscoverSource(root, options, []string{"perf", "rel"})
	if err != nil {
		t.Fatal(err)
	}
	if len(source.Entries) != 1 || relativePosix(root, source.Entries[0].Config) != "packages/ui/shared/tsconfig.json" {
		t.Fatalf("unexpected build entries %v", source.Entries)
	}
	excluded := relativeTo(root, source.StandaloneExcluded)
	slices.Sort(excluded)
	want := []string{"packages/ui/dynamic/index.ts", "packages/ui/tools/index.ts", "packages/ui/unused/index.ts"}
	if !source.ScriptsLeftOut || !slices.Equal(excluded, want) {
		t.Errorf("incomplete = %t, excluded = %v, want true and %v", source.ScriptsLeftOut, excluded, want)
	}
	options.Fix = true
	if _, err := DiscoverSource(root, options, []string{"perf"}); err == nil || !strings.Contains(err.Error(), "missing a source config") {
		t.Errorf("expected incomplete workspace to block fixes, got %v", err)
	}
}
