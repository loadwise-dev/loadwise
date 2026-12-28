package shapes

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestAwaitHoistingRespectsShortCircuitAssignmentsAndEarlierBindings(t *testing.T) {
	for _, statement := range []string{
		"value &&= await load()",
		"value ||= await load()",
		"value ??= await load()",
		"const id=1, result=await load(id)",
	} {
		source := sitefix.Parse("/app.ts", statement, core.ScriptKindTS)
		var awaited *ast.Node
		tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
			if awaited == nil && ast.IsAwaitExpression(node) {
				awaited = node
			}
		})
		if anchor := hoistAnchor(awaited, func(*ast.Node) bool { return true }); anchor != nil {
			t.Errorf("%s was hoisted", statement)
		}
	}
}
