package quality

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Only one export, assembled entirely from literals and earlier constant tables.
// Every local must feed that export, so independent tables remain reportable.
func literalModule(source *ast.SourceFile) bool {
	used := map[string]bool{}
	exported := false
	for _, statement := range tsx.Statements(source.AsNode()) {
		if exported {
			return false
		}
		if ast.IsExportAssignment(statement) {
			if !literalTable(statement.Expression(), used) {
				return false
			}
			exported = true
			continue
		}
		if !ast.IsVariableStatement(statement) {
			return false
		}
		list := statement.AsVariableStatement().DeclarationList
		if !coresyntaxast.HasBitMask(list.LoadFlags(), ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) {
			return false
		}
		exported = tsx.HasModifier(statement, ast.KindExportKeyword)
		declarations := list.AsVariableDeclarationList().Declarations.Nodes
		if exported && len(declarations) != 1 {
			return false
		}
		for _, declaration := range declarations {
			if !ast.IsIdentifier(declaration.Name()) || !literalTable(declaration.Initializer(), used) {
				return false
			}
			if !exported {
				used[declaration.Name().Text()] = false
			}
		}
	}
	for _, referenced := range used {
		if !referenced {
			return false
		}
	}
	return exported
}

func literalTable(value *ast.Node, used map[string]bool) bool {
	if value == nil {
		return false
	}
	value = ast.SkipOuterExpressions(value, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(value) && !ast.IsArrayLiteralExpression(value) && !ast.IsIdentifier(value) {
		return false
	}
	return !maintanalysis.SearchNodes(value, func(node *ast.Node) model.WalkStep {
		switch node.Kind {
		case ast.KindObjectLiteralExpression, ast.KindArrayLiteralExpression, ast.KindPropertyAssignment,
			ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral, ast.KindNumericLiteral,
			ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
			return model.WalkStepContinue
		case ast.KindShorthandPropertyAssignment:
			if node.AsShorthandPropertyAssignment().ObjectAssignmentInitializer == nil {
				return model.WalkStepContinue
			}
		case ast.KindIdentifier:
			parent := tsx.Parent(node)
			if ast.IsPropertyAssignment(parent) && parent.Name() == node {
				return model.WalkStepContinue
			}
			if _, known := used[node.Text()]; known {
				used[node.Text()] = true
				return model.WalkStepContinue
			}
		}
		return model.WalkStepStop
	})
}
