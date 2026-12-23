package analysismodule

import "testing"

func TestViteBuiltinAliasEntries(t *testing.T) {
	const config = "web/vite.config.ts"
	files := []string{config, "web/shims/browser.ts", "web/shims/browser.js", "web/shims/stale.ts", "web/shims/unused.ts"}
	const imports = `import { defineConfig } from "vite"
import { dirname, resolve as absolute } from "node:path"
import { fileURLToPath } from "node:url"
const base = dirname(fileURLToPath(import.meta.url))
const stale = {"node:stream": absolute(base, "shims/stale.ts")}
const replacements = {"node:path": absolute(base, "shims/browser.ts"), "tool": absolute(base, "shims/unused.ts")} as const
`
	contents := map[string]string{config: imports + `export default defineConfig(() => {
		return {resolve: {alias: {...replacements, "~": "/app"}}}
	})`}
	assertEntryPoints(t, "/project", contents, files, files, files[1:2], files[2:])
	contents[config] = imports + `export default {resolve: {alias: replacements}}`
	assertEntryPoints(t, "/project", contents, files, files, files[1:2], files[2:])
	for _, inactive := range []string{
		`export default {resolve: {alias: {...replacements, "node:path": false}}}`,
		`export default {resolve: {alias: {...replacements, ...other}}}`,
		`export default {resolve: {alias: {...replacements, [other]: false}}}`,
		`export default defineConfig((replacements) => ({resolve: {alias: {...replacements}}}))`,
		`export default defineConfig((absolute) => ({resolve: {alias: {"node:path": absolute(base, "shims/browser.ts")}}}))`,
		`export default defineConfig((dirname) => ({resolve: {alias: {"node:path": absolute(dirname(fileURLToPath(import.meta.url)), "shims/browser.ts")}}}))`,
		`export default {resolve: {alias: {"node:path": absolute(dirname(fileURLToPath(other)), "shims/browser.ts")}}}`,
		`export default {resolve: {alias: {"node:custom": absolute(base, "shims/browser.ts")}}}`,
	} {
		contents[config] = imports + inactive
		assertEntryPoints(t, "/project", contents, files, files, nil, files[1:])
	}
}

func TestStarlightRouteMiddleware(t *testing.T) {
	const config = "docs-app/astro.config.mjs"
	files := []string{config, "docs-app/src/route.ts", "docs-app/src/route.js", "docs-app/src/stale.ts", "docs-app/src/spare.ts"}
	const imports = `import {defineConfig} from "astro/config"
import docs from "@astrojs/starlight"
const stale = docs({routeMiddleware:"./src/stale.ts"})
`
	contents := map[string]string{config: imports + `export default defineConfig({integrations:[
		docs({routeMiddleware:"./src/route.ts"}), other({routeMiddleware:"./src/spare.ts"})
	]})`}
	assertEntryPoints(t, "/project", contents, files, files, files[1:2], files[2:])
	for _, options := range []string{
		`root: "other", integrations: [docs({routeMiddleware:"./src/route.ts"})]`,
		`integrations: [docs({routeMiddleware:"./src/route.ts", ...extra})]`,
		`integrations: [docs({routeMiddleware:"./src/route.ts"})], ...extra`,
		`integrations: [docs({routeMiddleware:dynamic})]`,
	} {
		contents[config] = imports + "export default defineConfig({" + options + "})"
		assertEntryPoints(t, "/project", contents, files, files, nil, files[1:])
	}
}

