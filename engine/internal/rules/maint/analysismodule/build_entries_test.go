package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestElectronRendererScriptRoot(t *testing.T) {
	const config = "app/electron.vite.config.ts"
	const page = "app/src/renderer/aux.html"
	const other = "app/src/renderer/spare.html"
	files := []string{config, "app/src/renderer/src/view.tsx", "app/src/view.tsx", "app/src/renderer/src/spare.tsx"}
	contents := map[string]string{
		page:  `<script type="module" src="/src/view.tsx"></script>`,
		other: `<script type="module" src="/src/spare.tsx"></script>`,
		config: `import { defineConfig } from 'electron-vite'
import {resolve} from 'path'
export default defineConfig({renderer:{build:{rollupOptions:{
 input: { aux:resolve(__dirname, 'src/renderer/aux.html') }
}}}})`,
	}
	inventory := append([]string{page, other, "app/package.json"}, files...)
	assertEntryPoints(t, "/project", contents, inventory, files, files[1:2], files[2:])
	contents[config] = strings.Replace(contents[config], "renderer:{", "renderer:{root:'other',", 1)
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files[1:2])
}

func TestWebpackLauncherPrepends(t *testing.T) {
	const script = "cli/start.js"
	files := []string{script, "webpack.config.js", "cli/web/reloader.js", "cli/web/setup.js", "cli/web/stale.js", "cli/web/dynamic.js", "cli/web/local.js"}
	contents := map[string]string{
		"package.json": `{"scripts":{"start":"cross-env MODE=dev node cli/start.js"},"devDependencies":{"webpack-dev-server":"4"}}`,
		script: `const webpack = require("webpack")
const config = require("../webpack.config")
const path = require("path")
const local = require("./local")
const unused = path.resolve(__dirname,"web/stale.js")
function retired() { config.entry['main'] = [path.resolve(__dirname,'web/stale.js')].concat(config.entry['main']) }
if (reload) {
  config.entry['main'] = [
    path.resolve(__dirname, ` + "`web/reloader.js?port=${port}`" + `),
    path.resolve(__dirname, "web/setup.js"),
    path.resolve(__dirname, ` + "`web/${name}.js?port=${port}`" + `),
    local.resolve(__dirname, "web/local.js"),
  ].concat(config.entry['main'])
}
const compiler = webpack(config)`,
	}
	inventory := append([]string{"package.json"}, files...)
	assertEntryPoints(t, "/project", contents, inventory, files, files[2:4], files[4:])
	manifest := contents["package.json"]
	contents["package.json"] = strings.Replace(manifest, "node cli", "echo node cli", 1)
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files[2:])
	contents["package.json"] = manifest
	contents[script] = strings.Replace(contents[script], "webpack(config)", "webpack(other)", 1)
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files[2:])
}

type entryReadCounter struct {
	vfs.FS
	reads map[string]int
}

func (counter entryReadCounter) ReadFile(file string) (string, bool) {
	counter.reads[withForwardSlashes(file)]++
	return counter.FS.ReadFile(file)
}

func TestThinkReadsControllersOnceWithinBudget(t *testing.T) {
	const controller = "src/controller/live.js"
	const large = "src/controller/large.js"
	const middleware = "src/config/middleware.js"
	files := map[string]string{
		"/repo/index.js": `const App = require('thinkjs'), path = require('path')
module.exports = () => new App({APP_PATH:path.join(__dirname,'src')})`,
		"/repo/" + middleware: `module.exports = ['controller','controller',{handle:'feed'}]`,
		"/repo/" + controller: `module.exports = class Live {}`,
		"/repo/" + large:      strings.Repeat(" ", maintanalysis.MaxConsumerBytes+1),
	}
	fs := entryReadCounter{vfstest.FromMap(files, true), map[string]int{}}
	const feed = "src/middleware/feed.js"
	explicit := map[string]bool{}
	addThinkEntries(fs, "/repo", ".", jskit.NewSet("index.js", middleware, controller, large, feed), explicit)
	if !explicit[controller] || !explicit[feed] || fs.reads["/repo/"+controller] != 1 || fs.reads["/repo/"+large] != 0 {
		t.Fatalf("entries %v, reads %v", explicit, fs.reads)
	}
}

