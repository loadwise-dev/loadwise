package analysismodule

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const constantAssertionReason = "This constant only makes the compiler check its type, so nothing is meant to import it. Exporting it keeps it from being reported as unused inside the file."

// assertsConstantType finds `export const covered: [Missing] extends [never] ? true : Missing = true`, which stops
// compiling as soon as something is missing.
func (module *exportingModule) assertsConstantType(name string) bool {
	if !module.contains("never") {
		return false
	}
	return slices.ContainsFunc(module.statements(), func(statement *ast.Node) bool {
		if !ast.IsVariableStatement(statement) {
			return false
		}
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		return slices.ContainsFunc(declarations, func(declaration *ast.Node) bool {
			return ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name && assertsNever(declaration)
		})
	})
}

func assertsNever(declaration *ast.Node) bool {
	written, initializer := declaration.Type(), declaration.Initializer()
	if written == nil || initializer == nil || initializer.Kind != ast.KindTrueKeyword || !ast.IsConditionalTypeNode(written) {
		return false
	}
	conditional := written.AsConditionalTypeNode()
	return isNeverType(conditional.ExtendsType) && isTrueType(conditional.TrueType)
}

// isNeverType accepts `never` and `[never]`, the form that keeps a union from being distributed.
func isNeverType(written *ast.Node) bool {
	if ast.IsTupleTypeNode(written) {
		elements := written.Elements()
		return len(elements) == 1 && elements[0].Kind == ast.KindNeverKeyword
	}
	return written.Kind == ast.KindNeverKeyword
}

func isTrueType(written *ast.Node) bool {
	return ast.IsLiteralTypeNode(written) && written.AsLiteralTypeNode().Literal.Kind == ast.KindTrueKeyword
}
