//go:build lwonly && lwonly_R_rel_query_loops_request && !lwonly_R_perf_request_node_2

package queryloopsrequest

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// In the full engine backend-mastery calls both checks after its test-source guard.
func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "request/backend-mastery#check", Unit: unitID,
		Rules: []string{"payment-missing-idempotency-key"},
		Node: func(context *rule.Context, call *ast.Node) {
			if sharedmisc.TestPathKindInProjectOf(context, context.FileName(), nil) != sharedmisc.TestPathNone {
				return
			}
			CheckPaymentIdempotency(call, context)
			CheckRawHttpPaymentIdempotency(call, context)
		},
	})
}
