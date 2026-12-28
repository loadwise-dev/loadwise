package authcryptosecrets

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestEnvValueBehindAJSDocCast(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.js": "use(/** @type {any} */ (process.env.KEY));\n"})
	call := testprogram.Find(project.File(t, "main.js"), ast.IsCallExpression)
	if !suppliesEnvValue(call.Arguments()[0]) {
		t.Error("the cast environment read was not seen")
	}
}
