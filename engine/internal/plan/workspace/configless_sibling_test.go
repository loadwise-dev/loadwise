package workspace

import (
	"slices"
	"testing"
)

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
