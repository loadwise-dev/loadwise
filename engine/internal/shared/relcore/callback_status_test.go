package relcore_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// test/reliability/callback-status.test.ts.
func TestOptionalChainingDoesNotGuardANullableFieldOfAUnionMember(t *testing.T) {
	for field, want := range map[string]bool{"{ value: string } | undefined": false, "{ value: string }": true} {
		project := testprogram.New(t, map[string]string{"main.ts": "type State = { detail: { value: number } } | { detail: " + field + " };\n" +
			"function status(state?: State) { return { value: state?.detail.value }; }"})
		owner := testprogram.Find(project.File(t, "main.ts"), ast.IsFunctionDeclaration)
		if got := relcore.ReturnsStatus(owner.Body(), project.Checker); got != want {
			t.Errorf("%s: %v", field, got)
		}
	}
}
