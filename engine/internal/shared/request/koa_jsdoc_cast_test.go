package request

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// typescript-go puts a cast node inside the parentheses of a JSDoc cast, which hid the registration call.
func TestKoaHandlerBehindAJSDocCastIsARegistration(t *testing.T) {
	for _, tag := range []string{"type", "satisfies"} {
		project := testprogram.New(t, map[string]string{
			"main.js": "import Router from '@koa/router';\nconst router = new Router();\nrouter.get('/a', /** @" + tag + " {any} */ (async (ctx) => { ctx.body = 1; }));\n",
		})
		handler := testprogram.Find(project.File(t, "main.js"), ast.IsArrowFunction)
		if !IsKoaRegistration(handler) {
			t.Errorf("@%s: the handler was not seen as registered", tag)
		}
	}
}
