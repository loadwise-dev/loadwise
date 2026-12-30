package quality

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	literalModuleReason = "This module exports a single static data table. Keeping its entries together can be intentional."
	literalScriptReason = "This script declares a single static data table and nothing else. Keeping its entries together can be intentional."
)

// literalTableContext is the reason for a file that is one table of literals, or "".
func literalTableContext(source *ast.SourceFile) string {
	switch {
	case literalModule(source):
		return literalModuleReason
	case literalScript(source):
		return literalScriptReason
	case textCatalog(source):
		return textCatalogReason
	}
	return ""
}

// literalScript is for a classic script, which shares its table as a global: `var NAME = {...}` and nothing else.
// In a `.mjs`, `.cjs` or TypeScript file the same table reaches nobody, so it is dead code instead.
func literalScript(source *ast.SourceFile) bool {
	statements := tsx.Statements(source.AsNode())
	if !strings.HasSuffix(source.FileName(), ".js") || len(statements) != 1 || !ast.IsVariableStatement(statements[0]) || tsx.HasModifier(statements[0], ast.KindExportKeyword) {
		return false
	}
	list := statements[0].AsVariableStatement().DeclarationList
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	return list.LoadFlags()&ast.NodeFlagsBlockScoped == 0 && len(declarations) == 1 &&
		ast.IsIdentifier(declarations[0].Name()) && literalTable(declarations[0].Initializer(), nil)
}

// Only one export, assembled entirely from literals and earlier constant tables.
// Every local must feed that export, so independent tables remain reportable.
func literalModule(source *ast.SourceFile) bool {
	used := map[string]bool{}
	exported := false
	for _, statement := range tsx.Statements(source.AsNode()) {
		if exported {
			return false
		}
		if isDirective(statement) || importsNoTableValue(source, statement) {
			continue
		}
		if value := exportedValue(statement); value != nil {
			if !literalTable(value, used) {
				return false
			}
			exported = true
			continue
		}
		if ast.IsEnumDeclaration(statement) {
			if !literalEnum(statement) {
				return false
			}
			exported = tsx.HasModifier(statement, ast.KindExportKeyword)
			if !exported {
				used[statement.Name().Text()] = false
			}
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

// importsNoTableValue accepts every named import of a TypeScript file: a table of literals cannot read an imported value,
// so the names serve its types. In JavaScript the same statement loads code.
func importsNoTableValue(source *ast.SourceFile, statement *ast.Node) bool {
	return ast.IsImportDeclaration(statement) && statement.ImportClause() != nil && !ast.IsSourceFileJS(source)
}

// isDirective is for `'use strict'` and `'use client'`.
func isDirective(statement *ast.Node) bool {
	return ast.IsExpressionStatement(statement) && ast.IsStringLiteral(statement.Expression())
}

// exportedValue is what `export default value` or `export { value }` hands out, or nil.
func exportedValue(statement *ast.Node) *ast.Node {
	switch {
	case ast.IsExportAssignment(statement):
		return statement.Expression()
	case ast.IsExportDeclaration(statement):
		clause := statement.AsExportDeclaration().ExportClause
		if statement.ModuleSpecifier() == nil && clause != nil && ast.IsNamedExports(clause) && len(clause.Elements()) == 1 {
			return clause.Elements()[0].PropertyNameOrName()
		}
	}
	return nil
}

// literalEnum is a table whose rows are the members. A member without a value gets the next number.
func literalEnum(declaration *ast.Node) bool {
	for _, member := range declaration.AsEnumDeclaration().Members.Nodes {
		if member.Initializer() != nil && !onlyLiterals(member.Initializer(), nil) {
			return false
		}
	}
	return true
}

func literalTable(value *ast.Node, used map[string]bool) bool {
	if value == nil {
		return false
	}
	value = ast.SkipOuterExpressions(value, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(value) && !ast.IsArrayLiteralExpression(value) && !ast.IsIdentifier(value) {
		return false
	}
	return onlyLiterals(value, used)
}

// onlyLiterals allows literals and the names in used, which it marks.
func onlyLiterals(value *ast.Node, used map[string]bool) bool {
	var imports map[string]bool
	return !maintanalysis.SearchNodes(value, func(node *ast.Node) model.WalkStep {
		switch node.Kind {
		case ast.KindObjectLiteralExpression, ast.KindArrayLiteralExpression, ast.KindPropertyAssignment,
			ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral, ast.KindNumericLiteral,
			ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword, ast.KindPlusToken:
			return model.WalkStepContinue
		case ast.KindSpreadAssignment:
			if ast.IsIdentifier(node.Expression()) {
				return model.WalkStepContinue
			}
		case ast.KindPrefixUnaryExpression:
			// `-1.5` is a number.
			if ast.IsNumericLiteral(node.AsPrefixUnaryExpression().Operand) {
				return model.WalkStepContinue
			}
		case ast.KindBinaryExpression:
			// A long text is often split over lines with `+`.
			if node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
				return model.WalkStepContinue
			}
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
			// `{ ...english, save: "Guardar" }` completes the table that another module exports.
			if ast.IsSpreadAssignment(parent) {
				if imports == nil {
					imports = importedBindingNames(ast.GetSourceFileOfNode(node))
				}
				if imports[node.Text()] {
					return model.WalkStepContinue
				}
			}
		}
		return model.WalkStepStop
	})
}
