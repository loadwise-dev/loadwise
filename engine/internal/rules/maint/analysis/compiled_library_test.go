package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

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
