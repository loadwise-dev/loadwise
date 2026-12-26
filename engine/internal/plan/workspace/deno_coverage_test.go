package workspace

import (
	"slices"
	"testing"
)

func TestPerformanceInfersDenoSourcesWithoutPackageJSON(t *testing.T) {
	for _, fixture := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"commented manifest", map[string]string{
			"deno.jsonc":     "{ // project tasks\n \"tasks\": {}, }",
			"main.ts":        quietSource,
			"lib/api.ts":     quietSource,
			"lib/types.d.ts": "",
		}, []string{"lib/api.ts", "main.ts"}},
		{"two workspace members", map[string]string{
			"deno.json":     `{"workspace":["./one","./two"]}`,
			"one/deno.json": `{"name":"@app/one","exports":"./mod.ts"}`,
			"one/mod.ts":    quietSource,
			"two/deno.json": `{"name":"@app/two","exports":"./mod.ts"}`,
			"two/mod.ts":    quietSource,
		}, []string{"one/mod.ts", "two/mod.ts"}},
		{"explicit project", map[string]string{
			"deno.json":     "{}",
			"tsconfig.json": strictTsconfig,
			"main.ts":       quietSource,
		}, []string{}},
		{"no manifest", map[string]string{"deno.lock": "{}", "main.ts": quietSource}, nil},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			root := monorepo(t, fixture.files)
			target, err := Discover(root, Options{Project: ".", Checkers: []string{"perf"}, Lister: newSystemLister(root)})
			if err != nil {
				t.Fatal(err)
			}
			if fixture.want == nil {
				if target.Source != nil {
					t.Fatal("inferred sources without a manifest")
				}
				return
			}
			if target.SourceError != "" || target.Source == nil || target.Source.SkipProgram || len(target.Source.Programs) != 1 {
				t.Fatalf("expected a performance program, error %q, notes %v", target.SourceError, target.Notes)
			}
			got := relativeTo(root, target.Source.StandaloneFiles)
			slices.Sort(got)
			if !slices.Equal(got, fixture.want) {
				t.Fatalf("sources = %v, want %v", got, fixture.want)
			}
		})
	}
}
