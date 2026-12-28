package queryloopsrequest

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-rel-query-loops-request"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "query-loops/dependent-writes#checkDependentWrites", Unit: unitID,
		Rules: []string{"prisma-dependent-writes"},
		Node:  func(context *rule.Context, call *ast.Node) { CheckDependentWrites(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "request/http-timeouts#check", Unit: unitID,
		Rules: []string{httpTimeoutsRule},
		Node:  func(context *rule.Context, call *ast.Node) { HttpTimeoutsCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "request/http-client-timeouts#check", Unit: unitID,
		Rules: []string{httpTimeoutsRule},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	}, rule.Entry{
		Hook: perf.HookNew, Name: "request/http-timeouts#checkAwsClient", Unit: unitID,
		Rules: []string{httpTimeoutsRule},
		Node:  func(context *rule.Context, node *ast.Node) { CheckAwsClient(node, context) },
	})
	for _, hook := range []rule.Hook{perf.HookCall, perf.HookTaggedTemplate} {
		rule.Register(rule.Entry{
			Hook: hook, Name: "query-loops/library-transaction-escape#checkLibraryTransactionEscape", Unit: unitID,
			Rules: []string{"orm-transaction-client-escape"},
			Node:  func(context *rule.Context, node *ast.Node) { CheckLibraryTransactionEscape(node, context) },
		})
	}
}
