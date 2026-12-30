package maintinputs

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFrameworkAliases(t *testing.T) {
	svelte := `{"devDependencies":{"@sveltejs/kit":"2"}}`
	nuxt := `{"dependencies":{"nuxt":"4"}}`
	for _, test := range []struct {
		name, specifier, want string
		files                 map[string]string
	}{
		{"lib folder", "$lib/stores", "src/lib/stores/index.ts", map[string]string{"package.json": svelte, "src/lib/stores/index.ts": ""}},
		{"configured lib and alias", "$lib/a", "code/a.ts", map[string]string{"package.json": svelte, "svelte.config.js": `const config = {kit: {files: {lib: 'code'}}}; export default config;`, "code/a.ts": ""}},
		{"kit alias", "$data/a", "data/a.ts", map[string]string{"package.json": svelte, "svelte.config.js": `export default {kit: {alias: {$data: './data'}}};`, "data/a.ts": ""}},
		{"project paths win", "$lib/a", "other/a.ts", map[string]string{"package.json": svelte, "tsconfig.json": `{"compilerOptions":{"paths":{"$lib/*":["./other/*"]}}}`, "other/a.ts": "", "src/lib/a.ts": ""}},
		{"nuxt app layout", "~/a", "app/a.ts", map[string]string{"package.json": nuxt, "app/app.vue": "", "app/a.ts": "", "a.ts": ""}},
		{"nuxt root layout", "@/a", "a.ts", map[string]string{"package.json": nuxt, "app/router.options.ts": "", "a.ts": ""}},
		{"nuxt srcDir and root alias", "~~/a", "a.ts", map[string]string{"package.json": nuxt, "nuxt.config.ts": `export default defineNuxtConfig({srcDir: 'client/'})`, "a.ts": ""}},
		{"nuxt srcDir", "~/a", "client/a.ts", map[string]string{"package.json": nuxt, "nuxt.config.ts": `export default defineNuxtConfig({srcDir: 'client/'})`, "client/a.ts": ""}},
		{"typed config passed to wrapper", "~/a", "client/a.ts", map[string]string{
			"package.json": nuxt, "client/a.ts": "", "a.ts": "",
			"nuxt.config.ts": `const options = {srcDir: 'client/'} as const; export default defineNuxtConfig(options)`,
		}},
		{"typed kit alias", "$data/a", "data/a.ts", map[string]string{
			"package.json": svelte, "data/a.ts": "",
			"svelte.config.ts": `export default ({kit: {alias: {$data: './data' as const}}} satisfies Config)`,
		}},
		{"mutable wrapper argument", "~/a", "", map[string]string{
			"package.json": nuxt, "stale/a.ts": "",
			"nuxt.config.ts": `let options = {srcDir: 'stale/'}; options = readOptions(); export default defineNuxtConfig(options)`,
		}},
		{"unchanged let binding", "~/a", "client/a.ts", map[string]string{
			"package.json": nuxt, "client/a.ts": "",
			"nuxt.config.ts": `let options = {srcDir: 'client/'}; export default options`,
		}},
		{"unrelated parameter assignment", "~/a", "client/a.ts", map[string]string{
			"package.json": nuxt, "client/a.ts": "", "a.ts": "",
			"nuxt.config.ts": `let options = {srcDir: 'client/'}; function configure(options) { options = defaults() } export default options`,
		}},
		{"nested block binding", "~/a", "client/a.ts", map[string]string{
			"package.json": nuxt, "client/a.ts": "", "a.ts": "",
			"nuxt.config.ts": `let options = {srcDir: 'client/'}; if (debug) { let options; options = defaults() } export default defineNuxtConfig(options)`,
		}},
		{"reassigned direct export", "~/a", "", map[string]string{
			"package.json": nuxt, "stale/a.ts": "",
			"nuxt.config.ts": `let options = {srcDir: 'stale/'}; if (debug) options = readOptions(); export default options`,
		}},
		{"closure reassigns config", "~/a", "", map[string]string{
			"package.json": nuxt, "stale/a.ts": "",
			"nuxt.config.ts": `let options = {srcDir: 'stale/'}; function setup() { options = readOptions() } setup(); export default options`,
		}},
		{"nuxt shared", "#shared/a", "shared/a.ts", map[string]string{"package.json": nuxt, "shared/a.ts": ""}},
		{"wxt", "~/a", "src/a.ts", map[string]string{"package.json": `{"devDependencies":{"wxt":"1"}}`, "wxt.config.ts": `export default defineConfig({srcDir: 'src'})`, "src/a.ts": ""}},
		{"no framework", "$lib/a", "", map[string]string{"package.json": `{}`, "src/lib/a.ts": ""}},
		{"nested package without it", "$lib/a", "", map[string]string{"package.json": svelte, "tool/package.json": `{}`, "src/lib/a.ts": "", "tool/main.ts": ""}},
	} {
		t.Run(test.name, func(t *testing.T) {
			importer := "main.ts"
			if test.name == "nested package without it" {
				importer = "tool/main.ts"
			}
			test.files[importer] = ""
			contents, indexed := map[string]string{}, []string{}
			for name, text := range test.files {
				contents["/repo/"+name] = text
				indexed = append(indexed, name)
			}
			resolver := CreateResolver(vfstest.FromMap(contents, true), "/repo", indexed, nil, nil)
			if got, _ := resolver.Resolve(test.specifier, "/repo/"+importer, nil, nil); got != test.want {
				t.Errorf("%s resolved to %q, want %q", test.specifier, got, test.want)
			}
			_, bind := CreateFileResolver(vfstest.FromMap(contents, true), "/repo", indexed, nil)
			if got, _ := bind("/repo/"+importer).Resolve(test.specifier, "/repo/"+importer, nil, nil); got != test.want {
				t.Errorf("bound %s resolved to %q, want %q", test.specifier, got, test.want)
			}
		})
	}
}