func TestCozyManifestEntries(t *testing.T) {
	const config = "web/rsbuild.config.mjs"
	const manifest = "web/manifest.webapp"
	files := []string{config, "web/src/targets/services/sync.js", "web/src/targets/intents/index.jsx",
		"web/src/targets/services/spare.js", "web/src/targets/services/sync.ts", "web/src/targets/intents/unused.jsx"}
	inventory := append([]string{manifest}, files...)
	const bindings = `import {defineConfig, mergeRsbuildConfig} from '@rsbuild/core'
import {getRsbuildConfig} from 'rsbuild-config-cozy-app'
const defaults = getRsbuildConfig({hasServices:true, hasIntents:true})
`
	const active = bindings + `const merged = mergeRsbuildConfig(defaults, {plugins: [], source: {define: {DEBUG: false}}})
export default defineConfig(merged)`
	contents := map[string]string{config: active, manifest: `{
		"services":{"sync":{"type":"node","file":"services/sync.js"},"old":{"type":"other","file":"services/spare.js"}},
		"routes":{"/intents":{"folder":"/intents","index":"index.html"}}
	}`}
	assertEntryPoints(t, "/project", contents, inventory, files, files[1:3], files[3:])
	for _, inactive := range []string{
		`export default defineConfig({})`,
		`export default defineConfig(getRsbuildConfig({hasServices:false,hasIntents:unknown}))`,
		`export default defineConfig(mergeRsbuildConfig(defaults, {environments: {}}))`,
		`export default defineConfig(mergeRsbuildConfig(defaults, {source: {entry: {}}}))`,
		`export default defineConfig(getRsbuildConfig({hasServices:true, hasIntents:true, ...overrides}))`,
		`export default defineConfig(getRsbuildConfig({hasServices:true, hasIntents:true, root:"alternate"}))`,
	} {
		contents[config] = bindings + inactive
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files[1:])
	}
	contents[config], contents[manifest] = active, `{}`
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files[1:])
	contents[manifest] = `{"services":{"old":{"type":"node","file":"services/../services/spare.js"}},
		"routes":{"/intents":{"folder":"/other","index":"index.html"}}}`
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files[1:])
}

func TestConfiguredElectronEntries(t *testing.T) {
	const config = "desktop/electron.vite.config.ts"
	files := []string{config, "desktop/src/preload/chrome.ts", "desktop/src/preload/task-manager.ts",
		"desktop/src/preload/spare.ts", "desktop/src/preload/dynamic.ts", "desktop/src/preload/wrong.ts",
		"desktop/src/preload/other.ts", "desktop/src/preload/chrome.tsx", "desktop/src/preload/chrome/index.ts",
		"desktop/src/preload/shadow.ts", "desktop/src/preload/absolute.ts"}
	assertEntryPoints(t, "/project", map[string]string{config: `
 import {resolve as fromPath} from 'node:path'
 import {resolve} from './unrelated'
 function shadow(fromPath) {
   return {preload: {build: {rollupOptions: {input: fromPath(__dirname, 'src/preload/shadow.ts')}}}}
 }
 export default {preload: {build: {rollupOptions: {input: {
 chrome: fromPath(import.meta.dirname, 'src/preload/chrome.ts'),
 'task-manager': fromPath(__dirname, 'src', 'preload/task-manager.ts'),
 dynamic: fromPath(import.meta.dirname, prefix, 'src/preload/dynamic.ts'),
 absolute: fromPath(__dirname, 'src', '/preload/absolute.ts'),
 wrong: resolve(import.meta.dirname, 'src/preload/wrong.ts')
 }}}}, other: {input: fromPath(__dirname, 'src/preload/other.ts')}}`}, files, files, files[1:3], files[3:])
}

func TestConfiguredWorkerEntries(t *testing.T) {
	const config = "web/vite.config.ts"
	files := []string{config, "web/src/sw.ts", "web/src/old.ts", "web/src/generated.ts", "web/src/unrelated.ts",
		"web/src/shadow.ts", "web/src/disabled.ts", "web/src/spread.ts", "web/src/other.ts", "web/src/sw.js", "web/src/conditional.ts"}
	assertEntryPoints(t, "/project", map[string]string{config: `
 import { VitePWA as worker } from 'vite-plugin-pwa'
 import { VitePWA } from './local'
 const stale = worker({strategies: 'injectManifest', srcDir:'src',filename:'other.ts'})
 function shadow(worker) {return {plugins:[worker({strategies:'injectManifest', srcDir:'src', filename:'shadow.ts'})]}}
 export default {plugins:[
 worker({strategies: 'injectManifest', srcDir:'src', filename:'sw.ts'}),
 worker({strategies: 'generateSW', srcDir:'src', filename:'generated.ts'}),
 worker({strategies: 'injectManifest', srcDir:'src', filename:'disabled.ts', disable:true}),
 worker({strategies: 'injectManifest', srcDir:'src', filename:'conditional.ts', disable:flag}),
 worker({strategies: 'injectManifest', srcDir:'src', filename:'spread.ts', ...options}),
 VitePWA({strategies: 'injectManifest', srcDir:'src', filename:'unrelated.ts'})
 ]}`}, files, files, files[1:2], files[2:])
}

