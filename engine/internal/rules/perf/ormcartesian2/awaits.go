// Port of lib/performance/async/awaits.ts.
package ormcartesian2

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontextunit"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const promiseAwaitRuleID = "promise-combinator-serial-await"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "async/awaits#checkPromiseAwait", Unit: "R-perf-orm-cartesian-2",
		Rules: []string{promiseAwaitRuleID}, Node: CheckPromiseAwait,
	})
}

func simpleArgument(node *ast.Node) bool {
	return ast.IsIdentifier(node) || ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node) ||
		node.Kind == ast.KindTrueKeyword || node.Kind == ast.KindFalseKeyword || node.Kind == ast.KindNullKeyword
}

func HasPromiseType(typ *checker.Type, typeChecker *checker.Checker) bool {
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if !HasPromiseType(member, typeChecker) {
				return false
			}
		}
		return true
	}
	symbol := typ.Symbol()
	// This checker method tests whether any declaration belongs to the program's default library.
	return symbol != nil && (symbol.Name == "Promise" || symbol.Name == "PromiseLike") &&
		typeChecker.IsLibSymbolForHoverVerbosity(symbol)
}

func isAwaitedOperation(element *ast.Node, typeChecker *checker.Checker) bool {
	// Ignore assertion wrappers that could give a synchronous call an apparent Promise type.
	element = coresyntaxast.SkipParentheses(tsx.Unreparse(element))
	if !ast.IsAwaitExpression(element) {
		return false
	}
	call := coresyntaxast.SkipParentheses(tsx.Unreparse(element.Expression()))
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if !simpleArgument(tsx.Unreparse(argument)) {
			return false
		}
	}
	target := tsx.Unreparse(call.Expression())
	if !ast.IsIdentifier(target) {
		if !ast.IsPropertyAccessExpression(target) {
			return false
		}
		receiver := tsx.Unreparse(target.Expression())
		if !ast.IsIdentifier(receiver) || receiver.Text() == "Promise" || ast.IsOptionalChain(target) {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(target.Name())
		// A method signature excludes getters that produce functions and dynamic callable properties.
		if symbol == nil || len(symbol.Declarations) == 0 {
			return false
		}
		for _, declaration := range symbol.Declarations {
			if !ast.IsMethodSignatureDeclaration(declaration) && !ast.IsMethodDeclaration(declaration) {
				return false
			}
		}
	}
	return HasPromiseType(typeChecker.GetTypeAtLocation(call), typeChecker)
}

func CheckPromiseAwait(context *rule.Context, call *ast.Node) {
	target := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(target) {
		return
	}
	receiver := tsx.Unreparse(target.Expression())
	method := target.Name().Text()
	arguments := tsx.Arguments(call)
	if !ast.IsIdentifier(receiver) || receiver.Text() != "Promise" || (method != "all" && method != "allSettled") ||
		ast.IsOptionalChain(call) || ast.IsOptionalChain(target) || len(arguments) != 1 {
		return
	}
	array := tsx.Unreparse(arguments[0])
	if !ast.IsArrayLiteralExpression(array) || len(array.Elements()) < 2 {
		return
	}
	for _, element := range array.Elements() {
		element = tsx.Unreparse(element)
		if !ast.IsAwaitExpression(element) && !ast.IsParenthesizedExpression(element) {
			return
		}
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration == nil ||
		!reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(symbol.ValueDeclaration)) {
		return
	}
	if owner, _ := collections.StandardInterface(call, context.Checker); owner != "PromiseConstructor" {
		return
	}
	for _, element := range array.Elements() {
		if !isAwaitedOperation(element, context.Checker) {
			return
		}
	}

	rejection := "Starting the calls together can run later work even if an earlier call rejects."
	if method == "allSettled" {
		rejection = "A rejection currently skips allSettled. Passing the pending calls would return rejected entries for those failures."
	}
	context.Report(target.Name(), promiseAwaitRuleID,
		"These calls are awaited one at a time before Promise."+method+" receives them, so their latency adds up. Start them together with `Promise."+method+"([first(), second()])` if ordering and side effects allow it. "+rejection,
		"", nil)
}
