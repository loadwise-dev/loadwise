package workspace

import (
	"slices"
	"testing"
)

func TestConfiglessWorkspaceIncludesJSXWithDeclarationLikeNames(t *testing.T) {
	root := monorepo(t, map[string]string{
		"pnpm-workspace.yaml":         "packages:\n- 'packages/*'\n",
		"packages/ui/package.json":    `{"name":"ui"}`,
		"packages/ui/src/Card.d.tsx":  "export const Card = () => <div/>",
		"packages/ui/src/Label.d.jsx": "export const Label = () => <label/>",
		"packages/ui/src/types.d.ts":  "",
		"packages/ui/src/types.d.cts": "",
		"packages/ui/src/types.d.mts": "",
	})
	options := Options{Project: ".", Workspaces: []string{"ui"}, Lister: newSystemLister(root)}
	source, err := DiscoverSource(root, options, []string{"perf"})
	if err != nil {
		t.Fatal(err)
	}
	got := relativeTo(root, source.StandaloneFiles)
	slices.Sort(got)
	if !slices.Equal(got, []string{"packages/ui/src/Card.d.tsx", "packages/ui/src/Label.d.jsx"}) {
		t.Errorf("standalone sources = %v", got)
	}
}

func TestPerformanceIncludesConfiglessSiblingPackage(t *testing.T) {
	root := monorepo(t, map[string]string{
		"client/tsconfig.json":  strictTsconfig,
		"client/index.ts":       quietSource,
		"server/package.json":   `{"name":"server"}`,
		"server/src/index.js":   commonJsSource,
		"server/src/index.d.ts": "",
		"examples/package.json": `{}`,
		"examples/app.js":       commonJsSource,
		"loose/app.js":          commonJsSource,
	})
	source, err := DiscoverSource(root, Options{Project: ".", Lister: newSystemLister(root)}, []string{"perf"})
	if err != nil {
		t.Fatal(err)
	}
	if files := relativeTo(root, source.StandaloneFiles); !slices.Equal(files, []string{"server/src/index.js"}) {
		t.Fatalf("unexpected standalone sources %v", files)
	}
	if len(source.Entries) != 1 {
		t.Fatalf("unexpected entries %v", source.Entries)
	}
}
