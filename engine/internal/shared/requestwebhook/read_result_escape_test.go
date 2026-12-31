package requestwebhook

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A document that leaves the read through a shorthand property or an indexed element can still be
// used as a document, so the result is not proven to be plain output.
func TestReadResultEscapesBeforeItIsReturned(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"returned", "return users;", true},
		{"shorthand returned too", "if (users.length) { return { users }; } return users;", true},
		{"shorthand serialized too", "res.json({ users }); return users;", true},
		{"shorthand handed to a helper", "await enrich({ users }); return users;", false},
		{"shorthand stored", "const wrapper = { users }; wrapper.users[0].save(); return users;", false},
		{"callback element in a shorthand helper", "users.forEach((user) => { notify({ user }); }); return users;", false},
		{"callback element in a returned shorthand", "users.map((user) => ({ user })); return users;", true},
		{"element field read", "const first = users[0]; log(first.name); return users;", true},
		{"element stored and saved", "const first = users[0]; await first.save(); return users;", false},
		{"element stored and read", "const first = users[0]; if (first) { return users; } return users;", true},
		{"element field stored", "const first = users[0]; const name = first.name; return users;", true},
		{"element handed to a helper", "await enrich(users[0]); return users;", false},
		{"element assigned away", "other = users[0]; return users;", false},
		{"element serialized", "res.json(users[0]); return users;", true},
	}
	for _, test := range cases {
		project := testprogram.New(t, map[string]string{"main.ts": `declare function enrich(value: any): Promise<void>;
declare function notify(value: any): void;
declare function log(value: string): void;
declare const res: { json(value: unknown): void };
declare let other: unknown;
declare function read(): Promise<{ name: string; save(): Promise<void> }[]>;
export async function handler() {
	const users = await read();
	` + test.body + `
}
`})
		var declaration *ast.Node
		for _, node := range tsx.Preorder(project.File(t, "main.ts")) {
			if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Name().Text() == "users" {
				declaration = node
			}
		}
		if got := IsVariableReturnedOrSerialized(declaration, project.Checker, true); got != test.want {
			t.Errorf("%s: returned or serialized = %v, want %v", test.name, got, test.want)
		}
	}
}