func TestWorkerCacheOptionsDoNotOverrideSource(t *testing.T) {
	const config = "client/vite.config.js"
	files := []string{config, "client/assets/cache.js", "client/assets/changed.js", "client/assets/unsafe.js",
		"client/assets/key.js", "client/assets/cache.ts", "client/assets/override.js"}
	assertEntryPoints(t, "/project", map[string]string{config: `
import { VitePWA } from 'vite-plugin-pwa'
export default { plugins: [
  VitePWA({strategies:'injectManifest', srcDir:'assets', filename:'cache.js', disable:false,
    injectManifest: {globIgnores:['*.html'], maximumFileSizeToCacheInBytes: 2 * 1024 }}),
  VitePWA({strategies:'injectManifest', srcDir:'assets', filename:'changed.js', injectManifest:{swSrc:'other.js'}}),
  VitePWA({strategies:'injectManifest', srcDir:'assets', filename:'unsafe.js', injectManifest:{...overrides}}),
  VitePWA({strategies:'injectManifest', srcDir:'assets', filename:'key.js', injectManifest:{[key]:'other.js'}}),
  VitePWA({strategies:'injectManifest', srcDir:'assets', filename:'override.js', injectManifest:{rollupOptions:{input:'other.js'}}})
] }`}, files, files, files[1:2], files[2:])
}

func TestWebpackConfiguredLoader(t *testing.T) {
	const config = "server/webpack.config.cjs"
	files := []string{config, "server/lib/rewrite.js", "server/lib/rewrite.ts", "server/lib/unused.js", "server/lib/local.js",
		"server/lib/other.js", "server/lib/dynamic.js"}
	assertEntryPoints(t, "/project", map[string]string{config: `
const path = require("node:path")
const local = require("./path")
module.exports = {
  module:{rules:[
    {loader:path.resolve(__dirname,"lib/rewrite.js")},
    {loader:local.resolve(__dirname,"lib/local.js")},
    {loader:path.resolve(__dirname,"lib/other.js"),...overrides},
    {loader:path.resolve(base,"lib/dynamic.js")}
  ]},
  other:{loader:path.resolve(__dirname,"lib/unused.js")}
}`}, files, files, files[1:2], files[2:])
}

func TestViteInputListSpread(t *testing.T) {
	const config = "web/vite.config.ts"
	files := []string{config, "web/ui/home.ts", "web/ui/home.js", "web/ui/stale.ts", "web/ui/other.ts", "web/ui/fake.ts"}
	assertEntryPoints(t, "/project", map[string]string{config: `
import assets from 'laravel-vite-plugin'
import fake from './assets'
export default async function create() {
  const entries = ['ui/home.ts','style.css']
  const stale = ['ui/stale.ts']
  stale.pop()
  const ignored = ['ui/other.ts']
  const other = ['ui/fake.ts']
  const extra = await plugins()
  return {plugins:[assets({input:[...entries,...extra,...stale]}),fake({input:[...other]})]}
}`}, files, files, files[1:2], files[2:])
}

