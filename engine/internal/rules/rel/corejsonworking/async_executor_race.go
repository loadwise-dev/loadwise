// Port of lib/reliability/async-executor-race.ts.

package corejsonworking

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Only credit a deadline when the race is the sole consumer. A second await on the original
// promise can still hang even if a timeout wins the race.
func racePeer(promise *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declaration := tsx.Parent(promise)
	if !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return nil
	}
	statements := tsx.Statements(tsx.Parent(statement))
	position := indexOfNode(statements, statement) + 1
	if position >= len(statements) {
		return nil
	}
	next := statements[position]
	if !ast.IsReturnStatement(next) || next.Expression() == nil {
		return nil
	}
	returned := unwrapped(tsx.Unreparse(next.Expression()))
	call := returned
	if ast.IsAwaitExpression(returned) {
		call = unwrapped(tsx.Unreparse(returned.Expression()))
	}
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	method := expressionOf(call)
	if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "race" ||
		!coresyntaxast.IsUnshadowedGlobal(expressionOf(method), "Promise", typeChecker) {
		return nil
	}
	resolved := typeChecker.GetResolvedSignature(call)
	if resolved == nil || resolved.Declaration() == nil {
		return nil
	}
	signature := resolved.Declaration()
	if !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(signature)) {
		return nil
	}
	entries := unwrapped(tsx.Unreparse(tsx.Arguments(call)[0]))
	if !ast.IsArrayLiteralExpression(entries) || len(entries.Elements()) != 2 {
		return nil
	}
	first := sharedmisc.SingleUseConstValue(entries.Elements()[0], typeChecker, nil)
	second := sharedmisc.SingleUseConstValue(entries.Elements()[1], typeChecker, nil)
	if first == promise {
		return second
	}
	if second == promise {
		return first
	}
	return nil
}

// raceTimeoutExecutor returns the ArrowFunction or FunctionExpression, or nil where the TS returns undefined.
func raceTimeoutExecutor(promise *ast.Node, typeChecker *checker.Checker) *ast.Node {
	peer := racePeer(promise, typeChecker)
	if peer == nil || !ast.IsNewExpression(peer) || !coresyntaxast.IsUnshadowedGlobal(expressionOf(peer), "Promise", typeChecker) {
		return nil
	}
	executor := unwrapped(tsx.Unreparse(astkit.RawArgument(peer, 0)))
	if executor == nil || !(ast.IsArrowFunction(executor) || ast.IsFunctionExpression(executor)) ||
		hasModifiers(executor) ||
		(ast.IsFunctionExpression(executor) && executor.AsFunctionExpression().AsteriskToken != nil) {
		return nil
	}
	// A single timer registration cannot pass its handle to cancellation or settle another way first.
	if !ast.IsBlock(executor.Body()) {
		return executor
	}
	statements := tsx.Statements(executor.Body())
	if len(statements) == 1 && ast.IsExpressionStatement(statements[0]) {
		return executor
	}
	return nil
}

// A concrete payload narrows the warning, but the runtime object might still carry a hidden then.
func typedRacePayload(value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(value) {
		return false
	}
	valueType := typeChecker.GetTypeAtLocation(value)
	return valueType.Flags()&checker.TypeFlagsObject != 0 &&
		valueType.Symbol() != nil &&
		typeChecker.GetPropertyOfType(valueType, "then") == nil &&
		len(typeChecker.GetIndexInfosOfType(valueType)) == 0
}
