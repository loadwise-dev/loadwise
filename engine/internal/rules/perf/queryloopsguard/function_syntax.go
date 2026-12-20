// Port of lib/shared/analysis/function-syntax.ts.
package queryloopsguard

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// IsProjectFunction is isProjectFunction.
func IsProjectFunction(declaration *ast.Node) bool {
	return declaration != nil && ast.IsFunctionLike(declaration) && declaration.Body() != nil &&
		IsProjectSource(ast.GetSourceFileOfNode(declaration))
}

func functionLabel(fn model.FunctionWithBody) string {
	name := ""
	if identifier := fn.Name(); identifier != nil && ast.IsIdentifier(identifier) {
		name = identifier.Text()
	}
	parent := tsx.Parent(fn)
	if name == "" && ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		name = parent.Name().Text()
	}
	if name == "" {
		name = "anonymous"
	}
	if ast.IsClassLike(parent) && parent.Name() != nil {
		return parent.Name().Text() + "." + name
	}
	return name
}

func isConst(declaration *ast.Node) bool {
	return ast.IsVariableDeclaration(declaration) && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 &&
		ast.IsIdentifier(declaration.Name()) && declaration.Initializer() != nil
}

// Visit the function's own body, skipping nested functions.
func forEachOwnNode(fn model.FunctionWithBody, visit func(*ast.Node)) {
	var walk func(*ast.Node)
	walk = func(node *ast.Node) {
		if node != fn && ast.IsFunctionLike(node) {
			return
		}
		visit(node)
		tsx.ForEachChild(node, walk)
	}
	walk(tsx.Unreparse(fn.Body()))
}

// ReturnStatements is returnStatements.
func ReturnStatements(fn model.FunctionWithBody) []*ast.Node {
	returns := []*ast.Node{}
	forEachOwnNode(fn, func(node *ast.Node) {
		if ast.IsReturnStatement(node) {
			returns = append(returns, node)
		}
	})
	return returns
}

func fallsThrough(body *ast.Node) bool {
	statements := tsx.Statements(body)
	if len(statements) == 0 {
		return true
	}
	last := statements[len(statements)-1]
	return !ast.IsReturnStatement(last) && !ast.IsThrowStatement(last)
}

// Both branches of a conditional, without wrappers or await.
func valueLeaves(expression *ast.Node) []*ast.Node {
	value := securitybindings.StripExpression(tsx.Unreparse(expression))
	if value == nil {
		return []*ast.Node{}
	}
	if ast.IsConditionalExpression(value) {
		condition := value.AsConditionalExpression()
		return append(valueLeaves(condition.WhenTrue), valueLeaves(condition.WhenFalse)...)
	}
	return []*ast.Node{value}
}

func isLiteralValue(node *ast.Node) bool {
	return ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node) || node.Kind == ast.KindNullKeyword ||
		(ast.IsIdentifier(node) && node.Text() == "undefined")
}

func isBooleanLiteral(node *ast.Node, value bool) bool {
	if value {
		return node.Kind == ast.KindTrueKeyword
	}
	return node.Kind == ast.KindFalseKeyword
}

// Sink recognisers judge a use by the guards between it and the function start. The end of a body and the true branch of
// a returned condition have no node of their own, so these stand-ins are placed there.
func endOfBodySink(fn model.FunctionWithBody, body *ast.Node) *ast.Node {
	factory := ast.NewNodeFactory(ast.NodeFactoryHooks{})
	sink := factory.NewEmptyStatement()
	block := factory.NewBlock(factory.NewNodeList(append(slices.Clone(tsx.Statements(body)), sink)), false)
	block.Parent = fn
	return standIn(sink, block, body.End())
}

func whenTrueSink(condition *ast.Node) *ast.Node {
	factory := ast.NewNodeFactory(ast.NodeFactoryHooks{})
	sink := factory.NewEmptyStatement()
	branch := factory.NewIfStatement(condition, sink, nil)
	branch.Parent = condition
	return standIn(sink, branch, condition.End())
}

// A statement that exists only at `position`, so the recognisers can ask what guards that point: its start is the
// position, as a node with no extent has no leading trivia to skip.
func standIn(statement *ast.Node, parent *ast.Node, position int) *ast.Node {
	statement.Parent = parent
	statement.Loc = core.NewTextRange(position, position)
	return statement
}