func TestConfigReachability(t *testing.T) {
	const vite = "vite.config.js"
	const electron = "electron.vite.config.js"
	viteFiles := []string{vite, "ui/old.ts", "ui/ignored.ts", "ui/override.ts"}
	assertEntryPoints(t, "/project", map[string]string{vite: `
import { VitePWA } from 'vite-plugin-pwa'
const retired = {plugins: [VitePWA({strategies:'injectManifest', srcDir:'ui', filename:'old.ts'})]}
const oldBuild = {input:'ui/ignored.ts'}
export default {build:{rollupOptions:{input:'ui/override.ts', ...settings}}}`}, viteFiles, viteFiles, nil, viteFiles[1:])
	files := []string{electron, "ui/live.ts", "ui/old.ts", "ui/spread.ts", "ui/duplicate.ts", "ui/nested.ts"}
	assertEntryPoints(t, "/project", map[string]string{electron: `
import {defineConfig} from 'electron-vite'
const retired = {preload:{build:{rollupOptions:{input:'ui/old.ts'}}}}
export default make()
function make(){return defineConfig(() => active())}
function active() {
 function unused(){return {main:{build:{rollupOptions:{input:'ui/nested.ts'}}}}}
 return {
   main: {build:{rollupOptions:{input:'ui/spread.ts', ...options}}},
   renderer: {build:{rollupOptions:{input:'ui/duplicate.ts', input:other}}},
   preload: {envDir, build:{rollupOptions:{input:'ui/live.ts'}}}
 }
}`}, files, files, files[1:2], files[2:])
}

func TestViteInputBesideHook(t *testing.T) {
	const config = "vite.config.mts"
	files := []string{config, "ui/shell.tsx", "ui/nested.ts", "ui/overridden.ts", "ui/computed.ts"}
	assertEntryPoints(t, "/project", map[string]string{config: `
import {defineConfig} from 'vite'
export default () => {
 return defineConfig({
   build: {rollupOptions: {
     onwarn() { return {input: './ui/nested.ts'} },
     input: {shell: './ui/shell.tsx'}
   }},
   plugins: [
     plugin({input: './ui/overridden.ts', input() {}}),
     plugin({input: './ui/computed.ts', [key]() {}})
   ]
 })
}`}, files, files, files[1:2], files[2:])
}

func TestWebpackNamedConfigEntry(t *testing.T) {
	const config = "shell/webpack.config.renderer.mjs"
	files := []string{config, "shell/lib/root.ts", "shell/lib/root.js", "shell/lib/spare.ts"}
	assertEntryPoints(t, "/project", map[string]string{config: `
import * as path from 'node:path'
const config = {entry: {page:path.resolve(__dirname,'lib/root.ts')}, output:{filename:'lib/spare.ts'}}
export default () => config`}, files, files, files[1:2], files[2:])
	assertEntryPoints(t, "/project", map[string]string{config: `
import * as path from './helper'
export default {entry: {page:path.resolve(__dirname,'lib/root.ts')}}`}, files, files, nil, files[1:])
}

func TestDefaultElectronPreload(t *testing.T) {
	const config = "shell/electron.vite.config.ts"
	const setup = "import {defineConfig as make} from 'electron-vite'; export default make("
	files := []string{config, "shell/src/preload/index.ts", "shell/src/preload/other.ts"}
	for _, example := range []struct {
		source     string
		referenced bool
	}{
		{setup + "{preload:{build:{externalizeDeps:false}}})", true},
		{setup + "{main:{build:{}}})", false},
		{setup + "{preload:{build:{rollupOptions:{input:dynamic()}}}})", false},
		{setup + "{preload:{root:'custom'}})", false},
		{setup + "{preload:{...options}})", false},
		{"export default make({preload:{}})", false},
	} {
		t.Run(example.source, func(t *testing.T) {
			used := 1
			if example.referenced {
				used++
			}
			assertEntryPoints(t, "/project", map[string]string{config: example.source}, files, files, files[1:used], files[used:])
		})
	}
	twins := append(files, "shell/src/preload/index.js")
	assertEntryPoints(t, "/project", map[string]string{config: setup + "{preload:{}})"}, twins, twins, nil, twins[1:])
}
