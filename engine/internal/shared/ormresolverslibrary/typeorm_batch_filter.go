// Port of lib/performance/orm/typeorm-batch-filter.ts.
package ormresolverslibrary

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relcore"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const maxFilterDepth = 3

// PassesInBatch is passesInBatch of typeorm-batch-filter.ts, for a CallExpression. `In(chunk)` anywhere in a read's
// options or a write's criteria, including beside a spread or inside a relation filter, handles one chunk of the
// loop's list per iteration: `count({ where: { id: In(chunk) } })`.
func PassesInBatch(call *ast.Node, typeChecker *checker.Checker) bool {
	loop := collections.FindRepeatOwner(call, typeChecker)
	if loop == nil {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if hasInBatch(argument, loop, typeChecker, 0) {
			return true
		}
	}
	return false
}

func hasInBatch(expression *ast.Node, loop model.RepeatOwner, typeChecker *checker.Checker, depth int) bool {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsCallExpression(value) && ast.IsIdentifier(tsx.Unreparse(value.Expression())) && len(tsx.Arguments(value)) == 1 {
		imported := relcore.TypeormImportOf(tsx.Unreparse(value.Expression()), typeChecker)
		return imported != nil && *imported == "In" && queryloopsquery.IsBatchCollection(tsx.Arguments(value)[0], loop, typeChecker, 0)
	}
	// `const options = { where: { id: In(chunk) } }` built just before the call.
	if ast.IsIdentifier(value) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		return hasInBatchInConst(declaration, loop, typeChecker, depth)
	}
	// An array of WHERE objects is a disjunction, where any arm without the batch could match every
	// row, so only an array whose arms all carry the batch counts.
	if depth < maxFilterDepth && ast.IsArrayLiteralExpression(value) {
		elements := value.Elements()
		if len(elements) == 0 {
			return false
		}
		for _, arm := range elements {
			if ast.IsSpreadElement(arm) || !hasInBatch(arm, loop, typeChecker, depth+1) {
				return false
			}
		}
		return true
	}
	if depth >= maxFilterDepth || !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if ast.IsPropertyAssignment(property) {
			if hasInBatch(property.Initializer(), loop, typeChecker, depth+1) {
				return true
			}
			continue
		}
		// `{ where }` naming a const built just before the call.
		if ast.IsShorthandPropertyAssignment(property) {
			var declaration *ast.Node
			if symbol := typeChecker.GetShorthandAssignmentValueSymbol(property); symbol != nil {
				declaration = symbol.ValueDeclaration
			}
			if hasInBatchInConst(declaration, loop, typeChecker, depth+1) {
				return true
			}
		}
	}
	return false
}

func hasInBatchInConst(declaration *ast.Node, loop model.RepeatOwner, typeChecker *checker.Checker, depth int) bool {
	if declaration == nil || !ast.IsVariableDeclaration(declaration) ||
		!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return false
	}
	if declaration.Initializer() == nil {
		return false
	}
	initializer := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	return (ast.IsObjectLiteralExpression(initializer) || ast.IsArrayLiteralExpression(initializer)) &&
		hasInBatch(initializer, loop, typeChecker, depth)
}
