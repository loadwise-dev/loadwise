// Port of lib/performance/async/superagent-retry.ts.
// retry-without-backoff for superagent's own `.retry(count)`, which resends a failed request at once:
// superagent has no retry delay option.
package asyncasync

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/rel/queryloopsrequest"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
)

// `.retry()` and `.retry(true)` retry once; `.retry(0)` and a count the rule cannot read stay quiet.
func retriesAtLeastOnce(call *ast.Node, context *rule.Context) bool {
	first := argumentAt(call, 0)
	if first == nil {
		return true
	}
	count := sharedmisc.UnwrapExpression(first)
	if count.Kind == ast.KindTrueKeyword {
		return true
	}
	literal := requestsql.LiteralCount(count, context.Checker)
	return literal != nil && *literal > 0
}

// Whether the chain under `.retry()` starts at a superagent request such as `superagent.get(url)`,
// made directly or on an agent from `superagent.agent()`.
func startsAtSuperagent(receiver *ast.Node, context *rule.Context) bool {
	current := sharedmisc.UnwrapExpression(receiver)
	for current.Kind == ast.KindCallExpression {
		target := queryloopsrequest.DescribeTimeoutCall(current, func(identifier *ast.Node) *model.ModuleBinding {
			return coresyntaxast.ResolveImportedBinding(identifier, context.Checker, nil)
		})
		if target != nil {
			return target.Library == model.HttpLibrarySuperagent
		}
		if requestsql.SuperagentAgentDefaults(current, context.Checker) != nil {
			return true
		}
		callee := sharedmisc.UnwrapExpression(expressionOf(current))
		if callee.Kind != ast.KindPropertyAccessExpression {
			return false
		}
		current = sharedmisc.UnwrapExpression(expressionOf(callee))
	}
	return false
}

// checkSuperagentRetry is checkSuperagentRetry (exported in TypeScript, imported only by retry-backoff.ts).
func checkSuperagentRetry(node *ast.Node, context *rule.Context) {
	callee := sharedmisc.UnwrapExpression(expressionOf(node))
	if callee.Kind != ast.KindPropertyAccessExpression || callee.Name().Text() != "retry" || !retriesAtLeastOnce(node, context) {
		return
	}
	if !startsAtSuperagent(expressionOf(callee), context) {
		return
	}
	context.Report(
		callee.Name(),
		"retry-without-backoff",
		"superagent's `.retry()` resends a failed request immediately, with no wait between attempts, so a struggling server is hit again at full speed. Drop `.retry()` and retry in a loop that waits with exponential backoff and jitter (for example `delay = base * 2 ** attempt + random jitter`).",
		"",
		nil,
	)
}
