package integrity

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// typescript-go puts a cast node inside the parentheses of a JSDoc cast, where these walks used to stop.
func TestJSDocCastsAreOnlyParentheses(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.js": "JSON.parse(/** @type {any} */ (request.body));\n(/** @type {any} */ (isAborted))();\n",
	})
	sourceFile := project.File(t, "main.js")
	parse := testprogram.Find(sourceFile, ast.IsCallExpression)
	if !isPlainInput(parse.Arguments()[0]) {
		t.Error("the cast request body is not a plain input")
	}
	if !readsVolatileState(sourceFile.AsNode()) {
		t.Error("the cast state check was not read")
	}
}
