package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// hiddenByConfiguration is whether each unused file gets a reason. imports lists the specifiers that a file could not
// resolve.
func hiddenByConfiguration(texts map[string]string, imports map[string]string, unused []string) map[string]bool {
	onDisk := map[string]string{}
	var inventory, scripts []string
	for name, text := range texts {
		onDisk["/repo/"+name] = text
		inventory = append(inventory, name)
	}
	var findings []*rule.Finding
	for _, file := range unused {
		if _, written := texts[file]; !written {
			onDisk["/repo/"+file] = "export const value = 1"
			inventory = append(inventory, file)
		}
		findings = append(findings, rule.NewFinding(file, 1, 1, "unreferenced-file", "message"))
	}
	var usages []model.ModuleUsage
	for importer, specifier := range imports {
		scripts = append(scripts, importer)
		usage := model.ModuleUsage{}
		usage.Unresolved = []model.UnresolvedImport{{Specifier: specifier}}
		usages = append(usages, usage)
	}
	slices.Sort(inventory)
	project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true), configs: &configCache{}}
	explainLoadedByConfiguration(project, inventory, scripts, usages, findings)
	hidden := map[string]bool{}
	for _, finding := range findings {
		hidden[finding.File()] = finding.String("contextualReason") != ""
	}
	return hidden
}

func expectHidden(t *testing.T, texts, imports map[string]string, want map[string]bool) {
	t.Helper()
	var unused []string
	for file := range want {
		unused = append(unused, file)
	}
	got := hiddenByConfiguration(texts, imports, unused)
	for file, hidden := range want {
		if got[file] != hidden {
			t.Errorf("%s: hidden %v, want %v", file, got[file], hidden)
		}
	}
}

func TestOclifCommandsAndHooksAreLoaded(t *testing.T) {
	t.Parallel()
	expectHidden(t, map[string]string{
		"cli/package.json": `{"oclif":{"commands":"./dist/commands","hooks":{"init":"./dist/hooks/init","finally":["./dist/hooks/done.js"]}}}`,
	}, nil, map[string]bool{
		"cli/src/commands/data/start.ts": true,
		"cli/src/hooks/init.ts":          true,
		"cli/src/hooks/done.ts":          true,
		"cli/src/hooks/forgotten.ts":     false,
		"cli/src/helpers/format.ts":      false,
		"web/src/commands/start.ts":      false,
	})
}

func TestEeCoreLoadsControllers(t *testing.T) {
	t.Parallel()
	expectHidden(t, map[string]string{"package.json": `{"dependencies":{"ee-core":"^4.0.0"}}`}, nil, map[string]bool{
		"electron/controller/model.ts": true,
		"electron/service/model.ts":    false,
		"electron/libs/parser.ts":      false,
	})
	expectHidden(t, map[string]string{"package.json": `{"dependencies":{"ee-core":"^2.1.0"}}`}, nil, map[string]bool{
		"electron/service/model.ts": true,
	})
	expectHidden(t, map[string]string{"package.json": `{}`}, nil, map[string]bool{"electron/controller/model.ts": false})
}

func TestToolEntriesByNameNeedTheDependency(t *testing.T) {
	t.Parallel()
	expectHidden(t, map[string]string{
		"extension/package.json": `{"dependencies":{"plasmo":"1.0.0"}}`,
		"server/package.json":    `{"dependencies":{"sails":"1.0.0"}}`,
		"admin/package.json":     `{"dependencies":{"@umijs/max":"4.0.0"}}`,
		"site/package.json":      `{"devDependencies":{"vitepress":"1.0.0"}}`,
		"site/days/[day].md":     "# day",
	}, nil, map[string]bool{
		"extension/src/popup.tsx":        true,
		"extension/src/popup/header.tsx": false,
		"server/api/policies/signed.js":  true,
		"server/lib/search.js":           false,
		"admin/src/access.ts":            true,
		"admin/src/components/Fade.tsx":  false,
		"site/days/[day].paths.ts":       true,
		"site/days/[week].paths.ts":      false,
		"other/src/popup.tsx":            false,
	})
}

func TestNextRoutesBelowMarkerManifest(t *testing.T) {
	t.Parallel()
	texts := map[string]string{
		"package.json":     `{"name":"board","dependencies":{"next":"16.0.0"}}`,
		"next.config.mjs":  "export default {}",
		"src/package.json": `{"type":"module"}`,
	}
	expectHidden(t, texts, nil, map[string]bool{
		"src/app/register/page.tsx":    true,
		"src/app/register/Client.tsx":  false,
		"src/app/components/Field.tsx": false,
	})
	texts["src/package.json"] = `{"name":"other","type":"module"}`
	expectHidden(t, texts, nil, map[string]bool{"src/app/register/page.tsx": false})
}

