//go:build lwonly && lwonly_R_rel_query_loops_request

package queryloopsrequest

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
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
