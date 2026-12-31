package workspace

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type plannedSources struct {
	Standalone []string
	Configs    []string
	Packages   []Directory
	Notes      []string
}

// planLayout discovers a layout whose sources are named "*.SOURCE", written as the given extension, and reports the
// plan with the extension removed so that two layouts compare.
func planLayout(t *testing.T, layout map[string]string, extension string, body string) plannedSources {
	t.Helper()
	files := maps.Clone(layout)
	for name := range layout {
		if stem, isSource := strings.CutSuffix(name, ".SOURCE"); isSource {
			delete(files, name)
			files[stem+extension] = body
		}
	}
	root := monorepo(t, files)
	source, err := DiscoverSource(root, Options{Project: ".", Lister: newSystemLister(root)}, []string{"perf"})
	if err != nil {
		t.Fatal(err)
	}
	strip := func(text string) string {
		return strings.ReplaceAll(strings.ReplaceAll(text, root, "ROOT"), extension, "")
	}
	planned := plannedSources{Standalone: []string{}, Configs: []string{}, Packages: []Directory{}, Notes: []string{}}
	standalone := source.StandaloneFiles
	if source.Workspace != nil {
		planned.Packages = source.Workspace.Packages
	}
	for _, file := range relativeTo(root, standalone) {
		planned.Standalone = append(planned.Standalone, strip(file))
	}
	for _, entry := range source.Entries {
		planned.Configs = append(planned.Configs, relativePosix(root, entry.Config))
	}
	for _, note := range source.Notes {
		planned.Notes = append(planned.Notes, strip(note))
	}
	slices.Sort(planned.Standalone)
	return planned
}

// A folder of projects with no manifest of its own is read the same whether its packages hold modules or components.
func TestFolderWithoutManifestReadsComponentPackagesLikeModulePackages(t *testing.T) {
	const manifest = `{"name":"pkg"}`
	const everything = `{"include":["**/*"]}`
	layouts := map[string]map[string]string{
		"a typed and a loose package": {
			"typed/package.json": manifest, "typed/tsconfig.json": everything, "typed/a.SOURCE": "",
			"loose/package.json": manifest, "loose/b.SOURCE": "",
		},
		"loose packages only": {
			"site/package.json": manifest, "site/pages/s.SOURCE": "",
		},
		"a nested monorepo": {
			"tools/mono/package.json":         `{"private":true,"workspaces":["pkgs/*"]}`,
			"tools/mono/pkgs/x/package.json":  manifest,
			"tools/mono/pkgs/x/x.SOURCE":      "",
			"tools/mono/pkgs/y/package.json":  manifest,
			"tools/mono/pkgs/y/tsconfig.json": everything,
			"tools/mono/pkgs/y/y.SOURCE":      "",
		},
		"a file outside every package": {
			"site/package.json": manifest, "site/s.SOURCE": "",
			"stray/t.SOURCE": "",
		},
		"a package the root config leaves out": {
			"package.json": `{"private":true,"workspaces":["packages/*"]}`, "tsconfig.json": `{"include":["src/**/*"]}`,
			"src/r.SOURCE":             "",
			"packages/ui/package.json": manifest, "packages/ui/tsconfig.json": everything, "packages/ui/u.SOURCE": "",
		},
		"a package the root config covers": {
			"package.json": `{"private":true,"workspaces":["packages/*"]}`, "tsconfig.json": everything,
			"packages/ui/package.json": manifest, "packages/ui/tsconfig.json": everything, "packages/ui/u.SOURCE": "",
		},
		"grouped apps": {
			"apps/web/package.json": manifest, "apps/web/loadwise.config.json": "{}", "apps/web/tsconfig.json": everything,
			"apps/web/a.SOURCE":     "",
			"apps/api/package.json": manifest, "apps/api/loadwise.config.json": "{}", "apps/api/tsconfig.json": everything,
			"apps/api/b.SOURCE": "",
		},
	}
	components := map[string]string{
		".vue":    "<script setup>\nconst total = 1\n</script>\n",
		".svelte": "<script>\nconst total = 1\n</script>\n",
	}
	for name, layout := range layouts {
		for extension, body := range components {
			t.Run(name+" "+extension, func(t *testing.T) {
				want := planLayout(t, layout, ".ts", quietSource)
				if len(want.Standalone)+len(want.Configs) == 0 {
					t.Fatal("the module layout plans no scan")
				}
				if got := planLayout(t, layout, extension, body); !reflect.DeepEqual(got, want) {
					t.Fatalf("components planned as %+v\nmodules planned as    %+v", got, want)
				}
			})
		}
	}
}

// A sub-package of components beside one of modules is not dropped from the inferred sources.
func TestComponentPackageBesideModulePackageIsScanned(t *testing.T) {
	root := monorepo(t, map[string]string{
		"site/package.json": `{"name":"site"}`,
		"site/s.vue":        "<script setup>\nconst total = 1\n</script>\n",
		"api/package.json":  `{"name":"api"}`,
		"api/h.ts":          quietSource,
	})
	source, err := DiscoverSource(root, Options{Project: ".", Lister: newSystemLister(root)}, []string{"perf"})
	if err != nil {
		t.Fatal(err)
	}
	got := relativeTo(root, source.StandaloneFiles)
	slices.Sort(got)
	if want := []string{"api/h.ts", "site/s.vue"}; !slices.Equal(got, want) {
		t.Fatalf("standalone sources = %v, want %v", got, want)
	}
}
