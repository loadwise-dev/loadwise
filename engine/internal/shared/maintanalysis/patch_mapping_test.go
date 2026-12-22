package maintanalysis

import (
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of test/maintainability/patch-context.test.ts.

func patchContext(t *testing.T, lines []string, score int) bool {
	t.Helper()
	project := testprogram.New(t, map[string]string{"example.ts": "function patch(entity,input) {" + strings.Join(lines, "\n") + "}"})
	declaration := testprogram.Find(project.File(t, "example.ts"), ast.IsFunctionDeclaration)
	_, explained := PatchMappingContext(declaration.Body(), score, 15)
	return explained
}

func fieldCopies() []string {
	copies := []string{}
	for index := range 14 {
		field := "field" + strconv.Itoa(index)
		copies = append(copies, "if (input."+field+" !== undefined) entity."+field+" = input."+field+";")
	}
	return copies
}

func TestFlatPresenceCheckedCopiesExplainABranchScore(t *testing.T) {
	if !patchContext(t, fieldCopies(), 16) || !patchContext(t, append(fieldCopies(),
		"if (input.email !== undefined) entity.email = input.email?.trim() ?? null;",
		"if (input.x !== undefined && input.y !== undefined) { entity.x = input.x; entity.y = input.y; entity.at = input.x !== null ? new Date() : null; }",
	), 16) {
		t.Error("independent copies are not explained")
	}
}

func TestOtherBranchesAndThinEvidenceStayVisible(t *testing.T) {
	for _, special := range []string{
		"if (input.name !== undefined) entity.name = notify(input.name);",
		"if (input.name !== undefined) persist(entity);",
		"if (input.x !== undefined) entity.x = input.x; else entity.x = fallback;",
		"if (input.x !== undefined) { if (!input.x) throw Error(); entity.x = input.x; }",
		"if (input.x !== undefined) entity.field0 = input.x;",
		"if (input.x !== undefined) other.x = input.x;",
		"if (other.x !== undefined) entity.x = other.x;",
		"if (input.x) entity.x = input.x;",
	} {
		if patchContext(t, append(fieldCopies(), special), 16) {
			t.Errorf("explained: %s", special)
		}
	}
	if patchContext(t, fieldCopies()[1:], 16) || patchContext(t, fieldCopies(), 30) {
		t.Error("thin evidence is explained")
	}
}
