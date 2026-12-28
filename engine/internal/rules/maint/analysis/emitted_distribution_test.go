package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestJSweetGeneratedClassScope(t *testing.T) {
	const name = "/project/src/model.js"
	const output = `var __extends = (this && this.__extends) || function (d, b) {};
/* Generated from Java with JSweet 2.0.0 - http://www.jsweet.org */
var example;
(function (example) {
  var Widget = (function (_super) {
    __extends(Widget, _super);
    function Widget() {}
    Widget.prototype.work = function () {
      if (enabled) run();
    };
    return Widget;
  }(example.Base));
  example.Widget = Widget;
  Widget["__class"] = "example.Widget";
  function custom() { if (enabled) run(); }
})(example || (example = {}));
function local() { if (enabled) run(); }
`
	for _, test := range []struct {
		text string
		line int
		want bool
	}{
		{output, 9, true},
		{strings.ReplaceAll(output, "\n", "\r\n"), 9, true},
		{output, 15, false},
		{output, 17, false},
		{strings.Replace(output, "Generated from Java with JSweet", "Notes", 1), 9, false},
		{strings.Replace(output, "example.Widget\"", "example.Other\"", 1), 9, false},
		{strings.Replace(output, "__extends(Widget", "__extends(Other", 1), 9, false},
		{strings.Replace(output, "Widget[\"__class\"]", "// Widget[\"__class\"]", 1), 9, false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, test.text, core.ScriptKindJS)
		if len(source.Diagnostics()) != 0 {
			t.Fatal("invalid fixture")
		}
		for _, id := range []string{"high-branch-complexity", "deep-control-flow", "unused-local-variable"} {
			finding := rule.NewFinding(name, test.line, 7, id, "")
			ContextualizeEmittedStyle(source, []*rule.Finding{finding})
			if contextual := finding.String("contextualReason") != ""; contextual != (test.want && id != "unused-local-variable") {
				t.Errorf("%s line %d contextual=%v for %s", id, test.line, contextual, test.text)
			}
		}
	}
}

func TestRollupNamespaceDuplicates(t *testing.T) {
	const helper = `function _mergeNamespaces(n, m) {
    m.forEach(function (e) {
      Object.keys(e).forEach(function (k) {
        var d = Object.getOwnPropertyDescriptor(e, k);
        Object.defineProperty(n, k, d);
      });
    });
    return Object.freeze(n);
}
`
	const use = "var combined = /*#__PURE__*/_mergeNamespaces({ __proto__: null, default: library }, [library]);\n"
	const body = "function format$1(value) { const left = value.slice(1).trim().toLowerCase(); if (left.length>10) return left.slice(0,10); return left + value.trim().toUpperCase() + left.trim().slice(0, 1); }\n"
	const export = "export { combined, format$1 as format };\n"
	bundle := helper + strings.Repeat("// library\n", 5000) + use + body + export
	for _, test := range []struct {
		text      string
		localPair bool
		want      bool
	}{
		{bundle, false, true},
		{strings.Replace(bundle, "/*#__PURE__*/", "", 1), false, true},
		{bundle, true, false},
		{bundle + "logLocal();", false, false},
		{strings.Replace(bundle, use, "", 1), false, false},
		{strings.Replace(bundle, use, "//"+use, 1), false, false},
		{strings.Replace(bundle, "format$1 as format", "/*format$1 as format*/ format$1", 1), false, false},
		{strings.Replace(bundle, "as format", "as show", 1), false, false},
		{strings.Replace(bundle, "getOwnPropertyDescriptor", "keys", 1), false, false},
		{helper + use + body + export, false, false},
	} {
		index := CreateDuplicateIndexOn(vfstest.FromMap(map[string]string{}, true))
		const name = "/project/libs/widgets.js"
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, test.text, core.ScriptKindJS)
		if len(source.Diagnostics()) != 0 {
			t.Fatal("invalid fixture")
		}
		index.Add(source, "libs/widgets.js")
		index.Add(parseSource(body), "src/local.ts")
		if test.localPair {
			index.Add(parseSource(body), "src/other.ts")
		}
		findings := index.Findings()
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != test.want {
			t.Errorf("size %d localPair=%v expected contextual=%v, got %v", len(test.text), test.localPair, test.want, findings)
		}
	}
}
