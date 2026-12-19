package collectionsdatastores

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const unitID = "R-perf-collections-datastores"

func init() {
	rule.Register(
		rule.Entry{
			Hook: perf.HookCall, Name: "collections/sort-extreme#checkSortExtreme", Unit: unitID,
			Rules: []string{"numeric-sort-for-extreme"},
			Node:  func(context *rule.Context, call *ast.Node) { CheckSortExtreme(call, context) },
		},
		rule.Entry{
			Hook: perf.HookCall, Name: "datastores/postgres#checkPostgresCall", Unit: unitID,
			Rules: []string{"pg-query-in-loop", "pg-count-materialization", "pg-first-materialization", "pg-filter-materialization", "pg-top-k-materialization"},
			Node:  func(context *rule.Context, call *ast.Node) { CheckPostgresCall(call, context) },
		},
		rule.Entry{
			Hook: perf.HookCall, Name: "datastores/pooling#checkPoolCreation", Unit: unitID,
			Rules: []string{"pool-created-per-request-or-item", "pg-unreleased-checkout"},
			Node:  func(context *rule.Context, call *ast.Node) { CheckPoolCreation(call, context) },
		},
		rule.Entry{
			Hook: perf.HookNew, Name: "datastores/pooling#checkPoolCreation", Unit: unitID,
			Rules: []string{"pool-created-per-request-or-item", "pg-unreleased-checkout"},
			Node:  func(context *rule.Context, construction *ast.Node) { CheckPoolCreation(construction, context) },
		},
		rule.Entry{
			Hook: perf.HookNew, Name: "collections/regex-allocation#checkRebuiltRegExp", Unit: unitID,
			Rules: []string{FixedRegExpRuleId},
			// checkRegExp of scanFile.
			Guard: func(context *rule.Context) bool {
				return context.Scan.Policy.PerformanceRuleEnabled(FixedRegExpRuleId, context.FileName())
			},
			Node: func(context *rule.Context, construction *ast.Node) { CheckRebuiltRegExp(construction, context) },
		},
		rule.Entry{
			Hook: perf.HookFileEnd, Name: "collections/workbook-decodes#checkWorkbookDecodes", Unit: unitID,
			Rules: []string{"repeated-workbook-decode"},
			File:  func(context *rule.Context) { CheckWorkbookDecodes(context.File, context) },
		},
	)
}

type packageTypeCheck = func(node *ast.Node, packages []string, typeNames []string) bool

var packageTypeChecks = rule.NewKey[packageTypeCheck](unitID + ".isPackageType")

// isPackageType is `context.isPackageType` of the performance analyzer: createPackageTypeChecker(checker).
func isPackageType(context *rule.Context, node *ast.Node, packages []string, typeNames []string) bool {
	check := packageTypeChecks.InFile(context, func() packageTypeCheck {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(tsx.Unreparse(node), packages, typeNames)
}

// skipOuterExpressions is ts.skipOuterExpressions; nil stays nil.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(tsx.Unreparse(node), ast.OEKAll)
}

// arguments is call.arguments with the casts typescript-go synthesizes from JSDoc looked through.
func arguments(call *ast.Node) []*ast.Node {
	raw := tsx.Arguments(call)
	unwrapped := make([]*ast.Node, len(raw))
	for index, argument := range raw {
		unwrapped[index] = tsx.Unreparse(argument)
	}
	return unwrapped
}

// argumentAt is call.arguments[index]; nil where the TS reads undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	list := tsx.Arguments(call)
	if index < 0 || index >= len(list) {
		return nil
	}
	return tsx.Unreparse(list[index])
}

// nodeText is node.getText() without a source file argument: the node's own file.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// expressionOf is node.expression with the synthesized casts looked through.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}
