package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

var wrapperRules = []string{"large-module", "deep-control-flow", "high-branch-complexity", "long-parameter-list",
	"var-declaration", "unused-local-variable", "unused-local-function", "arguments-object"}

func checkWrapper(t *testing.T, label, text, target string, want bool) {
	t.Helper()
	const name = "/project/src/assets/module.js"
	before, _, found := strings.Cut(text, target)
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, text, core.ScriptKindJS)
	if !found || len(source.Diagnostics()) != 0 {
		t.Fatalf("%s: invalid fixture", label)
	}
	line, column := strings.Count(before, "\n")+1, len(before)-strings.LastIndex(before, "\n")
	for _, id := range append([]string{"stray-console"}, wrapperRules...) {
		finding := rule.NewFinding(name, line, column, id, "")
		if id == "large-module" {
			finding = rule.NewFinding(name, 1, 1, id, "")
		}
		ContextualizeEmittedStyle(source, []*rule.Finding{finding})
		if got := finding.String("contextualReason") != ""; got != (want && id != "stray-console") {
			t.Errorf("%s: %s contextual=%v", label, id, got)
		}
	}
}

func TestEmscriptenFactory(t *testing.T) {
	const tail = `
if (typeof exports === 'object' && typeof module === 'object') module.exports = Factory;
else if (typeof define === 'function' && define['amd']) define([], () => Factory);
`
	const arrow = `var Factory = (() => {
  var _scriptDir = typeof document !== 'undefined' && document.currentScript ? document.currentScript.src : undefined;
  if (typeof __filename !== 'undefined') _scriptDir = _scriptDir || __filename;
  return function (moduleArg = {}) {
    var Module = moduleArg;
    var wasmMemory, wasmTable;
    function preRun() { if (Module['preRun']) { run(); } }
    return moduleArg.ready;
  };
})();`
	const target = "function preRun"
	const formatted = `/*
Permission is hereby granted to use, copy, modify and merge.
*/

var Factory = (function () {
  var _scriptDir = document.currentScript.src;
  if (typeof __filename !== "undefined") {
    _scriptDir = _scriptDir || __filename;
  }
  return function (Factory) {
    Factory = Factory || {};

    var Module = typeof Factory !== "undefined" ? Factory : {};
    var wasmMemory;
    function preRun() { if (Module["preRun"]) { Module["preInit"](); } }
    return Factory.ready;
  };
})();
if (typeof exports === "object" && typeof module === "object") {
  module.exports = Factory;
  module.exports.default = Factory;
} else if (typeof define === "function" && define["amd"]) {
  define([], function () {
    return Factory;
  });
} else if (typeof exports === "object") exports["Factory"] = Factory;
`
	const async = `// This code implements the MODULARIZE setting.
var Factory = (() => {
  var _scriptName = globalThis.document?.currentScript?.src;
  return async function(moduleArg = {}) {
    var moduleRtn;
    var Module = moduleArg;
    function preRun() { return wasmMemory; }
    wasmExports = await createWasm(wasmTable);
    return Module;
  };
})();`
	checkWrapper(t, "arrow", arrow+tail, target, true)
	checkWrapper(t, "carriage returns", strings.ReplaceAll(arrow+tail, "\n", "\r\n"), target, true)
	checkWrapper(t, "formatted", formatted, target, true)
	checkWrapper(t, "async", async+tail, target, true)

	const local = "function local() { work(); }\n"
	replaced := func(old, replacement string) string {
		text := strings.Replace(arrow+tail, old, replacement, 1)
		if text == arrow+tail {
			t.Fatalf("fixture does not contain %q", old)
		}
		return text
	}
	for label, text := range map[string]string{
		"local code before":            local + arrow + tail,
		"local code after":             arrow + tail + local,
		"local code between":           arrow + "\n" + local + tail,
		"no export":                    arrow,
		"work in the export":           replaced("module.exports = Factory;", "{ module.exports = Factory; start(); }"),
		"another export":               replaced("module.exports = Factory;", "module.exports = local;"),
		"call in the export check":     replaced("typeof module === 'object')", "ready())"),
		"second declaration":           replaced("var Factory = ", "var other = 1, Factory = "),
		"local code in the wrapper":    replaced("  return function (", "  start();\n  return function ("),
		"work before Module":           replaced("    var Module", "    start();\n    var Module"),
		"other script variable":        strings.ReplaceAll(arrow+tail, "_scriptDir", "address"),
		"one runtime name":             strings.ReplaceAll(replaced("var wasmMemory, wasmTable;", ""), "['preRun']", ".run"),
		"runtime names in a comment":   replaced("var wasmMemory, wasmTable;", "// wasmMemory, wasmTable, wasmExports"),
		"runtime names in a message":   replaced("var wasmMemory, wasmTable;", "log('wasmMemory wasmTable wasmExports');"),
		"computed export target":       replaced("module.exports = Factory;", "module[start()] = Factory;"),
		"banner of a hand-edited copy": "// Edited to load the module from our own host.\n" + arrow + tail,
		"banner that names a change":   "// Changed locateFile to load the module from our own host.\n" + arrow + tail,
		"edit note before the export":  arrow + "\n// Patched: the module export was removed here." + tail,
		"edit note at the end":         arrow + tail + "// Fixed by hand, see docs/module.md\n",
	} {
		checkWrapper(t, label, text, target, false)
	}
	checkWrapper(t, "handwritten wrapper", "(() => { var Module = {}; function preRun() { return document.currentScript; } preRun(); })();", target, false)
	checkWrapper(t, "code that uses the runtime", "var Module = require('./factory');\nfunction preRun() { return [Module.wasmMemory, Module.wasmTable, Module.wasmExports]; }", target, false)
}

