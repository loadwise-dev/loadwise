package reportcontext

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// skipOuterExpressions is ts.skipOuterExpressions(node) with every outer expression kind.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// isIdentifierNamed is `ts.isIdentifier(node) && node.text === text`.
func isIdentifierNamed(node *ast.Node, text string) bool {
	return node != nil && node.Kind == ast.KindIdentifier && node.Text() == text
}

// isProperty is isProperty of node-fs-context.ts: `receiver.property`.
func isProperty(node *ast.Node, receiver string, property string) bool {
	return node.Kind == ast.KindPropertyAccessExpression &&
		isIdentifierNamed(node.Expression(), receiver) &&
		node.Name().Text() == property
}

// hasExportModifier is hasExportModifier of review-context.ts.
func hasExportModifier(statement *ast.Node) bool {
	return ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)
}

// hasModifierKind is `node.modifiers?.some((modifier) => modifier.kind === kind)`.
func hasModifierKind(node *ast.Node, kind ast.Kind) bool {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == kind {
			return true
		}
	}
	return false
}

// callArguments is call.arguments, empty for a node without an argument list.
func callArguments(call *ast.Node) []*ast.Node {
	list := call.ArgumentList()
	if list == nil {
		return nil
	}
	return list.Nodes
}

// isFunctionDeclarationNamed reports a function declaration with a name.
func functionName(node *ast.Node) string {
	if name := node.Name(); name != nil && name.Kind == ast.KindIdentifier {
		return name.Text()
	}
	return ""
}
