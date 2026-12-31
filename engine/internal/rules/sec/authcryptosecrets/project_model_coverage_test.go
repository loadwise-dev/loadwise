package authcryptosecrets

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestRouterParentsStayLocalToSource(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"mounted.ts": "const app = make(), group = make(), routes = make(); app.use(group); group.use(routes);",
		"empty.ts":   "export {};",
	})
	file := project.File(t, "mounted.ts")
	parents := parentRouters(project.Engine, file, project.Checker)
	declaration := func(name string) *ast.Node {
		return testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsVariableDeclaration(node) && node.Name().Text() == name
		})
	}
	app, routes := declaration("app"), declaration("routes")
	if !mountedOnInFile(routes, app, parents) || mountedOnInFile(app, routes, parents) {
		t.Fatal("expected the nested router to be mounted only in the declared direction")
	}
	if len(parentRouters(project.Engine, project.File(t, "empty.ts"), project.Checker)) != 0 {
		t.Fatal("an unrelated file inherited the router graph")
	}
}
