package ormormloop

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const unitID = "R-perf-orm-orm-loop"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/orm-queries#checkOrmQuery", Unit: unitID,
		Rules: []string{"orm-query-in-loop", "orm-count-materialization", "typeorm-existence-materialization", "typeorm-wide-projection"},
		Node:  func(context *rule.Context, call *ast.Node) { CheckOrmQuery(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/page-counts#check", Unit: unitID,
		Rules: []string{"count-then-page-serial"},
		Node:  func(context *rule.Context, call *ast.Node) { PageCountsCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/orm-unused-count#check", Unit: unitID,
		Rules: []string{"orm-unused-count"},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	}, rule.Entry{
		Hook: perf.HookTaggedTemplate, Name: "orm/orm-queries#checkOrmTaggedQuery", Unit: unitID,
		Rules: []string{"orm-query-in-loop"},
		Node:  func(context *rule.Context, node *ast.Node) { CheckOrmTaggedQuery(node, context) },
	})
}

type packageTypeCheck = func(*ast.Node, []string, []string) bool

var packageTypeChecks = rule.NewKey[packageTypeCheck](unitID + ".isPackageType")

// isPackageType is `context.isPackageType` of the performance analyzer: createPackageTypeChecker(checker).
func isPackageType(context *rule.Context, node *ast.Node, packages, typeNames []string) bool {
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
