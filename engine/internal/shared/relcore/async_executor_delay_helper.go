// Port of lib/reliability/async-executor-delay-helper.ts.
package relcore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The TS type DelayCandidate is a function declaration, function expression or arrow function node.

func helperDeclaration(callee *ast.Node, checkerInstance *checker.Checker) *ast.Node {
	symbol := checkerInstance.GetSymbolAtLocation(sharedmisc.UnwrapExpression(callee))
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = checkerInstance.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil {
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) {
		return declaration
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	var initializer *ast.Node
	if declaration.Initializer() != nil {
		initializer = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
		return initializer
	}
	return nil
}

// asteriskToken is `'asteriskToken' in helper && helper.asteriskToken`: an arrow function has none.
func asteriskToken(function *ast.Node) *ast.Node {
	data := function.BodyData()
	if data == nil {
		return nil
	}
	return data.AsteriskToken
}

// The single expression a function returns, ignoring empty statements.
func returnedExpression(helper *ast.Node) *ast.Node {
	body := helper.Body()
	if body == nil || asteriskToken(helper) != nil {
		return nil
	}
	if !ast.IsBlock(body) {
		if ast.IsExpression(body) {
			return sharedmisc.UnwrapExpression(body)
		}
		return nil
	}
	statements := []*ast.Node{}
	for _, statement := range tsx.Statements(body) {
		if !ast.IsEmptyStatement(statement) {
			statements = append(statements, statement)
		}
	}
	if len(statements) == 1 && ast.IsReturnStatement(statements[0]) && statements[0].Expression() != nil {
		return sharedmisc.UnwrapExpression(statements[0].Expression())
	}
	return nil
}

func singleStatementExpression(body *ast.Node) *ast.Node {
	if !ast.IsBlock(body) {
		if ast.IsExpression(body) {
			return sharedmisc.UnwrapExpression(body)
		}
		return nil
	}
	statements := tsx.Statements(body)
	if len(statements) == 1 && ast.IsExpressionStatement(statements[0]) {
		return sharedmisc.UnwrapExpression(statements[0].Expression())
	}
	return nil
}

// `resolve`, or a parameterless callback that only calls `resolve()`.
func callsResolve(callback *ast.Node, resolveName string) bool {
	value := sharedmisc.UnwrapExpression(callback)
	if ast.IsIdentifier(value) {
		return value.Text() == resolveName
	}
	if !(ast.IsArrowFunction(value) || ast.IsFunctionExpression(value)) || len(tsx.Parameters(value)) > 0 || asteriskToken(value) != nil {
		return false
	}
	call := singleStatementExpression(value.Body())
	if call == nil || !ast.IsCallExpression(call) || len(call.Arguments()) > 0 {
		return false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	return ast.IsIdentifier(callee) && callee.Text() == resolveName
}

func isHelperParameter(delay *ast.Node, helper *ast.Node) bool {
	if !ast.IsIdentifier(delay) {
		return false
	}
	for _, parameter := range tsx.Parameters(helper) {
		if ast.IsIdentifier(parameter.Name()) && parameter.AsParameterDeclaration().DotDotDotToken == nil && parameter.Name().Text() == delay.Text() {
			return true
		}
	}
	return false
}

// A default value or a destructuring pattern runs code at the call, which can throw before the helper starts.
func hasPlainParameters(helper *ast.Node) bool {
	for _, parameter := range tsx.Parameters(helper) {
		if !ast.IsIdentifier(parameter.Name()) || parameter.Initializer() != nil {
			return false
		}
	}
	return true
}

// Whether the helper only waits: `new Promise(resolve => setTimeout(resolve, ms))`, with no other way to settle.
func isPlainDelayHelper(helper *ast.Node, checkerInstance *checker.Checker) bool {
	if !hasPlainParameters(helper) {
		return false
	}
	created := returnedExpression(helper)
	if created == nil ||
		!ast.IsNewExpression(created) ||
		!coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(created.Expression()), "Promise", checkerInstance) {
		return false
	}
	var executor *ast.Node
	if arguments := created.Arguments(); len(arguments) == 1 {
		executor = sharedmisc.UnwrapExpression(arguments[0])
	}
	if executor == nil ||
		!(ast.IsArrowFunction(executor) || ast.IsFunctionExpression(executor)) ||
		asteriskToken(executor) != nil {
		return false
	}
	if modifiers := executor.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindAsyncKeyword {
				return false
			}
		}
	}
	executorParameters := tsx.Parameters(executor)
	promiseCallbackCount := 2
	if len(executorParameters) == 0 || !ast.IsIdentifier(executorParameters[0].Name()) || len(executorParameters) > promiseCallbackCount {
		return false
	}
	resolveParameter := executorParameters[0]
	for _, parameter := range executorParameters {
		if !ast.IsIdentifier(parameter.Name()) || parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return false
		}
	}
	timer := singleStatementExpression(executor.Body())
	if timer == nil || !ast.IsCallExpression(timer) {
		return false
	}
	timerArguments := timer.Arguments()
	if len(timerArguments) == 0 ||
		len(timerArguments) > 2 ||
		!coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(timer.Expression()), "setTimeout", checkerInstance) ||
		!callsResolve(timerArguments[0], resolveParameter.Name().Text()) {
		return false
	}
	var delay *ast.Node
	if len(timerArguments) > 1 {
		delay = sharedmisc.UnwrapExpression(timerArguments[1])
	}
	return delay == nil || ast.IsNumericLiteral(delay) || isHelperParameter(delay, helper)
}

// awaitsProjectDelayHelper: an awaited project helper that only sleeps cannot reject when its delay argument is a plain number.
func awaitsProjectDelayHelper(call *ast.Node, checkerInstance *checker.Checker, isSafeDelay func(expression *ast.Node) bool) bool {
	arguments := call.Arguments()
	for _, argument := range arguments {
		if ast.IsSpreadElement(argument) {
			return false
		}
	}
	helper := helperDeclaration(call.Expression(), checkerInstance)
	if helper == nil || !isPlainDelayHelper(helper, checkerInstance) {
		return false
	}
	for _, argument := range arguments {
		if !isSafeDelay(argument) {
			return false
		}
	}
	return true
}
