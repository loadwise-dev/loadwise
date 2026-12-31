package securitybindingsexpress

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// `continue outer` from a nested loop reaches the outer incrementor without whatever the rest of the
// outer body would have checked.
func TestLabeledContinueFromANestedLoop(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"skips the check", "for (const id of request.ids) { if (id) continue outer; } await requireUser(request);", true},
		{"after the check", "await requireUser(request); for (const id of request.ids) { if (id) continue outer; }", false},
		{"continues only the inner loop", "for (const id of request.ids) { if (id) continue; } await requireUser(request);", false},
	}
	for _, test := range cases {
		project := testprogram.New(t, map[string]string{"route.ts": `declare function requireUser(request: any): Promise<void>;
declare const db: any;
export async function action({ request }: { request: any }) {
	outer: for (let i = 0; i < 3; await db.user.deleteMany({}), i++) { ` + test.body + ` }
	return null;
}
`})
		var action *ast.Node
		for _, node := range tsx.Preorder(project.File(t, "route.ts")) {
			if ast.IsFunctionDeclaration(node) && node.Body() != nil {
				action = node
			}
		}
		if got := HasUnguardedWrite(action, project.Checker).Unguarded; got != test.want {
			t.Errorf("%s: unguarded = %v, want %v", test.name, got, test.want)
		}
	}
}
