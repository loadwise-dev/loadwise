package engine

import (
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// unusedFindings lists the unused-code findings as "file" or "file#export", with " (context)" for hidden ones.
func unusedFindings(t *testing.T, project map[string]string, workers int) []string {
	t.Helper()
	files := map[string]any{}
	for name, text := range project {
		files[path.Join("/repo/project", name)] = text
	}
	fileSystem := &kindFS{scanFS: newScanFS(vfstest.FromMap(files, true))}
	program := &rule.Program{Scan: &rule.Scan{FS: fileSystem, CurrentDirectory: "/repo/project"}, FS: fileSystem}
	fileSystem.program = program
	request := protocol.MaintRequest{Root: "/repo/project", WorkerLimit: workers}
	request.Policy.Limits.LargeClassMembers = 30
	request.Policy.Limits.LargeModuleLines = 600
	request.Policy.Limits.LongParameterCount = 5
	result, err := scanMaint(program, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.SkippedFiles) != 0 {
		t.Errorf("skipped files: %v", result.SkippedFiles)
	}
	found := []string{}
	for _, finding := range result.Findings {
		if !strings.HasPrefix(finding.RuleID(), "unused-export") && finding.RuleID() != "unreferenced-file" {
			continue
		}
		name := finding.File()
		if exported := finding.String("exportName"); exported != "" {
			name += "#" + exported
		}
		if finding.String("contextualReason") != "" {
			name += " (context)"
		}
		found = append(found, name)
	}
	slices.Sort(found)
	return found
}

func TestUsedCodeIsNotReportedUnused(t *testing.T) {
	cases := []struct {
		name    string
		project map[string]string
		want    []string
	}{
		{
			name: "imports of vue, svelte and astro components",
			project: map[string]string{
				"package.json":  `{"private":true}`,
				"tsconfig.json": `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`,
				"src/main.ts":   "import './App.vue';",
				"src/App.vue": "<script setup lang=\"ts\">\nimport { greet } from './greeting';\nimport * as labels from '@/labels';\n" +
					"import type { Shape } from './shape';\nconst lazy = () => import('./lazy');\nconst all = import.meta.glob('./globbed/*.ts');\n" +
					"</script>\n<script src=\"./external.ts\"></script>\n<template><div /></template>",
				"src/Other.svelte": "<script>\nexport { relayed } from './relayed';\n</script>",
				"src/Page.astro":   "---\nimport { title } from './title';\n---\n<p>{title}</p>\n<script>\nimport './client';\n</script>",
				"src/greeting.ts":  "export function greet() {}\nexport function neverUsed() {}",
				"src/labels.ts":    "export const label = 'a';",
				"src/shape.ts":     "export interface Shape { side: number }",
				"src/lazy.ts":      "export const value = 1;",
				"src/globbed/a.ts": "export const a = 1;",
				"src/external.ts":  "export default {};",
				"src/relayed.ts":   "export const relayed = 1;",
				"src/title.ts":     "export const title = 'a';",
				"src/client.ts":    "console.log(1);",
				"src/forgotten.ts": "export const forgotten = 1;",
			},
			want: []string{"src/forgotten.ts", "src/greeting.ts#neverUsed"},
		},
		{
			name: "aliases of a referenced project that lists no components",
			project: map[string]string{
				"package.json":          `{"private":true}`,
				"tsconfig.json":         `{"files":[],"references":[{"path":"./tsconfig.app.json"}]}`,
				"tsconfig.app.json":     `{"compilerOptions":{"paths":{"@/*":["./src/*"]}},"include":["src/**/*.ts"]}`,
				"src/main.ts":           "import './App.vue';",
				"src/App.vue":           "<script setup lang=\"ts\">\nimport { greet } from '@/utils/greeting';\n</script>",
				"src/utils/greeting.ts": "export function greet() {}\nexport function neverUsed() {}",
			},
			want: []string{"src/utils/greeting.ts#neverUsed"},
		},
		{
			name: "expo router routes, platform files and config plugins",
			project: map[string]string{
				"package.json":                 `{"private":true,"dependencies":{"expo":"1","expo-router":"1","react-native":"1"}}`,
				"app.json":                     `{"expo":{"plugins":["./plugins/from-json",["./plugins/folder",{}],"expo-router"]}}`,
				"app.config.ts":                "export default { plugins: [['./plugins/from-code', {}]] };",
				"plugins/from-json.js":         "module.exports = (config) => config;",
				"plugins/folder/app.plugin.js": "module.exports = (config) => config;",
				"plugins/from-code.js":         "module.exports = (config) => config;",
				"plugins/forgotten.js":         "module.exports = (config) => config;",
				"app/settings.tsx":             "import { Button } from '../components/Button';\nimport { share } from '../components/share';\nexport default function Settings() { return [Button, share]; }",
				"components/Button.tsx":        "export const Button = 1;",
				"components/Button.ios.tsx":    "export const Button = 1;\nexport const onlyIos = 1;",
				"components/share.ios.ts":      "export const share = 1;",
				"components/share.android.ts":  "export const share = 1;",
				"components/lonely.ios.ts":     "export const lonely = 1;",
			},
			want: []string{"components/Button.ios.tsx#onlyIos", "components/lonely.ios.ts", "plugins/forgotten.js (context)"},
		},
		{
			name: "moduleSuffixes resolving a plain import to a platform file",
			project: map[string]string{
				"package.json":           `{"private":true,"dependencies":{"react-native":"1"}}`,
				"tsconfig.json":          `{"compilerOptions":{"moduleSuffixes":[".ios",".android",""]}}`,
				"index.ts":               "export { Picker } from './src/Picker';",
				"src/Picker.tsx":         "export const Picker = 1;",
				"src/Picker.android.tsx": "export const Picker = 2;",
				"src/forgotten.tsx":      "export const forgotten = 1;",
			},
			want: []string{"src/forgotten.tsx"},
		},
		{
			name: "without expo or react native the conventions do not apply",
			project: map[string]string{
				"package.json":   `{"private":true}`,
				"src/main.ts":    "import { a } from './a';\nconsole.log(a);",
				"src/a.ts":       "export const a = 1;",
				"src/a.ios.ts":   "export const a = 1;",
				"other/app/b.ts": "export const b = 1;",
			},
			want: []string{"other/app/b.ts", "src/a.ios.ts"},
		},
		{
			name: "sveltekit aliases without the generated tsconfig",
			project: map[string]string{
				"package.json":            `{"private":true,"devDependencies":{"@sveltejs/kit":"2"}}`,
				"tsconfig.json":           `{"extends":"./.svelte-kit/tsconfig.json"}`,
				"src/routes/+page.svelte": "<script>\nimport { user } from '$lib/stores';\nimport Spare from '$lib/spare.worker?worker';\n</script>",
				"src/lib/spare.worker.ts": "self.close();",
				"src/lib/stores/index.ts": "export const user = 1;\nexport const neverUsed = 2;",
				// An alias that names no file leaves the folder it points to uncertain.
				"src/Widget.svelte":     "<script>\nimport { gone } from '$lib/pins/gone';\n</script>",
				"src/lib/pins/other.ts": "export const other = 1;",
			},
			want: []string{"src/lib/pins/other.ts (context)", "src/lib/stores/index.ts#neverUsed"},
		},
		{
			name: "nuxt aliases without the generated tsconfig",
			project: map[string]string{
				"package.json":        `{"private":true,"dependencies":{"nuxt":"4"}}`,
				"tsconfig.json":       `{"extends":"./.nuxt/tsconfig.json"}`,
				"nuxt.config.ts":      "export default defineNuxtConfig({ srcDir: 'client' })",
				"client/app.vue":      "<script setup>\nimport { context } from '~/context';\nimport '@/loader';\n</script>",
				"client/context.ts":   "export const context = 1;\nexport const neverUsed = 2;",
				"client/loader.ts":    "import.meta.glob('~/globbed/*.ts');",
				"client/globbed/a.ts": "export const a = 1;",
				"client/forgotten.ts": "export const forgotten = 1;",
			},
			want: []string{"client/context.ts#neverUsed", "client/forgotten.ts"},
		},
		{
			name: "an import of declarations loads the script beside them",
			project: map[string]string{
				"package.json":        `{"private":true}`,
				"src/main.ts":         "import init, { Session } from './static';\nimport type { Shape } from './typed';\nimport { barrel } from './barrel';\nconst required = require('./required.js');\nconst lazy = () => import('./lazy.mjs');\nimport './App.vue';\nconsole.log(init, Session, barrel, required, lazy);",
				"src/static.js":       "export default function init() {}\nexport class Session {}\nexport const neverUsed = 1;",
				"src/static.d.ts":     "export default function init(): void;\nexport class Session {}\nexport const neverUsed: number;",
				"src/typed.js":        "export const Shape = 1;",
				"src/typed.d.ts":      "export type Shape = number;",
				"src/barrel.ts":       "export { barrel } from './reexported';",
				"src/reexported.jsx":  "export const barrel = 1;",
				"src/reexported.d.ts": "export const barrel: number;",
				"src/required.cjs":    "exports.value = 1;",
				"src/required.d.cts":  "export const value: number;",
				"src/required.js":     "export const value = 1;",
				"src/required.d.ts":   "export const value: number;",
				"src/lazy.mjs":        "export const value = 1;",
				"src/lazy.d.mts":      "export const value: number;",
				"src/App.vue":         "<script setup>\nimport { shown } from './shown';\n</script>",
				"src/shown.js":        "export const shown = 1;",
				"src/shown.d.ts":      "export const shown: number;",
				// Declarations nothing imports use nothing, not even their own script.
				"src/forgotten.js":   "export const forgotten = 1;",
				"src/forgotten.d.ts": "export * from './forgotten';\nexport const forgotten: number;",
			},
			want: []string{"src/forgotten.js", "src/required.cjs", "src/static.js#neverUsed"},
		},
		{
			name: "shadcn kit exports are hidden, not dropped",
			project: map[string]string{
				"package.json":              `{"private":true}`,
				"components.json":           `{"aliases":{"components":"@/components","ui":"@/components/ui"}}`,
				"src/main.ts":               "import { Card } from './components/ui/card';\nimport { own } from './components/own';\nconsole.log(Card, own);",
				"src/components/ui/card.ts": "export const Card = 1;\nexport const CardFooter = 2;",
				"src/components/own.ts":     "export const own = 1;\nexport const extra = 2;",
			},
			want: []string{"src/components/own.ts#extra", "src/components/ui/card.ts#CardFooter (context)"},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			for _, workers := range []int{1, 4} {
				if got := unusedFindings(t, test.project, workers); !slices.Equal(got, test.want) {
					t.Errorf("workers %d: got %q, want %q", workers, got, test.want)
				}
			}
		})
	}
}

