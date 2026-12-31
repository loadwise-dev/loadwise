package requestwebhook

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Every shorthand is found once, under the declaration it reads: the objects are numbered in source order.
func TestShorthandUsesOfEachBinding(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.ts": `declare function send(order: number, value: object): void;
const users = [1];
send(0, { users });
function outer(users: string[]) {
	send(1, { users });
	{ const users = [true]; send(2, { users }); send(3, { users: users }); }
	const inner = () => send(4, { users });
	var again = 1; send(5, { again }); var again = 2;
}
class Service { constructor(private users: string[]) { send(6, { users }); } list() { send(7, { users }); } }
`})
	file := project.File(t, "main.ts")
	var got []string
	for _, node := range tsx.Preorder(file) {
		if !ast.IsVariableDeclaration(node) && !ast.IsParameterDeclaration(node) {
			continue
		}
		orders := []string{node.Name().Text()}
		for _, shorthand := range ShorthandUses(node, project.Checker) {
			call := tsx.FindAncestor(shorthand, ast.IsCallExpression)
			orders = append(orders, tsx.Arguments(call)[0].Text())
		}
		got = append(got, strings.Join(orders, " "))
	}
	want := []string{"order", "value", "users 0 7", "users 1 4", "users 2", "inner", "again 5", "again", "users 6"}
	if !slices.Equal(got, want) {
		t.Errorf("shorthands by binding = %q, want %q", got, want)
	}
}

func TestShorthandUsesOfOneLongFunction(t *testing.T) {
	const bindings = 10_000
	project := testprogram.New(t, map[string]string{"main.ts": "declare function send(value: object): void;\nexport function run() {\n" +
		strings.Repeat("{ const users = [1]; send({ users }); }\n", bindings) + "}\n"})
	found := 0
	jsretest.FinishesSoon(t, func() {
		for _, node := range tsx.Preorder(project.File(t, "main.ts")) {
			if ast.IsVariableDeclaration(node) {
				found += len(ShorthandUses(node, project.Checker))
			}
		}
	})
	if found != bindings {
		t.Errorf("found %d shorthands, want %d", found, bindings)
	}
}
