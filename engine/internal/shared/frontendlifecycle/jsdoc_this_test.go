package frontendlifecycle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// typescript-go adds a `this` parameter for a JSDoc `@this` tag, which TypeScript's tree does not have.
func TestJSDocThisTagIsNotAParameter(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.js": "stop();\n/** @this {any} */ function stop() { release(); }\n",
	})
	call := testprogram.Find(project.File(t, "main.js"), ast.IsCallExpression)
	if invokedBody(call, project.Checker) == nil {
		t.Error("the tagged function counts as taking a parameter")
	}
}
