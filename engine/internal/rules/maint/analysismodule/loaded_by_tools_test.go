package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestStorybookConfigFolderOfAScript(t *testing.T) {
	const manifest = "kit/package.json"
	files := []string{"kit/config/preview.tsx", "kit/config/manager.ts", "kit/config/theme.ts", "config/preview.tsx"}
	inventory := append([]string{manifest}, files...)
	contents := map[string]string{}
	for _, script := range []string{"storybook dev --config-dir config/ --port 6006", "MODE=x npx storybook build -c ./config",
		"yarn clean && start-storybook --config-dir=config"} {
		contents[manifest] = `{"scripts":{"docs":"` + script + `"}}`
		assertEntryPoints(t, "/project", contents, inventory, files, files[:2], files[2:])
	}
	for _, script := range []string{"storybook dev", "vite build -c config", "cd .. && storybook dev -c config",
		"storybook dev -c $FOLDER", "storybook dev -c"} {
		contents[manifest] = `{"scripts":{"docs":"` + script + `"}}`
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	}
}

func TestAngularPackageEntry(t *testing.T) {
	const config = "libs/kit/ng-package.json"
	files := []string{"libs/kit/src/kit.ts", "libs/kit/src/public_api.ts", "libs/kit/src/card/public-api.ts"}
	inventory := append([]string{config}, files...)
	contents := map[string]string{config: `{"lib":{"entryFile":"./src/kit.ts"}}`}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	contents[config] = `{"dest":"../../dist"}`
	assertEntryPoints(t, "/project", contents, inventory, files, files[1:2], []string{files[0], files[2]})
	contents["libs/kit/package.json"] = `{"name":"kit","private":true}`
	assertEntryPoints(t, "/project", contents, append(inventory, "libs/kit/package.json"), files, nil, files)
}

func TestLinterPlugins(t *testing.T) {
	files := []string{"tools/rules.mjs", "tools/extra.js", "tools/skipped.js"}
	for config, text := range map[string]string{
		".oxlintrc.json": `{"jsPlugins":["eslint-plugin-solid",{"name":"own","specifier":"./tools/rules.mjs"}],
			"overrides":[{"files":["a.ts"],"jsPlugins":["./tools/extra.js"]}],"ignorePatterns":["./tools/skipped.js"]}`,
		".stylelintrc.json": `{"extends":"./tools/extra","plugins":["./tools/rules.mjs"],"ignoreFiles":["./tools/skipped.js"]}`,
	} {
		assertEntryPoints(t, "/project", map[string]string{config: text}, append([]string{config}, files...), files, files[:2], files[2:])
	}
	for config, text := range map[string]string{
		".stylelintrc":      "plugins:\n  - ./tools/rules.mjs\n",
		".stylelintrc.json": `{"plugins":[null,[],{"specifier":4},"../../outside.js"],"overrides":[null,3]}`,
		".prettierrc.json":  `[`,
	} {
		assertEntryPoints(t, "/project", map[string]string{config: text}, append([]string{config}, files...), files, nil, files)
	}
}

func TestDocusaurusModules(t *testing.T) {
	const config = "website/docusaurus.config.js"
	files := []string{"website/search/index.js", "website/theme/index.ts", "shared/analytics.js", "website/legacy/index.js", "search/index.js",
		"website/src/search/index.js"}
	const options = `{
  plugins: ['docusaurus-plugin-sass', ['./search', {debug: true}]],
  'themes': ['./theme'],
  clientModules: ['../shared/analytics.js'],
  customFields: {removed: './legacy', plugins: ['./legacy']},
}`
	for _, text := range []string{"module.exports = " + options, "const config = " + options + "\nexport default config", "export default async () => (" + options + ")"} {
		assertEntryPoints(t, "/project", map[string]string{config: text}, append([]string{config}, files...), files, files[:3], files[3:])
	}
}

func TestJestEnvironmentOfATest(t *testing.T) {
	files := []string{"web/src/list.test.ts", "web/env/fetch.ts", "web/env/spare.ts"}
	for name, example := range map[string]struct {
		text string
		want string
	}{
		"docblock":        {"/**\n * @jest-environment ./env/fetch.ts\n */\ntest('x', () => {})", "web/env/fetch.ts"},
		"no extension":    {"/** @jest-environment <rootDir>/env/fetch */\ntest('x', () => {})", "web/env/fetch.ts"},
		"package":         {"/** @jest-environment jsdom */", ""},
		"prose":           {"/** Do not use ./env/fetch.ts with @jest-environment here. */", ""},
		"later comment":   {"test('x', () => {})\n/** @jest-environment ./env/fetch.ts */", ""},
		"missing file":    {"/** @jest-environment ./env/gone.ts */", ""},
		"unclosed":        {"/** @jest-environment ./env/fetch.ts", ""},
		"named elsewhere": {"/** @see ./env/fetch.ts */", ""},
	} {
		t.Run(name, func(t *testing.T) {
			project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(map[string]string{"/repo/web/src/list.test.ts": example.text}, true)}
			imports := testEnvironments(project, projectFiles{inventory: append([]string{"web/package.json"}, files...), jsFiles: files})
			got := ""
			for _, item := range imports {
				got += item.To
			}
			if got != example.want {
				t.Errorf("got environment %q, want %q", got, example.want)
			}
		})
	}
}