func TestRunCommandInTheFileItself(t *testing.T) {
	t.Parallel()
	expectHidden(t, map[string]string{
		"tours/tabs.mjs":     "// An example tour.\n//   node scripts/record.mjs tours/tabs.mjs --server host\nexport const scenes = {}",
		"tours/other.mjs":    "// Copied from tours/other.mjs.\n//   node scripts/record.mjs tours/tabs.mjs\nexport const scenes = {}",
		"codemods/rename.ts": "// Run with:\n// jscodeshift --parser=tsx -t codemods/rename.ts src\nexport default 1",
		"codemods/option.ts": "// parser=tsx codemods/option.ts\nexport default 1",
	}, nil, map[string]bool{"tours/tabs.mjs": true, "tours/other.mjs": false, "codemods/rename.ts": true, "codemods/option.ts": false})
}

func TestTypeAssertionFile(t *testing.T) {
	t.Parallel()
	assertions := "import type { Router } from './router'\ntype Expect<T extends true> = T\ntype _query = Expect<Router extends object ? true : false>\n"
	expectHidden(t, map[string]string{
		"tsconfig.json":      "{}",
		"src/contract.ts":    assertions,
		"src/exported.ts":    assertions + "export type Query = string\n",
		"src/plain-types.ts": "type Row = { id: string }\n",
	}, nil, map[string]bool{"src/contract.ts": true, "src/exported.ts": false, "src/plain-types.ts": false})
}

func TestAutoImportPluginInImportedModule(t *testing.T) {
	t.Parallel()
	expectHidden(t, map[string]string{
		"vue/vite.config.ts": "import autoImport from './vite/auto-import'\nexport default { plugins: [...autoImport] }",
		"vue/vite/auto-import.ts": "import AutoImport from 'unplugin-auto-import/vite'\nimport Components from 'unplugin-vue-components/vite'\n" +
			"export default [AutoImport({ dirs: ['src/enum/**/*'] }), Components({ extensions: ['vue', 'tsx'], dirs: ['src/components'] })]",
	}, nil, map[string]bool{
		"vue/src/enum/Status.ts":        true,
		"vue/src/components/Card.tsx":   true,
		"vue/src/components/helpers.ts": false,
		"vue/src/utils/format.ts":       false,
	})
}

func TestBundlerAliasImport(t *testing.T) {
	t.Parallel()
	texts := map[string]string{
		"core/vitest.config.ts": "export default { resolve: { alias: { '@mapLib': path.resolve(__dirname, '../maplibre/src/adapter') } } }",
		"core/src/map.ts":       "import '@mapLib/constants.ts'",
		"site/src/map.ts":       "import '@mapLib/layers'",
	}
	expectHidden(t, texts, map[string]string{"core/src/map.ts": "@mapLib/constants.ts", "site/src/map.ts": "@mapLib/layers"}, map[string]bool{
		"maplibre/src/adapter/constants.ts": true,
		"mapbox/src/adapter/constants.ts":   false,
		"maplibre/src/adapter/layers.ts":    false,
	})
}

func TestPipedreamComponents(t *testing.T) {
	t.Parallel()
	component := "export default { key: \"bybit-switch\", version: \"0.0.3\", type: \"action\" }"
	expectHidden(t, map[string]string{
		"components/bybit/package.json":              `{"name":"@pipedream/bybit"}`,
		"components/bybit/actions/switch/switch.mjs": component,
		"components/bybit/sources/event/event.mjs":   "export default { summary: \"sample\" }",
		"components/bybit/lib/switch/switch.mjs":     component,
		"components/other/package.json":              `{"name":"other"}`,
		"components/other/actions/switch/switch.mjs": component,
	}, nil, map[string]bool{
		"components/bybit/actions/switch/switch.mjs": true,
		"components/bybit/sources/event/event.mjs":   false,
		"components/bybit/lib/switch/switch.mjs":     false,
		"components/other/actions/switch/switch.mjs": false,
	})
}

func TestRuntimeGeneratorNamesAModule(t *testing.T) {
	t.Parallel()
	texts := map[string]string{
		"preact.config.js": "rules.push({ loader: 'svg-sprite-loader', options: {\n  runtimeGenerator: require.resolve('./client/lib/generator'),\n" +
			"  runtimeOptions: { iconModule: './components/icon', themeModule: './components/theme' },\n} })",
		"client/lib/generator.js": "module.exports = ({ runtimeOptions }) => `import Icon from ${runtimeOptions.iconModule}`",
	}
	expectHidden(t, texts, nil, map[string]bool{
		"client/src/components/icon.js":  true,
		"client/src/components/theme.js": false,
		"client/src/components/badge.js": false,
	})
	texts["admin/components/icon.js"] = "export default 1"
	expectHidden(t, texts, nil, map[string]bool{"client/src/components/icon.js": false})
}
