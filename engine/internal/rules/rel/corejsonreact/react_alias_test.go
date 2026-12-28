package corejsonreact

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestStateMutatedThroughConstAlias(t *testing.T) {
	const filename = "/component.ts"
	const source = `import { useState } from "react";
function Component() {
  const [item, setItem] = useState({ count: 0 });
  const [rows, setRows] = useState([{ count: 0 }]);
  function alias() { const next = item; next.count = 1; setItem(next); }
  function copy() { const next = { ...item }; next.count = 1; setItem(next); }
  function replaced() { let next = item; next = { ...item }; next.count = 1; setItem(next); }
  function element() { const row = rows[0]; row.count = 1; setRows(row); }
}`
	context := reactTestContext(t, filename, source)
	var findings []*rule.Finding
	checkStateMutations(context, "component.ts", &findings)
	var lines []int
	for _, finding := range findings {
		lines = append(lines, finding.Line())
	}
	if !slices.Equal(lines, []int{5}) {
		t.Errorf("mutated state handed back on lines %v, want [5]", lines)
	}
}
