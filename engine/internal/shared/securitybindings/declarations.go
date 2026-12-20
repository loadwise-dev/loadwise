// Port of lib/security/declarations.ts.
// Small readers of declaration nodes shared by the security rules.
package securitybindings

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// DeclaredNameOf is the identifier or string a declaration is named by, when it has a name; nil otherwise.
func DeclaredNameOf(declaration *ast.Node) *string {
	if declaration == nil {
		return nil
	}
	name := declaration.Name()
	if name == nil {
		return nil
	}
	// Only name nodes that carry a string `text` count (identifiers, private identifiers and literals); computed
	// names, binding patterns and qualified names have none.
	switch name.Kind {
	case ast.KindIdentifier, ast.KindPrivateIdentifier, ast.KindStringLiteral, ast.KindNumericLiteral,
		ast.KindBigIntLiteral, ast.KindNoSubstitutionTemplateLiteral:
		text := name.Text()
		return &text
	}
	return nil
}

// TypeAnnotationOf is the annotated type of a declaration that can carry one; nil when it has none.
func TypeAnnotationOf(declaration *ast.Node) *ast.Node {
	hasAnnotation := ast.IsParameterDeclaration(declaration) ||
		ast.IsVariableDeclaration(declaration) ||
		ast.IsPropertyDeclaration(declaration) ||
		ast.IsPropertySignatureDeclaration(declaration) ||
		ast.IsFunctionLike(declaration)
	if !hasAnnotation {
		return nil
	}
	return tsx.DeclaredType(declaration)
}

// BodyOf is the body of a function-like node; nil for anything else.
func BodyOf(node *ast.Node) *ast.Node {
	if !ast.IsFunctionLike(node) {
		return nil
	}
	return node.Body()
}
