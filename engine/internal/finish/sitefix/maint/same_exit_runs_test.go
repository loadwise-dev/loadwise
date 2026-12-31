package maint

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestALongRunOfEqualExitsMergesThreeAtATimeWithoutStalling(t *testing.T) {
	const branches = 1500
	var code strings.Builder
	code.WriteString("function pick(value, result) {\n")
	for index := range branches {
		fmt.Fprintf(&code, "  if (value === %d) return result;\n", index)
	}
	code.WriteString("}\n")
	file := helperFile("long.ts", code.String())
	var block *ast.Node
	for _, node := range descendants(file.Source)[1:] {
		if node.Kind == ast.KindBlock {
			block = node
			break
		}
	}
	started := time.Now()
	edits := sameExitRuns(block)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("merging took %s", elapsed)
	}
	if len(edits) != branches/maxConditionClauses {
		t.Errorf("%d edits, want %d", len(edits), branches/maxConditionClauses)
	}
	if want := "if (value === 0 || value === 1 || value === 2) return result;"; len(edits) > 0 && edits[0].NewText != want {
		t.Errorf("first edit is %q, want %q", edits[0].NewText, want)
	}
}
