package rel

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// `/** @type {any} */ return value` casts the returned expression in typescript-go's tree only.
func TestAwaitedResultBehindAJSDocCast(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.js": "async function read(handle) {\n  const pending = handle.readFile();\n  /** @type {any} */ return await pending;\n}\n",
	})
	receiver := testprogram.Find(project.File(t, "main.js"), func(node *ast.Node) bool {
		return ast.IsIdentifier(node) && node.Text() == "handle" && ast.IsPropertyAccessExpression(node.Parent)
	})
	if resourceEscapes(receiver, "handle") {
		t.Error("the awaited read was reported as escaping")
	}
}
