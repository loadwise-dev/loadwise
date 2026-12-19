package ormormloop

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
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
