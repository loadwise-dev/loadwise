package secmisc

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestAllOtherTargets(t *testing.T) {
	cases := map[string]bool{
		"['a', `b`]":     true,
		"[]":             true,
		"['a', 'owner']": false,
		"['a', other]":   false,
	}
	for targets, expected := range cases {
		project := testprogram.New(t, map[string]string{"a.ts": "declare const other: string;\nconst targets = " + targets + ";\n"})
		list := testprogram.Find(project.File(t, "a.ts"), ast.IsArrayLiteralExpression)

		if actual := allOtherTargets(list.Elements(), "owner"); actual != expected {
			t.Errorf("%s: %v, want %v", targets, actual, expected)
		}
	}
}