func TestThinkApplicationBindings(t *testing.T) {
	files := []string{"site/index.js", "site/src/config/middleware.js", "site/src/config/router.js", "site/src/config/extend.js",
		"site/src/middleware/feed.js", "site/src/controller/board.js", "site/src/middleware/spare.js", "site/src/config/spare.js",
		"site/src/controller/helpers.js", "site/old/controller/board.js"}
	inventory := append([]string{"site/package.json"}, files...)
	contents := map[string]string{
		"site/package.json": `{"dependencies":{"thinkjs":"4"}}`,
		files[0]: `const App = require('thinkjs'), path = require('node:path')
module.exports = () => new App({APP_PATH:path.join(__dirname, 'src')})`,
		files[1]: `module.exports = [{handle:'feed'}, 'controller']`,
		files[5]: `module.exports = class Board extends Base {}`,
		files[8]: `module.exports = function helper() {}`,
	}
	assertEntryPoints(t, "/project", contents, inventory, files, files[2:6], files[6:])
	contents[files[0]] = `const App = require('./other'); new App({APP_PATH:path.join(__dirname,'src')})`
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files[2:])
}

func TestGulpSourceList(t *testing.T) {
	const config = "pkg/gulpfile.js"
	files := []string{config, "pkg/web/site.js", "pkg/web/demo.js", "pkg/web/spare.js", "pkg/web/fake.js", "pkg/web/old.js", "pkg/web/other.js"}
	assertEntryPoints(t, "/project", map[string]string{config: `
(function(){
 var build=require('gulp'), local=require('./other')
 var sources={js:['web/site.js','web/demo.js'], unused:['web/spare.js'], fake:['web/fake.js']}
 var retired={js:['web/old.js']}
 retired.js = other
 build.src(retired.js)
 build.src(['web/other.js'], {cwd:'elsewhere'})
 build.task('bundle', function(){return build.src(sources.js, {sourcemaps:true}).pipe(minify())})
 local.src(sources.fake).pipe(minify())
})()`}, files, files, files[1:3], files[3:])
}

func TestTsdownEntryMaps(t *testing.T) {
	const config = "pkg/tsdown.config.ts"
	files := []string{config, "pkg/src/entries/browser.ts", "pkg/src/entries/browser.js", "pkg/src/entries/stale.ts", "pkg/src/entries/uncertain.ts"}
	assertEntryPoints(t, "/project", map[string]string{config: `
import {defineConfig as build} from 'tsdown'
const old = { entry: { old: './src/entries/stale.ts' }}
export default build([
  {...defaults, entry:{ client: './src/entries/browser.ts' }},
  {entry: './src/entries/uncertain.ts', ...overrides}
])`}, files, files, files[1:2], files[2:])
}

func TestWebpackExactAlias(t *testing.T) {
	const config = "tool/webpack.browser.config.js"
	files := []string{config, "src/compat.js", "tool/fallback.mjs", "src/unused.js", "src/prefix.js", "src/local.js", "src/compat.ts"}
	assertEntryPoints(t, "/project", map[string]string{config: `
const path = require('path')
const local = require('./path')
const old = {resolve:{alias:{'stale$':path.resolve(__dirname,'../src/unused.js')}}}
const active = {resolve:{alias:{
  '@vendor/api$':path.resolve(__dirname, '../src/compat.js'),
  side$:path.resolve(__dirname, 'fallback.mjs'),
  prefix:path.resolve(__dirname, '../src/prefix.js'),
  other$:local.resolve(__dirname, '../src/local.js')
}}}
module.exports = active`}, files, files, files[1:3], files[3:])
}
