package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestCompiledLibraryArtifacts(t *testing.T) {
	check := func(text, id, target string, want bool) {
		t.Helper()
		const name = "/project/static/app.js"
		before, _, found := strings.Cut(text, target)
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, text, core.ScriptKindJS)
		if !found || len(source.Diagnostics()) != 0 {
			t.Fatalf("invalid fixture for %s", target)
		}
		finding := rule.NewFinding(name, strings.Count(before, "\n")+1, len(before)-strings.LastIndex(before, "\n"), id, "")
		ContextualizeEmittedStyle(source, []*rule.Finding{finding})
		if got := finding.String("contextualReason") != ""; got != want {
			t.Errorf("%s at %q: contextual=%v in %s", id, target, got, text)
		}
	}
	const local = "function local(a,b,c,d,e,f,g) { return a; }"
	const banner = "/**\n * TinyMCE version 7.1.2 (2025-04-16)\n */\n"
	const open = "(function () {\n    'use strict';\n"
	const plugin = "var global$1 = tinymce.util.Tools.resolve('tinymce.PluginManager');\n" +
		"var Plugin = () => global$1.add('widget', editor => editor);\nPlugin();\n})();"
	const coreRelease = "window.tinymce = tinymce; window.tinyMCE = tinymce; module.exports = tinymce;\n" +
		"exportToWindowGlobal(tinymce$1);\nexportToModuleLoaders(tinymce$1);\n})();"
	for _, release := range []string{plugin, coreRelease} {
		text := banner + open + local + "\n" + release
		check(text, "long-parameter-list", "function local", true)
		check(strings.ReplaceAll(text, "\n", "\r\n"), "long-parameter-list", "function local", true)
		check(strings.TrimPrefix(text, banner), "long-parameter-list", "function local", false)
		check(text+"\n"+local, "long-parameter-list", "function local", false)
		check(strings.TrimSuffix(text, ";")+", function other() {}", "long-parameter-list", "function local", false)
	}
	check(banner+open+local+"\n})();", "long-parameter-list", "function local", false)

	const worker = `(() => {
  var __defProp = Object.defineProperty;
  var __spreadProps = (a,b) => __defProps(a,__getOwnPropDescs(b));
  // bazel-out/linux-fastbuild/bin/packages/service-worker/worker/src/cache.mjs
  function handle(){ if (start) { if (ready) { while (next()) { work() } } } }
  // bazel-out/linux-fastbuild/bin/packages/service-worker/worker/main.mjs
  new Driver(scope, adapter, new CacheDatabase(adapter));
})();
/** @license Copyright Google LLC All Rights Reserved.
 * MIT-style license at https://angular.io/license
 */`
	check(worker, "deep-control-flow", "while", true)
	check(strings.ReplaceAll(worker, "bazel-out", "src"), "deep-control-flow", "while", false)
	check(worker+"\n"+local, "deep-control-flow", "while", false)
	check(strings.Replace(worker, "@license", "see", 1), "deep-control-flow", "while", false)

	const origin = "// This file is a modified version of \"node_modules/ace-builds/src/worker-css.js\".\n"
	const modules = `"no use strict";
!(function(window) {window.ace = window; window.define.amd = {};})(this);
ace.define("ace/worker/mirror", [], function(require, exports, module){});
ace.define("ace/mode/style_worker", [], function(require, exports, module){var custom = 3;});`
	check(origin+modules, "large-module", "//", true)
	check(origin+modules, "var-declaration", "var custom", false)
	check(modules, "large-module", "\"no", false)
	check(origin+modules+"\n"+local, "large-module", "//", false)
	check(origin+strings.Replace(modules, "(this);", "(this), runLocal();", 1), "large-module", "//", false)
	check(origin+strings.Replace(modules, "ace/mode/", "app/", 1), "large-module", "//", false)

	const prelude = `var __create = Object.create;
var __defProp = Object.defineProperty;
var __getOwnPropDesc = Object.getOwnPropertyDescriptor;
var __getOwnPropNames = Object.getOwnPropertyNames;
var __commonJS = (cb, mod) => function __require() {};
var __toESM = (mod, isNodeMode, target) => __copyProps(target, mod);
`
	const bundled = `// node_modules/example/dist/main.js
var require_example = __commonJS({
  "node_modules/example/dist/main.js"(exports, module) { var nested = 1; }
});
var custom = 2;`
	check(prelude+bundled, "var-declaration", "var __getOwnPropDesc", true)
	check(prelude+bundled, "var-declaration", "var nested", false)
	check(prelude+bundled, "var-declaration", "var custom", false)
	check(prelude+"var custom = 2;\n"+bundled, "var-declaration", "var custom", false)
	check(prelude, "var-declaration", "var __getOwnPropDesc", false)
	check(strings.Replace(prelude, "__toESM", "convert", 1)+bundled, "var-declaration", "var __getOwnPropDesc", false)
}

