// Port of lib/security/scope/mongoose-aggregation-scope.ts.
package scopemongoose

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var primitivePipelineReaders = jskit.SetOf("includes", "indexOf", "lastIndexOf")
var referencePipelineReaders = jskit.SetOf("at", "slice")

// isComparisonOperator is `comparisonOperators.has(kind)`.
func isComparisonOperator(kind ast.Kind) bool {
	switch kind {
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
		return true
	}
	return false
}

func overwritesLength(value *ast.Node) bool {
	use := tsx.Parent(value)
	if ast.IsDeleteExpression(use) || ast.IsPostfixUnaryExpression(use) {
		return true
	}
	if ast.IsPrefixUnaryExpression(use) {
		operator := use.AsPrefixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	return ast.IsBinaryExpression(use) &&
		tsx.Unreparse(use.AsBinaryExpression().Left) == value &&
		ast.IsAssignmentOperator(use.AsBinaryExpression().OperatorToken.Kind)
}

func pipelineMemberExposure(access *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access) {
		return false
	}
	value := sharedmisc.OutermostExpression(access)
	use := tsx.Parent(value)
	if name, found := coresyntaxast.StaticMemberName(access); found && name == "length" {
		return overwritesLength(value)
	}
	if ast.IsCallExpression(use) && expressionOf(use) == value {
		name := methodName(use)
		if name == "" {
			return true
		}
		if primitivePipelineReaders[name] {
			return false
		}
		if !referencePipelineReaders[name] {
			return true
		}
		// The returned stage or shallow copy can still expose the stage objects.
		return arrayResultExposed(sharedmisc.OutermostExpression(use))
	}
	return arrayResultExposed(value)
}

func arrayResultExposed(value *ast.Node) bool {
	use := tsx.Parent(value)
	if ast.IsPropertyAccessExpression(use) || ast.IsElementAccessExpression(use) {
		return expressionOf(use) != value || pipelineMemberExposure(use)
	}
	if ast.IsBinaryExpression(use) && isComparisonOperator(use.AsBinaryExpression().OperatorToken.Kind) {
		return false
	}
	return !ast.IsExpressionStatement(use)
}

func localPipelineExposed(declaration *ast.Node, typeChecker *checker.Checker) bool {
	declarationList := tsx.Parent(declaration)
	if !ast.IsIdentifier(declaration.Name()) || !ast.IsVariableDeclarationList(declarationList) {
		return true
	}
	statement := tsx.Parent(declarationList)
	if !coresyntaxast.HasBitFlag(declarationList.Flags, ast.NodeFlagsConst) || !ast.IsVariableStatement(statement) {
		return true
	}
	block := tsx.Parent(statement)
	if !ast.IsBlock(block) && !ast.IsSourceFile(block) {
		return true
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && secmisc.ResolvedDeclaration(node, typeChecker) == declaration {
			return arrayResultExposed(sharedmisc.OutermostExpression(node))
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	siblings := declarationList.AsVariableDeclarationList().Declarations.Nodes
	if someOf(sliceFrom(siblings, indexOfNode(siblings, declaration)+1), visit) {
		return true
	}
	statements := tsx.Statements(block)
	return someOf(sliceFrom(statements, indexOfNode(statements, statement)+1), visit)
}

func pipelineExposed(call *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.OutermostExpression(call)
	parent := tsx.Parent(value)
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == value {
		return localPipelineExposed(parent, typeChecker)
	}
	return arrayResultExposed(value)
}

func pipelineOn(reference *ast.Node) *ast.Node {
	receiver := sharedmisc.OutermostExpression(reference)
	access := tsx.Parent(receiver)
	if (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) || expressionOf(access) != receiver {
		return nil
	}
	call := tsx.Parent(access)
	if ast.IsCallExpression(call) && expressionOf(call) == access && methodName(call) == "pipeline" {
		return call
	}
	return nil
}

func storedPipelineUse(statement *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var call *ast.Node
	references := 0
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && secmisc.ResolvedDeclaration(node, typeChecker) == declaration {
			references++
			call = pipelineOn(node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(statement)
	if references == 1 {
		return call
	}
	return nil
}