func TestASiblingComponentUsesThePackageByName(t *testing.T) {
	found := unusedFindings(t, map[string]string{
		"package.json":        `{"private":true,"name":"@acme/lib"}`,
		"src/used.ts":         "export const used = 1;",
		"src/forgotten.ts":    "export const forgotten = 1;",
		"../package.json":     `{"private":true,"workspaces":["project","web"]}`,
		"../web/package.json": `{"name":"web"}`,
		"../web/src/App.vue":  "<script setup>\nimport { used } from '@acme/lib/used';\n</script>",
	}, 1)
	if want := []string{"src/forgotten.ts"}; !slices.Equal(found, want) {
		t.Errorf("got %q, want %q", found, want)
	}
}

// An unreadable component may import anything, so nothing is certain and the scan stays complete.
func TestAnUnreadableComponentMakesUnusedCodeContextual(t *testing.T) {
	found := unusedFindings(t, map[string]string{
		"package.json":     `{"private":true}`,
		"src/main.ts":      "console.log(1);",
		"src/forgotten.ts": "export const forgotten = 1;",
		"src/Huge.vue":     "<script>\n" + strings.Repeat("//x\n", 2_000_000) + "</script>",
	}, 1)
	if want := []string{"src/forgotten.ts (context)"}; !slices.Equal(found, want) {
		t.Errorf("got %q, want %q", found, want)
	}
}
