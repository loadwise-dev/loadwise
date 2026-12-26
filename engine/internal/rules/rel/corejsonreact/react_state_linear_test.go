package corejsonreact

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// Quadratic symbol lookups or re-classification never finish at this size. A method chain stays below the
// parser's nesting limit, where re-classifying the earlier steps again for each one still never finishes.
const (
	hostileCount = 20_000
	chainSteps   = 1_000
)

func reactView(body string) string {
	return "import { useState } from 'react';\ndeclare function load(id: number): Promise<number>;\n" +
		"export function View() {\n  const [items, setItems] = useState<number[]>([]);\n" + body + "\n  return null;\n}"
}

func numbered(format string, count int) string {
	lines := make([]string, count)
	for index := range lines {
		lines[index] = strings.ReplaceAll(format, "%d", fmt.Sprint(index))
	}
	return strings.Join(lines, "\n")
}

func TestReactStateMutationWorkIsLinear(t *testing.T) {
	helpers := make([]string, hostileCount)
	for index := range helpers {
		helpers[index] = fmt.Sprintf("function step%d() { let alias = items; alias = items; step%d(); }", index, (index+1)%hostileCount)
	}
	// One step per line: a single very long line reads as minified.
	chain := strings.Repeat("\n.then((row) => { items.push(row); return row; })", chainSteps)
	cases := numbered("case %d:\n if (item === %d) items.push(item);\n if (item === %d) break;", hostileCount)

	for _, test := range []struct {
		name, body string
		want       []string
	}{
		{"recursive helpers", strings.Join(helpers, "\n"), nil},
		{"promise chain", "  async function update() { await load(0)" + chain + "; setItems(items); }",
			[]string{"react-state-mutated-in-place"}},
		{"large switch", "  function update(item: number) { switch (item) { " + cases + " default: setItems(items); } }",
			nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := reactView(test.body)
			context := reactTestContext(t, "/component.tsx", source)
			var got []string
			jsretest.FinishesSoon(t, func() {
				for _, finding := range checkReactBugs(context, "component.tsx", "") {
					got = append(got, finding.RuleID())
				}
			})
			if !slices.Equal(got, test.want) {
				t.Errorf("got %v, want %v", got, test.want)
			}
		})
	}
}
