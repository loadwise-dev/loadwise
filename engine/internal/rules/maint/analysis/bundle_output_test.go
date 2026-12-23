package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestBundlerOutputIsKnownByItsHeadOrItsSizeAndName(t *testing.T) {
	const bootstrap = `/* Library license */
/******/
(function (modules) { // webpackBootstrap
  /******/
  function __webpack_require__(moduleId) { return modules[moduleId](); }
  return __webpack_require__(0);
})([function () { return 1; }]);`
	large := strings.Repeat("export const value = 1;\n", 3000)
	for _, sample := range []struct {
		path, text string
		want       bool
	}{
		{"static/ui.js", "/*! For license information please see ui.js.LICENSE.txt */\nconst a = 1;", true},
		{"static/ui.js", "!(function webpackUniversalModuleDefinition(root, factory) {})(this);", true},
		{"static/ui.js", "/******/ (() => { // webpackBootstrap\n})();", true},
		{"static/ui.js", bootstrap, true},
		{"static/ui.js", strings.ReplaceAll(bootstrap, "\n", "\r\n"), true},
		{"static/ui.js", bootstrap + "\nstartApplication();", false},
		{"src/embed.js", "showExample(`" + bootstrap + "`);", false},
		{"src/loader.js", strings.ReplaceAll(bootstrap, "__webpack_require__", "load"), false},
		{"src/loader.js", "// function __webpack_require__(id)\n" + strings.ReplaceAll(bootstrap, "__webpack_require__", "load"), false},
		{"src/loader.ts", bootstrap, false},
		{"static/app-bundle.js", large, true},
		{"scripts/measure-web-bundle.js", "console.log('size');", false},
		{"src/values.js", large, false},
		{"webpack.config.js", "module.exports = { banner: 'For license information please see x.LICENSE.txt' };", false},
		{"src/banner.ts", "/*! For license information please see ui.js.LICENSE.txt */\n", false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + sample.path, Path: tspath.Path("/" + sample.path)}, sample.text, core.ScriptKindTS)
		if got := GeneratedSource(file, sample.path); got != sample.want {
			t.Errorf("%s %.60q: generated = %v, want %v", sample.path, sample.text, got, sample.want)
		}
	}
}
