package scopemongoose

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A builder kept in a const is read up to the call that executes it.
func TestStepsOfAStoredQueryBuilder(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"executed later", `const qb = repo.createQueryBuilder("i"); qb.andWhere("a"); await qb.getMany();`, "andWhere getMany"},
		{"chained declaration", `const qb = repo.createQueryBuilder("i").where("a"); return qb.orderBy("b").getMany();`, "where orderBy getMany"},
		{"conditional filter", `const qb = repo.createQueryBuilder("i"); if (flag) { qb.andWhere("a"); } return qb.getMany();`, "andWhere? getMany"},
		{"conditional execution", `const qb = repo.createQueryBuilder("i"); if (flag) { qb.andWhere("a"); return qb.getMany(); }`, "andWhere getMany"},
		{"never executed", `const qb = repo.createQueryBuilder("i"); qb.andWhere("a");`, ""},
		{"handed to a helper", `const qb = repo.createQueryBuilder("i"); addScope(qb); return qb.getMany();`, ""},
		{"returned", `const qb = repo.createQueryBuilder("i"); qb.andWhere("a"); return qb;`, ""},
		{"filtered in a short circuit", `const qb = repo.createQueryBuilder("i"); flag && qb.andWhere("a"); return qb.getMany();`, ""},
		{"reassignable", `let qb = repo.createQueryBuilder("i"); return qb.getMany();`, ""},
	}
	for _, test := range cases {
		project := testprogram.New(t, map[string]string{"main.ts": `declare const repo: any;
declare const flag: boolean;
declare function addScope(builder: any): void;
export async function run() { ` + test.body + ` }
`})
		root := testprogram.Find(project.File(t, "main.ts"), func(node *ast.Node) bool {
			return ast.IsCallExpression(node) && methodName(node) == "createQueryBuilder"
		})
		got := ""
		steps, conditional := builderSteps(root, project.Checker)
		for _, step := range steps {
			if got != "" {
				got += " "
			}
			got += step.Name
			if conditional[step.Call] {
				got += "?"
			}
		}
		if got != test.want {
			t.Errorf("%s: steps = %q, want %q", test.name, got, test.want)
		}
	}
}