func TestCompiledLibraryComplexity(t *testing.T) {
	const browserify = `!function(run){if(define.amd)module.exports=run()}(function(){
	return (function(table){table[1][0].call(null)})({1:[function(_dereq_,module,exports){run()},{}]},{},[1])(1)
});`
	const release = "/*!\n * Widget JavaScript Library v2.3.4\n * Copyright Authors, MIT license\n */\n"
	const widget = `(function( global, factory ){module.exports = global.document ? factory() : null;}(this, function(window){
		if(define.amd)window.Widget = window.$ = Widget;
		return Widget;
	}));`
	const shim = "this.compilerImportScript = function() { };\n"
	const loader = "(function(global,factory){if(define.amd)module.exports = factory();})(this,init);\n"
	const modules = shim + loader + loader
	const module = "compiler.define('math', function() { return math; });\n"
	const runtime = "var COMPILED=!0,goog=goog||{};goog.global=this;goog.isDef=function(x){return x};goog.exportPath_=function(){};\n"
	const closure = "goog.run=function(){return goog.global.value};\n"
	const cljs = "cljs.core.foo.cljs$core$IFn$_invoke$arity$2=function(a,b){return a+b};\n"
	const local = "function local(){work()}\n"
	const joined = ",\nlocal = function(){work()}"
	for _, testCase := range []struct {
		text string
		line int
		want bool
	}{
		{browserify, 2, true},
		{"/** SomeLoader v1.0.0 */\n" + browserify, 3, true},
		{browserify + "\n" + local, 4, false},
		{strings.TrimSuffix(browserify, ";") + joined + "," + browserify, 4, false},
		{strings.Replace(browserify, "[0].call", ".call", 1), 2, false},
		{strings.Replace(browserify, "[1])(1)", "[1])", 1), 2, false},
		{release + widget, 6, true},
		{strings.ReplaceAll(release+widget, "\n", "\r\n"), 6, true},
		{release + local, 5, false},
		{release + strings.Replace(widget, "window.Widget", "window.Other", 1), 6, false},
		{release + widget + "\n" + local, 8, false},
		{release + strings.TrimSuffix(widget, ");") + joined + "," + strings.TrimPrefix(widget, "("), 9, false},
		{modules + module + local, 4, true},
		{modules + module + local, 5, false},
		{modules + strings.TrimSuffix(module, ";\n") + joined, 5, false},
		{shim + loader + module, 3, false},
		{runtime + closure + cljs + local, 2, true},
		{runtime + closure + cljs + local, 3, true},
		{runtime + closure + cljs + local, 4, false},
		{runtime + strings.TrimSuffix(closure, ";\n") + joined, 3, false},
		{runtime + strings.TrimSuffix(cljs, ";\n") + joined, 3, false},
		{"/*" + runtime + "*/\n" + cljs, 3, false},
		{runtime + "cljs.core.local=function(){work()};", 2, false},
	} {
		const name = "/project/vendor/widget.js"
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, testCase.text, core.ScriptKindJS)
		if len(source.Diagnostics()) > 0 {
			t.Fatalf("invalid fixture: %q", testCase.text)
		}
		header := testCase.text[:min(len(testCase.text), generatedHeaderLength)]
		for _, id := range []string{"high-branch-complexity", "deep-control-flow", "unused-local-variable"} {
			finding := rule.NewFinding(name, testCase.line, 1, id, "")
			contextualizeCompiledLibrary(source, header, []*rule.Finding{finding})
			if got := finding.String("contextualReason") != ""; got != (testCase.want && id != "unused-local-variable") {
				t.Errorf("%s at line %d: contextual=%v for %q", id, testCase.line, got, testCase.text)
			}
		}
	}
}
