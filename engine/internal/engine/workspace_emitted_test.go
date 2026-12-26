package engine

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestWorkspaceImportOfAnEmittedFileFindsItsSource(t *testing.T) {
	for _, test := range []struct {
		name, subpath string
		files         []string
		want          string
	}{
		{"source under src", "List.js", []string{"src/List.tsx"}, "src/List.tsx"},
		{"source at the package root", "List.js", []string{"List.ts"}, "List.ts"},
		{"nested", "views/List.js", []string{"src/views/List.tsx"}, "src/views/List.tsx"},
		{"dotted name", "foo.bar.js", []string{"src/foo.bar.ts", "src/foo.ts"}, "src/foo.bar.ts"},
		{"source before the emitted file beside it", "List.js", []string{"List.js", "List.tsx"}, "List.tsx"},
		{"JavaScript package", "List.js", []string{"src/List.js"}, "src/List.js"},
		{"jsx", "List.jsx", []string{"src/List.tsx"}, "src/List.tsx"},
		{"mjs comes from mts", "List.mjs", []string{"src/List.ts", "src/List.mts"}, "src/List.mts"},
		{"cjs comes from cts", "List.cjs", []string{"src/List.ts", "src/List.cts"}, "src/List.cts"},
		{"a js file is not the output of the mts beside it", "List.js", []string{"src/List.mts", "src/List.js"}, "src/List.js"},
		{"the whole name comes first", "List.js", []string{"src/List.js.ts", "src/List.ts"}, "src/List.js.ts"},
		{"without an extension", "List", []string{"src/List.tsx"}, "src/List.tsx"},

		{"mts emits mjs only", "List.js", []string{"src/List.mts"}, ""},
		{"ts emits no mjs", "List.mjs", []string{"src/List.ts"}, ""},
		{"a file name never means a folder index", "List.js", []string{"src/List/index.ts"}, ""},
		{"json is not emitted", "data.json", []string{"src/data.ts", "data.json"}, ""},
		{"another name", "List.js", []string{"src/Lists.tsx"}, ""},
		{"outside the package", "../other/List.js", []string{"../other/List.ts"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := map[string]string{"/repo/ui/package.json": `{"name":"@acme/ui"}`}
			for _, file := range test.files {
				if file == "../other/List.ts" {
					files["/repo/other/List.ts"] = ""
					continue
				}
				files["/repo/ui/"+file] = ""
			}
			host := &programHost{
				workspacePackages: map[string]string{"@acme/ui": "/repo/ui"},
				workspaceEntries:  &workspaceEntries{fs: vfstest.FromMap(files, true)},
			}
			want := test.want
			if want != "" {
				want = "/repo/ui/" + want
			}
			if entry := host.ResolveUnresolvedModule("@acme/ui/"+test.subpath, "/repo/app/main.ts"); entry != want {
				t.Errorf("resolved %q, want %q", entry, want)
			}
		})
	}
}
