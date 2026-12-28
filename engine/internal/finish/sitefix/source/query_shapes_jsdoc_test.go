package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestExtraConfigListBehindAJSDocCast(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.js": "pgTable('a', {}, (table) => /** @type {any} */ ([index('i').on(table.id)]));\n",
	})
	if !isExtraConfigList(testprogram.Find(project.File(t, "main.js"), ast.IsArrayLiteralExpression)) {
		t.Error("the cast list was not seen as the table's extra config")
	}
}
