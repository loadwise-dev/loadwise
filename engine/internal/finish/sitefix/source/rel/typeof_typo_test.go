package rel

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestClosestTypeofNameCountsUTF16Units(t *testing.T) {
	// Two accented letters are two edits, though each takes two bytes.
	if got := closestTypeofName("str\u00ed\u00f1g"); got != "string" {
		t.Fatalf("got %q, want string", got)
	}
}

func TestSameReceiverReadsMeasuresScopeInUTF16Units(t *testing.T) {
	text := "function f(a) { /* " + strings.Repeat("\u00e9", 5000) + " */ return a.b.c + a.b.d; }"
	file := parseTestFile(t, "test.ts", text)
	var access *ast.Node
	tsx.ForEachDescendant(file.Source.AsNode(), func(node *ast.Node) {
		if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "c" {
			access = node
		}
	})
	if reads := sameReceiverReads(file.Source, access); len(reads) != 2 {
		t.Fatalf("got %d reads, want 2", len(reads))
	}
}
