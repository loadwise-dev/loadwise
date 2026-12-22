package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-rel-async-async"

// packageTypeChecks holds the per-file isPackageType of the performance context (createPackageTypeChecker).
var packageTypeChecks = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool](
	"asyncasync.isPackageType")

// fireAndForgetNameSets holds `new Set(policy?.fireAndForget)`, a pure function of the scan's policy.
var fireAndForgetNameSets = rule.NewKey[map[string]bool]("asyncasync.fireAndForgetNames")

// isPackageType is context.isPackageType of the performance rule context.
// TODO(H-model): PerformanceRuleContext has no IsPackageType member and the rules take *rule.Context, so the checker
// is created here, once per file.
func isPackageType(context *rule.Context, node *ast.Node, packages []string, typeNames []string) bool {
	check := packageTypeChecks.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(node, packages, typeNames)
}

// fireAndForgetNames is context.fireAndForgetNames of the performance rule context.
func fireAndForgetNames(context *rule.Context) map[string]bool {
	return fireAndForgetNameSets.InScan(context.Scan, func() map[string]bool {
		return jskit.SetOf(context.Scan.Policy.Strings("fireAndForget")...)
	})
}

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "async/retry-backoff#check", Unit: unitID,
		Rules: []string{"retry-without-backoff"},
		Node:  func(context *rule.Context, node *ast.Node) { RetryBackoffCheck(node, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "async/async-errors#check", Unit: unitID,
		Rules: []string{"async-route-unhandled-rejection", "async-callback-unhandled-rejection"},
		Node:  func(context *rule.Context, node *ast.Node) { Check(node, context) },
	}, rule.Entry{
		// checkUnhandledResult of analyze.ts: discarded-error-result first, floating-promises only when it reported
		// nothing.
		Hook: perf.HookCall, Name: "analyze#checkUnhandledResult", Unit: unitID,
		Rules: []string{"discarded-error-result", "floating-promise"},
		Node: func(context *rule.Context, node *ast.Node) {
			if !CheckDiscardedErrorResult(node, context) {
				FloatingPromisesCheck(node, context)
			}
		},
	}, rule.Entry{
		Hook: perf.HookReturn, Name: "async/promise-return-escapes-catch#checkPromiseReturnEscapesCatch", Unit: unitID,
		Rules: []string{"promise-return-escapes-catch"},
		Node:  func(context *rule.Context, node *ast.Node) { CheckPromiseReturnEscapesCatch(node, context) },
	}, rule.Entry{
		Hook: perf.HookReturn, Name: "async/return-in-finally#checkReturnInFinally", Unit: unitID,
		Rules: []string{"return-in-finally"},
		Node:  func(context *rule.Context, node *ast.Node) { CheckReturnInFinally(node, context) },
	}, rule.Entry{
		Hook: perf.HookReturn, Name: "async/return-newline#checkReturnNewline", Unit: unitID,
		Rules: []string{"return-newline"},
		Node:  func(context *rule.Context, node *ast.Node) { CheckReturnNewline(node, context) },
	})
}
