package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// typescript-go puts a cast node inside the parentheses of a JSDoc cast, where the walk used to stop.
func TestLeadingAwaitBehindAJSDocCast(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.js": "async () => [/** @satisfies {any} */ (await load())];\n",
	})
	array := testprogram.Find(project.File(t, "main.js"), ast.IsArrayLiteralExpression)
	awaited, unhoist := leadingAwait(array.AsArrayLiteralExpression().Elements.Nodes[0])
	if awaited == nil || unhoist {
		t.Errorf("await not found: %v, %v", awaited, unhoist)
	}
}
