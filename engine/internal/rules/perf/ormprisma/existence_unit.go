package ormprisma

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// checkCollectionCall (case "filter") and checkRowReads (its first statement) belong to other units; the order table
// lists these two parts under their own names.
func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "collections/collections#checkCollectionCall:filter", Unit: unitID,
		Rules: []string{"filter-for-existence"},
		Node: func(context *rule.Context, call *ast.Node) {
			if !coresyntaxast.IsMemberCall(call) || ast.IsOptionalChain(call) || tsx.Unreparse(call.Expression()).Name().Text() != "filter" {
				return
			}
			var predicate *ast.Node
			if arguments := tsx.Arguments(call); len(arguments) > 0 {
				predicate = collections.SyncCallback(tsx.Unreparse(arguments[0]))
			}
			CheckFilterExistence(call, context, predicate)
		},
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/row-materialization#checkRowReads:count-for-existence", Unit: unitID,
		Rules: []string{"orm-count-for-existence"},
		Node:  func(context *rule.Context, call *ast.Node) { CheckCountForExistence(call, context) },
	})
}
