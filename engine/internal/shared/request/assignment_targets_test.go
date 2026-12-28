package request

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestTargetAssignsNameThroughPatterns(t *testing.T) {
	cases := map[string]bool{
		"x = o":                 true,
		"({ x } = o)":           true,
		"({ a: x } = o)":        true,
		"({ ...x } = o)":        true,
		"({ a: { b: x } } = o)": true,
		"[x] = o":               true,
		"[...x] = o":            true,
		"[[y], ...[x]] = o":     true,
		"({ x: y } = o)":        false,
		"({ a: y, ...z } = o)":  false,
		"[y] = o":               false,
		"o.x = 1":               false,
	}
	for statement, expected := range cases {
		project := testprogram.New(t, map[string]string{"a.ts": "declare let x: any, y: any, z: any, o: any;\n" + statement + ";\n"})
		file := project.File(t, "a.ts")
		declared := testprogram.Find(file, ast.IsVariableDeclaration)
		assignment := testprogram.Find(file, ast.IsBinaryExpression)

		actual := targetAssignsName(assignment.AsBinaryExpression().Left, "x", securitybindings.BindingScopeOf(declared.Name()))
		if actual != expected {
			t.Errorf("%s: assigns x = %v, want %v", statement, actual, expected)
		}
	}
}
