package evidencefrontendseo

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestAngularSkipsNonRouterArrays(t *testing.T) {
	const name = "/site/routes.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name},
		"const routes = [{ path: 'start', title: 'Start' }, { path: 'finish', component: End }]", core.ScriptKindTS)
	CheckAngularRouteTitles(file, rule.NewContext(nil, nil, file, "perf"))
}

func TestRoutePathSegments(t *testing.T) {
	const name = "/site/routes.ts"
	for _, test := range []struct {
		source string
		want   []string
	}{
		{"", []string{}},
		{"'///'", []string{}},
		{"'/store//قسم/ /products/'", []string{"store", "قسم", " ", "products"}},
		{"dynamic", nil},
	} {
		properties := make(map[string]*ast.Node)
		if test.source != "" {
			file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, test.source, core.ScriptKindTS)
			properties["path"] = file.Statements.Nodes[0].Expression()
		}
		got := pathSegments(properties)
		if (got == nil) != (test.want == nil) || !slices.Equal(got, test.want) {
			t.Errorf("pathSegments(%q) = %#v, want %#v", test.source, got, test.want)
		}
	}
}
