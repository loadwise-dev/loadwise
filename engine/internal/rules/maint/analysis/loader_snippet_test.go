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

func TestLoaderSnippet(t *testing.T) {
	const loader = `(function(w,d,s,u,n){w[n]=w[n]||function(){(w[n].q=w[n].q||[]).push(arguments)};
var tag=d.createElement(s),first=d.getElementsByTagName(s)[0];tag.async=1;tag.src=u;first.parentNode.insertBefore(tag,first);
})(window,document,'script','https://cdn.metrics.example/v2.js','metrics');
`
	const wrapped = `export function start(key) {
  var calls = window.metrics = window.metrics || [];
  calls.make = function (name) {
    return function () { calls.push([name].concat(Array.prototype.slice.call(arguments))); };
  };
  var tag = document.createElement("script");
  tag.src = "https://cdn.metrics.example/" + key + ".js";
  var first = document.getElementsByTagName("script")[0];
  first.parentNode.insertBefore(tag, first);
}
`
	for _, test := range []struct {
		name, text, at string
		want           bool
	}{
		{"immediately called", loader, "var tag", true},
		{"factory", wrapped, "arguments", true},
		{"factory variable", wrapped, "var calls", true},
		{"code after the loader", loader + "var later = 1;", "var later", false},
		{"another function", wrapped + "function own() { return list.push(arguments); }", "return list", false},
		{"local script", strings.ReplaceAll(wrapped, "https://cdn.metrics.example/", "/static/"), "var calls", false},
		{"no queue", strings.Replace(wrapped, "arguments", "name", 1), "var calls", false},
		{"no address", strings.Replace(wrapped, "tag.src =", "var address =", 1), "var calls", false},
		{"no insertion", strings.Replace(wrapped, "insertBefore(tag, first)", "remove()", 1), "var calls", false},
		{"large module function", "function app() {\n" + strings.Repeat("work();\n", 2000) + wrapped[len("export "):] + "var state = 1;\n}", "var state", false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/metrics.js", Path: "/app/metrics.js"}, test.text, core.ScriptKindJS)
		before := test.text[:strings.Index(test.text, test.at)]
		finding := rule.NewFinding("metrics.js", strings.Count(before, "\n")+1, len(before)-strings.LastIndex(before, "\n"), "var-declaration", "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(vfstest.FromMap(map[string]string{}, true), source, "/app", "metrics.js", findings)
		if got := findings[0].String("contextualReason") == loaderSnippetReason; got != test.want {
			t.Errorf("%s: got %v", test.name, got)
		}
	}
}