func TestCompiledMDXPages(t *testing.T) {
	const page = "import {\n  Chart,\n  Legend,\n} from '../src/chart'\n"
	for name, example := range map[string]struct {
		dependency, text string
		used             bool
	}{
		"leading import":      {"@astrojs/mdx", page, true},
		"after a comment":     {"@docusaurus/core", "---\ntitle: x\n---\n\n{/* license */}\n\n" + page, true},
		"after a heading":     {"@docusaurus/core", "# Charts\n\n" + page + "\n<Chart/>", true},
		"after a fence":       {"nextra", "```js\nrun()\n```\n\n" + page, true},
		"after an export":     {"nextra", "export const meta = {\n  title: 'x',\n}\n\n" + page, true},
		"fenced example":      {"@docusaurus/core", "# Charts\n\n````md\n```js\n\n" + page + "```\n````", false},
		"inside a paragraph":  {"@docusaurus/core", "Write this:\n" + page, false},
		"indented example":    {"@docusaurus/core", "Write this:\n\n    import {Chart} from '../src/chart'", false},
		"right after a fence": {"nextra", "Run:\n```js\nrun()\n```\n" + page, true},
		"export above":        {"nextra", "export const meta = {\n  title: 'x',\n}\n" + page, true},
		"comment above":       {"nextra", "import Theme from 'theme'\n// The charts.\n" + page, true},
		"text after comment":  {"nextra", "{/* draft */} Charts\n\n" + page, true},
		"code in one line":    {"nextra", "```npm install```\n\n" + page, true},
		"fence in a list":     {"nextra", "1. ```sh\n   npm install\n   ```\n\n" + page, true},
		"example in a list":   {"nextra", "- ```js\n\n" + page + "  ```", false},
		"provider only":       {"@mdx-js/react", page, false},
		"no compiler":         {"next-mdx-remote", page, false},
		"heading, no package": {"react", "# Charts\n\n" + page, false},
	} {
		t.Run(name, func(t *testing.T) {
			fs := vfstest.FromMap(map[string]string{
				"/repo/package.json": `{"dependencies":{"` + example.dependency + `":"1"}}`,
				"/repo/src/chart.ts": "export const Chart = 1, Legend = 2", "/repo/docs/charts.mdx": example.text,
			}, true)
			project := scannedProject{root: "/repo", fileSystem: fs, host: ScanHost{CreateResolver: func(root string, js, components []string) model.ModuleResolver {
				return maintinputs.CreateResolver(fs, root, js, components, nil)
			}}}
			got := readComponentImports(project, projectFiles{inventory: []string{"package.json", "src/chart.ts", "docs/charts.mdx"}, jsFiles: []string{"src/chart.ts"}})
			names := ""
			for _, usage := range got.usages {
				for _, item := range usage.Imports {
					names += item.To + ":" + strings.Join(item.Names.Names, ",")
				}
			}
			if used := names == "src/chart.ts:Chart,Legend"; used != example.used || !used && names != "" {
				t.Errorf("imports %q, want them read: %v", names, example.used)
			}
		})
	}
}

func TestShortNamesAreNotLocales(t *testing.T) {
	expectReasons(t, map[string]string{}, map[string]string{
		"probes/cpu.js": "", "probes/gpu.js": "", "probes/ram.js": "", "probes/os.js": "", "probes/net.js": "", "probes/io.js": "",
		"words/fr.js": localeBundleReason, "words/de.js": localeBundleReason, "words/fil.js": localeBundleReason,
		"words/pt-BR.js": localeBundleReason, "words/ko.js": localeBundleReason, "words/jp.js": localeBundleReason,
	})
}

func TestDashboardPluginAtTheRepositoryRoot(t *testing.T) {
	files := []string{"server/index.js", "public/index.ts", "server/services/index.js", "other/server/index.js"}
	for _, manifest := range []string{"opensearch_dashboards.json", "kibana.json"} {
		contents := map[string]string{manifest: `{"id":"alerts","server":true,"ui":true}`, "package.json": `{"name":"alerts"}`}
		assertEntryPoints(t, "/project", contents, append([]string{manifest, "package.json"}, files...), files, files[:2], files[2:])
	}
}

func TestTestHooksStartNoProgram(t *testing.T) {
	const mock = "export const orderResets = new Set()\n"
	for text, want := range map[string]string{
		mock + "afterEach(() => orderResets.clear())": "",
		mock + "resetEverything()":                    runsOnLoadReason,
	} {
		if got := reasonWithoutProof("src/mock/orders.ts", map[string]string{"src/mock/orders.ts": text}); got != want {
			t.Errorf("%s: reason = %q", text, got)
		}
	}
}
