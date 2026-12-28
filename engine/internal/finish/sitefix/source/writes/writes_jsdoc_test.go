package writes

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestWithoutParenthesesThroughAJSDocCast(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.js": "load(/** @type {any} */ (keys));\n"})
	call := testprogram.Find(project.File(t, "main.js"), ast.IsCallExpression)
	if inner := withoutParentheses(call.Arguments()[0]); !ast.IsIdentifier(inner) {
		t.Errorf("stopped at %v", inner.Kind)
	}
}
