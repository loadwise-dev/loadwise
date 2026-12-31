package workspace

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
)

// A Vue or Svelte package often has no tsconfig.json; its components hold the application's scripts.
func TestConfiglessPackageChecksItsComponentScripts(t *testing.T) {
	const component = "<script setup lang=\"ts\">\nconst total = 1\n</script>\n"
	root := monorepo(t, map[string]string{
		"package.json":   `{"name":"app","dependencies":{"vue":"3"}}`,
		"pages/a.vue":    component,
		"lib/b.svelte":   component,
		"lib/helpers.ts": quietSource,
	})
	source, err := DiscoverSource(root, Options{Project: ".", Lister: newSystemLister(root)}, []string{"perf"})
	if err != nil {
		t.Fatal(err)
	}
	got := relativeTo(root, source.StandaloneFiles)
	slices.Sort(got)
	if want := []string{"lib/b.svelte", "lib/helpers.ts", "pages/a.vue"}; !slices.Equal(got, want) {
		t.Fatalf("standalone sources = %v, want %v", got, want)
	}
}

// A jsconfig.json alone gives a config, not an inferred source list, and its roots hold the components.
func TestJsconfigProjectChecksItsComponentScripts(t *testing.T) {
	root := monorepo(t, map[string]string{
		"package.json":  `{"name":"app","dependencies":{"vue":"3"}}`,
		"jsconfig.json": `{}`,
		"pages/a.vue":   "<script setup>\nconst total = 1\n</script>\n",
		"lib/b.svelte":  "<script>\nconst total = 1\n</script>\n",
	})
	source, err := DiscoverSource(root, Options{Project: ".", Lister: newSystemLister(root)}, []string{"perf"})
	if err != nil {
		t.Fatal(err)
	}
	if len(source.Entries) != 1 || source.InferredFiles != nil {
		t.Fatalf("expected the jsconfig entry, got %v and %v", source.Entries, source.InferredFiles)
	}
	parsed, err := tsconfig.Parse(source.Entries[0].Config, tsconfig.OSHost(root))
	if err != nil {
		t.Fatal(err)
	}
	got := relativeTo(root, parsed.FileNames)
	slices.Sort(got)
	if want := []string{"lib/b.svelte", "pages/a.vue"}; !slices.Equal(got, want) {
		t.Fatalf("config roots = %v, want %v", got, want)
	}
}

func TestMixedMonorepoChecksComponentsOfThePackageWithoutConfig(t *testing.T) {
	const component = "<script setup lang=\"ts\">\nconst total = 1\n</script>\n"
	root := monorepo(t, map[string]string{
		"package.json":        `{"private":true,"workspaces":["typed","loose"]}`,
		"typed/package.json":  `{"name":"typed"}`,
		"typed/tsconfig.json": `{"include":["**/*.vue"]}`,
		"typed/a.vue":         component,
		"loose/package.json":  `{"name":"loose","dependencies":{"vue":"3"}}`,
		"loose/b.vue":         component,
		"loose/c.svelte":      component,
	})
	source, err := DiscoverSource(root, Options{Project: ".", Lister: newSystemLister(root)}, []string{"perf"})
	if err != nil {
		t.Fatal(err)
	}
	got := relativeTo(root, source.StandaloneFiles)
	slices.Sort(got)
	if want := []string{"loose/b.vue", "loose/c.svelte"}; !slices.Equal(got, want) {
		t.Fatalf("standalone sources = %v, want %v", got, want)
	}
	if len(source.Entries) != 1 {
		t.Fatalf("expected the typed package's config, got %v", source.Entries)
	}
	parsed, err := tsconfig.Parse(source.Entries[0].Config, tsconfig.OSHost(root))
	if err != nil {
		t.Fatal(err)
	}
	if roots := relativeTo(root, parsed.FileNames); !slices.Equal(roots, []string{"typed/a.vue"}) {
		t.Fatalf("typed package roots = %v", roots)
	}
}
