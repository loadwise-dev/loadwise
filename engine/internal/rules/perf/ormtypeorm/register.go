package ormtypeorm

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const unitID = "R-perf-orm-typeorm"

type transactionCheck = func(*ast.Node, *rule.Context)

var transactionChecks = rule.NewKey[transactionCheck](unitID + ".transactionChecks")

func transactionCheckForFile(context *rule.Context) transactionCheck {
	return transactionChecks.InFile(context, func() transactionCheck {
		return CreateTransactionLoopCheck(context.File, context.Checker)
	})
}

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/typeorm-transaction-loops#createTransactionLoopCheck", Unit: unitID,
		Rules: []string{"orm-transaction-in-loop", "typeorm-transaction-in-loop"},
		Guard: func(context *rule.Context) bool { return transactionCheckForFile(context) != nil },
		Node:  func(context *rule.Context, call *ast.Node) { transactionCheckForFile(context)(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/typeorm-updates#check", Unit: unitID,
		Rules: []string{"typeorm-load-then-save"},
		Node:  func(context *rule.Context, call *ast.Node) { TypeormUpdatesCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/typeorm-unused-count#check", Unit: unitID,
		Rules: []string{"typeorm-unused-count"},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	})
}

type packageTypeCheck = func(*ast.Node, []string, []string) bool

var packageTypeChecks = rule.NewKey[packageTypeCheck](unitID + ".isPackageType")

func isPackageType(context *rule.Context, node *ast.Node, packages, typeNames []string) bool {
	check := packageTypeChecks.InFile(context, func() packageTypeCheck {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(tsx.Unreparse(node), packages, typeNames)
}

func skipOuterExpressions(node *ast.Node) *ast.Node {
	return sharedmisc.UnwrapExpression(node)
}

func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}
