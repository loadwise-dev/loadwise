package frontendfrontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestAWidgetFunctionHoldsItsOwnComponents(t *testing.T) {
	for _, sample := range []struct {
		outer string
		want  bool
	}{
		{"'use no memo'\n'widget'", true},
		{"'widget'", true},
		{"'use client'", false},
		{"const name = 'widget'", false},
	} {
		file := parse(t, "/widget.tsx", "function Widget() {\n"+sample.outer+"\nfunction Row() { return null }\nreturn <Row />\n}")
		var row *ast.Node
		var find func(node *ast.Node) bool
		find = func(node *ast.Node) bool {
			if ast.IsFunctionDeclaration(node) && node.Name().Text() == "Row" {
				row = node
			}
			return node.ForEachChild(find)
		}
		file.AsNode().ForEachChild(find)
		if got := runsAsWidget(enclosingFunction(row)); got != sample.want {
			t.Errorf("%q: runsAsWidget = %v, want %v", sample.outer, got, sample.want)
		}
	}
}
