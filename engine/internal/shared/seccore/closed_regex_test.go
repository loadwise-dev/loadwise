package seccore_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A case of the TypeScript lexical and guard pattern tests.
func TestRangeSpanningAQuoteOrSemicolonIsNotAClosedAlphabet(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.ts": `export const pattern0 = /^[!-~]+$/;
export const pattern1 = /^[#-z]+$/;
export const pattern2 = /^[_-z]+$/;
export const pattern3 = /^[a-z_][a-z0-9_]*$/;
export const pattern4 = /^[A-Za-z0-9_-]+$/;
export const pattern5 = /^[[!-~]&&[A-Z]]+$/v;
export const pattern6 = /^[[!-~]&&[#-z]]+$/v;`})
	closed := []bool{}
	for _, statement := range project.File(t, "main.ts").Statements.Nodes {
		initializer := testprogram.Find(project.File(t, "main.ts"), func(node *ast.Node) bool {
			return ast.IsRegularExpressionLiteral(node) && node.Pos() >= statement.Pos() && node.End() <= statement.End()
		})
		closed = append(closed, seccore.IsClosedAnchoredRegex(initializer, project.Checker, nil))
	}
	if !slices.Equal(closed, []bool{false, false, false, true, true, true, false}) {
		t.Errorf("closed %v", closed)
	}
}
