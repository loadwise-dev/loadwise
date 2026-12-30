package ormcartesian2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestArrayDrainUnconditionalShiftUses(t *testing.T) {
	cases := []struct {
		body string
		want int
	}{
		{"queue.shift();", 1},
		{"const value = queue.shift();", 1},
		{"consume(queue.shift());", 1},
		{"await consume((queue.shift()!));", 1},
		{"next = queue.shift();", 1},
		{"const value = consume(queue.shift());", 1},
		{"consume?.(queue.shift());", 0},
		{"sink?.consume(queue.shift());", 0},
		{"ready && consume(queue.shift());", 0},
		{"next ??= queue.shift();", 0},
		{"queue = refill(queue.shift());", 0},
		{"next = ready ? queue.shift() : 0;", 0},
		{"consume(other.shift());", 0},
		{"consume(() => queue.shift());", 0},
		{"consume(queue.shift()); break;", 0},
		{"consume(queue.shift()); queue.length = 0;", 0},
	}
	var script strings.Builder
	for index, test := range cases {
		fmt.Fprintf(&script, `async function run%d(queue: number[], other: number[], ready: boolean,
			consume: (value: unknown) => void, refill: (value: unknown) => number[], sink?: {consume(value: unknown): void}) {
			let next: number | undefined;
			while (queue.length) { %s }
		}
		`, index, test.body)
	}
	project := testprogram.New(t, map[string]string{"queue.ts": script.String()})
	file := project.File(t, "queue.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	for index, statement := range file.Statements.Nodes {
		test := cases[index]
		count := 0
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == drainRuleID {
				count++
			}
		}
		tsx.ForEachDescendant(statement, func(node *ast.Node) {
			if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "shift" {
				CheckArrayDrain(context, node)
			}
		})
		if count != test.want {
			t.Errorf("%s: got %d reports, want %d", test.body, count, test.want)
		}
	}
}
