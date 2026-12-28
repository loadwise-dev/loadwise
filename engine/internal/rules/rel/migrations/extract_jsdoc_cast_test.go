package migrations

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestExtractorsSkipJSDocCasts(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.js": "use(/** @satisfies {any} */ (false));\n"})
	argument := testprogram.Find(project.File(t, "main.js"), ast.IsCallExpression).Arguments()[0]
	if !isFalseLiteral(argument) {
		t.Error("the cast false literal was not seen")
	}
	if inner := unwrapExpression(argument); inner.Kind != ast.KindFalseKeyword {
		t.Errorf("unwrapping stopped at %v", inner.Kind)
	}
}
