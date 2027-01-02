package corejsonworking

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A synchronous helper's throw rejects the ignored executor promise. Require
// the only way to settle the outer promise to be the final resolve call.
func writesBeforeResolve(executor *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsArrowFunction(executor) || !ast.IsBlock(executor.Body()) || len(tsx.Parameters(executor)) != 1 {
		return false
	}
	resolve := executorParameter(executor, 0, typeChecker)
	statements := tsx.Statements(executor.Body())
	if resolve == nil || len(statements) < 2 {
		return false
	}
	last := statements[len(statements)-1]
	if !ast.IsExpressionStatement(last) || !isCallTo(last.Expression(), resolve, typeChecker) {
		return false
	}
	previous := statements[len(statements)-2]
	if ast.IsIfStatement(previous) {
		if !possibleWriterBranch(previous.Expression(), typeChecker) {
			return false
		}
		previous = previous.AsIfStatement().ThenStatement
		if ast.IsBlock(previous) {
			branch := tsx.Statements(previous)
			if len(branch) == 0 {
				return false
			}
			previous = branch[len(branch)-1]
		}
	}
	return callsFileWriter(previous, typeChecker) && len(usesOf(tsx.Parameters(executor)[0].Name(), typeChecker)) == 1
}

// Accept a simple runtime flag, not a folded comparison or a value narrowed
// to a single boolean literal.
func possibleWriterBranch(condition *ast.Node, typeChecker *checker.Checker) bool {
	flag := unwrapped(condition)
	if flag.Kind == ast.KindTrueKeyword {
		return true
	}
	if !ast.IsIdentifier(flag) && !ast.IsPropertyAccessExpression(flag) {
		return false
	}
	flags := typeChecker.GetTypeAtLocation(flag).Flags()
	return flags&checker.TypeFlagsBooleanLike != 0 && flags&checker.TypeFlagsBooleanLiteral == 0
}

func callsFileWriter(statement *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
		return false
	}
	call := statement.Expression()
	callee := call.Expression()
	if ast.IsOptionalChain(call) || !ast.IsPropertyAccessExpression(callee) || callee.Expression().Kind != ast.KindThisKeyword {
		return false
	}
	owner, _ := thisReceiverIdentity(callee.Expression())
	method := astkit.ValueDeclaration(callee.Name(), typeChecker)
	if method == nil || !ast.IsMethodDeclaration(method) || !ast.IsIdentifier(method.Name()) || method.Body() == nil ||
		method.Parent != owner || !ast.IsClassDeclaration(owner) ||
		ast.HasSyntacticModifier(method, ast.ModifierFlagsAsync) || method.AsMethodDeclaration().AsteriskToken != nil {
		return false
	}
	for _, step := range tsx.Statements(method.Body()) {
		if ast.IsVariableStatement(step) {
			continue
		}
		if !ast.IsExpressionStatement(step) {
			return false
		}
		write := step.Expression()
		writes := fsCall(write, "writeFileSync", typeChecker) != nil || fsCall(write, "appendFileSync", typeChecker) != nil
		return writes && !writerReplaced(method, typeChecker)
	}
	return false
}

// Look up the original property on the receiver, including bracket writes
// and writes through typed aliases. An unrelated class can use the same name.
func writerReplaced(method *ast.Node, typeChecker *checker.Checker) bool {
	name := method.Name().Text()
	for _, node := range tsx.Preorder(ast.GetSourceFileOfNode(method)) {
		if !(ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) || !ast.IsAssignmentTarget(node) {
			continue
		}
		if member, known := coresyntaxast.StaticMemberName(node); known && member != name {
			continue
		}
		property := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(node.Expression()), name)
		if property != nil && property.ValueDeclaration == method {
			return true
		}
	}
	return false
}
