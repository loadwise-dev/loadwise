package securitybindingsexpress

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A knex chain can begin with a step other than a filter before it reaches the delete.
func TestKnexChainsThatStartWithASource(t *testing.T) {
	cases := []struct {
		chain string
		want  bool
	}{
		{"db.select('*').from('t').where({ id: 1 }).del()", true},
		{"db.from('t').where({ id: 1 }).delete()", true},
		{"db.with('a', db('b')).from('t').where({ id: 1 }).delete()", true},
		{"db.withRecursive('a', db('b')).from('t').delete()", true},
		{"db.table('t').where({ id: 1 }).delete()", true},
		{"other.select('*').from('t').delete()", false},
		{"db.cache().from('t').delete()", false},
	}
	for _, test := range cases {
		project := testprogram.New(t, map[string]string{"main.ts": `import knex from "knex";
declare const other: any;
const db: any = knex({});
export const run = () => ` + test.chain + `;
`})
		var receiver *ast.Node
		for _, node := range tsx.Preorder(project.File(t, "main.ts")) {
			if ast.IsArrowFunction(node) {
				receiver = node.Body().Expression().Expression()
			}
		}
		if got := isKnexBuilder(receiver, project.Checker); got != test.want {
			t.Errorf("%s: knex builder = %v, want %v", test.chain, got, test.want)
		}
	}
}
