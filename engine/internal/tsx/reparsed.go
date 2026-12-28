package tsx

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// In JavaScript files typescript-go synthesizes nodes from JSDoc, flagged Reparsed: a cast around the expression of
// `/** @type {T} */ (value)`, type annotations, modifiers, type parameters. TypeScript's tree has none of them. The
// functions here give the tree as TypeScript shapes it; a rule that reads node.parent, a statement list, a parameter
// list, a declared type or an expression slot in a file that can be JavaScript goes through them.

// IsReparsed reports whether typescript-go synthesized the node from JSDoc.
// Maintainability reads nodes while the binder completes their flags, hence LoadFlags.
func IsReparsed(node *ast.Node) bool {
	return node.LoadFlags()&ast.NodeFlagsReparsed != 0
}

// IsReparsedCast reports whether the node is a cast synthesized from a JSDoc `@type` or `@satisfies` tag. Its
// expression is a real node, which TypeScript holds directly in the slot the cast occupies. typescript-go flags the
// cloned type of such a cast as reparsed but leaves the cast node itself unflagged (makeNewCast of parser/reparser.go),
// so the type is what identifies it; a real `as` expression has a type that was parsed from the source.
func IsReparsedCast(node *ast.Node) bool {
	return (node.Kind == ast.KindAsExpression ||
		node.Kind == ast.KindTypeAssertionExpression ||
		node.Kind == ast.KindSatisfiesExpression) &&
		isReparsedCastNode(node)
}

func isReparsedCastNode(node *ast.Node) bool {
	if IsReparsed(node) {
		return true
	}
	typeNode := node.Type()
	return typeNode != nil && IsReparsed(typeNode)
}

// Parent is node.parent as TypeScript has it: without the synthesized casts.
func Parent(node *ast.Node) *ast.Node {
	parent := node.Parent
	for parent != nil && IsReparsedCast(parent) {
		parent = parent.Parent
	}
	return parent
}

// Unreparse drops the synthesized casts around the node an expression slot holds; nil stays nil.
func Unreparse(node *ast.Node) *ast.Node {
	for node != nil && IsReparsedCast(node) {
		node = node.Expression()
	}
	return node
}

// DeclaredType is node.type, which TypeScript leaves undefined for a JSDoc annotation.
func DeclaredType(node *ast.Node) *ast.Node {
	typeNode := node.Type()
	if typeNode != nil && IsReparsed(typeNode) {
		return nil
	}
	return typeNode
}

// WithoutReparsed drops the synthesized nodes of a list (statements such as a JSDoc typedef, parameters). The list is
// returned as it is when it holds none.
func WithoutReparsed(nodes []*ast.Node) []*ast.Node {
	for index, node := range nodes {
		if !IsReparsed(node) {
			continue
		}
		kept := append([]*ast.Node{}, nodes[:index]...)
		for _, rest := range nodes[index+1:] {
			if !IsReparsed(rest) {
				kept = append(kept, rest)
			}
		}
		return kept
	}
	return nodes
}

// Statements is block.statements or sourceFile.statements.
func Statements(node *ast.Node) []*ast.Node {
	return WithoutReparsed(node.Statements())
}

// Parameters is function.parameters.
func Parameters(function *ast.Node) []*ast.Node {
	return WithoutReparsed(function.Parameters())
}

// QuestionToken is node.questionToken, which TypeScript leaves undefined for an optional JSDoc `@param`.
func QuestionToken(node *ast.Node) *ast.Node {
	token := node.QuestionToken()
	if token != nil && IsReparsed(token) {
		return nil
	}
	return token
}

// HasModifier is `node.modifiers?.some((modifier) => modifier.kind === kind)`. typescript-go adds modifiers it
// synthesizes from JSDoc tags (@private, @readonly...), which TypeScript's node.modifiers does not have.
func HasModifier(node *ast.Node, kind ast.Kind) bool {
	for _, modifier := range node.ModifierNodes() {
		if modifier.Kind == kind && !IsReparsed(modifier) {
			return true
		}
	}
	return false
}