func TestReadableBrowserifyBundle(t *testing.T) {
	const inner = `(e, n, t) {
    function o(i, f) {
      if (!n[i]) {
        if (!e[i]) {
          const a = new Error(` + "`Cannot find module '${i}'`" + `)
          throw ((a.code = 'MODULE_NOT_FOUND'), a)
        }
        const p = (n[i] = { exports: {} })
        e[i][0].call(p.exports, function (r) { return o(e[i][1][r] || r) }, p, p.exports, r, e, n, t)
      }
      return n[i].exports
    }
    for (var u = typeof require === 'function' && require, i = 0; i < t.length; i++) o(t[i])
    return o
  }`
	const loader = ";(function () {\n  function r" + inner + "\n  return r\n})()"
	const modules = `({
  1: [
    function (require, module, exports) {
      function first(value) { return value }
    },
    {},
  ],
  2: [function (require, module, exports) { require('./first') }, { './first': 1 }],
}, {}, [2])
`
	const target = "function first"
	checkWrapper(t, "wrapped loader", loader+modules+"//# sourceMappingURL=bundle.js.map\n", target, true)
	checkWrapper(t, "loader itself", loader+modules, "function o", true)
	direct := "(function r" + strings.Replace(inner, "    for (var u = typeof require === 'function' && require, i = 0;", "    var u = typeof require === 'function' && require;\n    for (var i = 0;", 1) + ")"
	checkWrapper(t, "direct loader", direct+modules, target, true)

	const local = "function local() { work() }\n"
	for label, text := range map[string]string{
		"local code before":         local + loader + modules,
		"local code after":          loader + modules + ";" + local,
		"joined local code":         loader + strings.TrimSpace(modules) + ", start()",
		"banner":                    "/*! This is an edited version of a plugin. */\n" + loader + modules,
		"edit note at the end":      loader + modules + "// Edited: the first module keeps the focus.\n",
		"local code in the wrapper": strings.Replace(loader, "  return r\n", "  start()\n  return r\n", 1) + modules,
		"local code in the loader":  strings.Replace(loader, "    return o\n  }", "    start()\n    return o\n  }", 1) + modules,
		"another loader":            strings.Replace(loader, "e[i][0].call(", "start(", 1) + modules,
		"named modules":             loader + strings.Replace(modules, "  1: [", "  first: [", 1),
		"other module parameters":   loader + strings.Replace(modules, "(require, module, exports)", "(load, module, exports)", 1),
		"plain table":               loader + "({ 1: { run: function first() {} } }, {}, [1])",
	} {
		checkWrapper(t, label, text, target, false)
	}
}
