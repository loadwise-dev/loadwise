package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestRegisteredRuntimeExports(t *testing.T) {
	const medusa = `import { defineConfig } from '@medusajs/framework/utils'
export default defineConfig({modules:[{resolve:'./src/modules/orders'}]})`
	const entry = "import { Module } from '@medusajs/framework/utils'; export default Module('orders', {service})"
	const nuxt = `import {addImports, createResolver, defineNuxtModule} from '@nuxt/kit'
export default defineNuxtModule({
 setup() {
   const {resolve} = createResolver(import.meta.url)
   const list = ['useTheme', 'useStore']
   addImports(list.map(name => { return {name, as:name, from:resolve('runtime/hooks')} }))
 }
})`
	const orders = "src/modules/orders/index.ts"
	const hooks = "src/runtime/hooks.ts"
	const composables = "export const useTheme = 1; export const useStore = 2; export const unused = 3"
	for _, example := range []struct {
		config, text, file, code, name string
		want                           bool
	}{
		{"medusa-config.ts", medusa, orders, entry, "default", true},
		{"medusa-config.ts", medusa, orders, entry, "unused", false},
		{"medusa-config.ts", medusa, orders, "export default 0", "default", false},
		{"medusa-config.ts", strings.Replace(medusa, "orders", "payments", 1), orders, entry, "default", false},
		{"medusa-config.ts", strings.Replace(medusa, "@medusajs/framework/utils", "./local", 1), orders, entry, "default", false},
		{"src/module.ts", nuxt, hooks, composables, "useTheme", true},
		{"src/module.ts", nuxt, hooks, composables, "useStore", true},
		{"src/module.ts", nuxt, hooks, composables, "unused", false},
		{"src/module.ts", nuxt, hooks, "export type useStore = string; export const useTheme=1", "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "addImports(list", "list.pop(); addImports(list", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "addImports(list", "mutate(list); addImports(list", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "runtime/hooks", "runtime/other", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "import.meta.url", "'elsewhere'", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "@nuxt/kit", "./local", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "{name,", "{name:'other',", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "setup()", "setup({addImports})", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "setup()", "setup(createResolver)", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "const list", "const addImports = () => {}; const list", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "const list", "return; const list", 1), hooks, composables, "useStore", false},
		{"src/module.ts", strings.Replace(nuxt, "name => { return {name,", "resolve => { return {name: resolve,", 1), hooks, composables, "useStore", false},
	} {
		configuration := "pkg/" + example.config
		file := "pkg/" + example.file
		project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(map[string]string{
			"/repo/" + configuration: example.text, "/repo/" + file: example.code,
		}, true)}
		check := func(finding *rule.Finding) {
			files := []string{configuration, file}
			resolve := maintinputs.CreateResolver(project.fileSystem, project.root, files, nil, nil)
			usage := collectModuleUsage(project.parseScript(file), file, resolve)
			input := rootunused.UnusedModulesInput{Files: files, Usages: []model.ModuleUsage{{}, usage}}
			explainRegisteredExports(project, input, []*rule.Finding{finding})
		}
		finding := rule.NewFinding(file, 1, 1, "unused-export", "message")
		finding.Set("exportName", example.name)
		finding.Set("fix", "remove")
		check(finding)
		if got := finding.String("contextualReason") != ""; got != example.want || (finding.String("fix") == "") != got {
			t.Errorf("%s with %s: contextual=%v, want %v", example.name, example.text, got, example.want)
		}
		if example.want {
			module := rule.NewFinding(file, 1, 1, "unreferenced-file", "message")
			check(module)
			if module.String("contextualReason") == "" {
				t.Errorf("missed config-only module %s", file)
			}
			if example.file == hooks {
				project.fileSystem = vfstest.FromMap(map[string]string{"/repo/" + configuration: example.text, "/repo/" + file: "export const unrelated=1"}, true)
				other := rule.NewFinding(file, 1, 1, "unreferenced-file", "message")
				check(other)
				if other.String("contextualReason") != "" {
					t.Errorf("wrong exports in %s", file)
				}
			}
		}
	}
}
