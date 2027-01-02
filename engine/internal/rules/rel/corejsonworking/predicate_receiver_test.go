package corejsonworking

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestArrayPredicateReceiverOrder(t *testing.T) {
	const file = "predicates.ts"
	const source = `type Rows = number[];
type Borrowed = { filter: Rows["filter"] };
declare const rows: Rows, tuple: readonly [number, number], borrowed: Borrowed;
declare const custom: { filter(callback: (value: number) => Promise<boolean>): Rows };
declare const union: Rows | [number, number], mixed: Rows | Borrowed;
declare const overlap: Rows & { filter(callback: (value: number) => Promise<boolean>): Rows };
const keep = async (value: number) => value > 0;
const alias = rows;
alias["filter"](keep);
tuple.find(async value => value > 0);
union.some(keep);
mixed.filter(keep);
borrowed.filter(keep);
custom.filter(keep);
overlap.filter(keep);
rows.filter((value): value is 1 => value === 1);
rows.filter(async value => value === 1);
declare const optional: number[] | undefined;
if (optional) optional.filter(keep);
rows.map(value => [value]).filter(async ([value]) => value > 0);`
	// A previous rule may already have resolved all native signatures. The
	// result must match a fresh checker that sees the receivers first.
	for _, signatureFirst := range []bool{false, true} {
		project := testprogram.New(t, map[string]string{file: source})
		tree := project.File(t, file)
		context := rule.NewContext(project.Engine.Scan, project.Engine, tree, "rel")
		if signatureFirst {
			for _, node := range tsx.Preorder(tree) {
				if ast.IsCallExpression(node) {
					collections.IsStandardArrayCall(node, project.Checker)
				}
			}
		}
		var lines []int
		for _, finding := range CheckPromiseUsage(context, file, true) {
			if finding.RuleID() == asyncArrayPredicateRule {
				lines = append(lines, finding.Line())
			}
		}
		if want := []int{9, 10, 11, 17, 19, 20}; !slices.Equal(lines, want) {
			t.Errorf("signatureFirst=%t got lines %v, want %v", signatureFirst, lines, want)
		}
	}
}
