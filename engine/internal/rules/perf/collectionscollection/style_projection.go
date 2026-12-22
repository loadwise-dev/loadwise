// Port of lib/performance/collections/style-projection.ts.
package collectionscollection

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Component style options split scalar defaults from multi-value axes. The
// number of axes controls the copy width, even when the product has many rows.
func styleOptions(keys *ast.Node, arrays bool, typeChecker *checker.Checker) *ast.Node {
	filter := sharedmisc.ConstInitializer(keys, typeChecker)
	if filter == nil || !coresyntaxast.IsMemberCall(filter) || tsx.Unreparse(filter.Expression()).Name().Text() != "filter" ||
		!collections.IsStandardArrayCall(filter, typeChecker) {
		return nil
	}
	list := tsx.Unreparse(tsx.Unreparse(filter.Expression()).Expression())
	if !coresyntaxast.IsMemberCall(list) || tsx.Unreparse(list.Expression()).Name().Text() != "keys" {
		return nil
	}
	options := collections.EnumeratedArgument(list, typeChecker)
	if options == nil || !ast.IsIdentifier(options) {
		return nil
	}
	property := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(options), "className")
	if property == nil {
		return nil
	}
	className := property.ValueDeclaration
	if className == nil || !ast.IsPropertySignatureDeclaration(className) || className.QuestionToken() != nil ||
		tsx.DeclaredType(className) == nil || tsx.DeclaredType(className).Kind != ast.KindStringKeyword {
		return nil
	}
	predicate := collections.SyncCallback(metadataFirstArgument(filter))
	if predicate == nil || len(tsx.Parameters(predicate)) == 0 {
		return nil
	}
	check := tsx.Unreparse(predicate.Body())
	if !arrays {
		if !ast.IsPrefixUnaryExpression(check) || check.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
			return nil
		}
		check = tsx.Unreparse(check.AsPrefixUnaryExpression().Operand)
	}
	if !coresyntaxast.IsMemberCall(check) || tsx.Unreparse(check.Expression()).Name().Text() != "isArray" ||
		!coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(tsx.Unreparse(check.Expression()).Expression()), "Array", typeChecker) {
		return nil
	}
	read := metadataFirstArgument(check)
	if read != nil && ast.IsElementAccessExpression(read) &&
		typeChecker.GetSymbolAtLocation(tsx.Unreparse(read.Expression())) == typeChecker.GetSymbolAtLocation(options) &&
		astkit.ValueDeclaration(tsx.Unreparse(read.AsElementAccessExpression().ArgumentExpression), typeChecker) == tsx.Parameters(predicate)[0] {
		return options
	}
	return nil
}

func readsStyleAxis(keys, axes *ast.Node, typeChecker *checker.Checker) bool {
	options := styleOptions(keys, true, typeChecker)
	projection := collections.SyncCallback(metadataFirstArgument(axes))
	if options == nil || projection == nil || len(tsx.Parameters(projection)) == 0 {
		return false
	}
	body := tsx.Unreparse(projection.Body())
	return ast.IsElementAccessExpression(body) && typeChecker.GetSymbolAtLocation(tsx.Unreparse(body.Expression())) == typeChecker.GetSymbolAtLocation(options) &&
		astkit.ValueDeclaration(tsx.Unreparse(body.AsElementAccessExpression().ArgumentExpression), typeChecker) == tsx.Parameters(projection)[0]
}

func axisProjection(keys, input *ast.Node, typeChecker *checker.Checker) bool {
	row := astkit.ValueDeclaration(input, typeChecker)
	if row == nil || !ast.IsParameterDeclaration(row) || !ast.IsArrowFunction(tsx.Parent(row)) {
		return false
	}
	mapping := tsx.Parent(tsx.Parent(row))
	if !coresyntaxast.IsMemberCall(mapping) || tsx.Unreparse(mapping.Expression()).Name().Text() != "map" ||
		metadataFirstArgument(mapping) != tsx.Parent(row) || !collections.IsStandardArrayCall(mapping, typeChecker) {
		return false
	}
	rows := tsx.Unreparse(tsx.Unreparse(mapping.Expression()).Expression())
	if !ast.IsIdentifier(rows) {
		return false
	}
	product := sharedmisc.ConstInitializer(rows, typeChecker)
	if product == nil || !ast.IsCallExpression(product) || len(tsx.Arguments(product)) != 1 {
		return false
	}
	axes := ast.SkipOuterExpressions(metadataFirstArgument(product), ast.OEKAll)
	if !coresyntaxast.IsMemberCall(axes) || tsx.Unreparse(axes.Expression()).Name().Text() != "map" || !collections.IsStandardArrayCall(axes, typeChecker) {
		return false
	}
	refs := coresyntaxast.ReferencesOf(keys, ast.GetSourceFileOfNode(keys).AsNode(), typeChecker)
	return len(refs) == 2 && slices.Contains(refs, tsx.Unreparse(tsx.Unreparse(axes.Expression()).Expression())) && readsStyleAxis(keys, axes, typeChecker)
}

func styleProjection(call, input, key, value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(input) {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(call))
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	parameters := tsx.Parameters(callback)
	item := parameters[1]
	if ast.IsElementAccessExpression(key) && ast.IsIdentifier(tsx.Unreparse(key.Expression())) && len(parameters) > 2 {
		return astkit.ValueDeclaration(tsx.Unreparse(key.AsElementAccessExpression().ArgumentExpression), typeChecker) == parameters[2] &&
			astkit.ValueDeclaration(value, typeChecker) == item && axisProjection(tsx.Unreparse(key.Expression()), input, typeChecker)
	}
	if !ast.IsElementAccessExpression(value) || astkit.ValueDeclaration(key, typeChecker) != item ||
		astkit.ValueDeclaration(tsx.Unreparse(value.AsElementAccessExpression().ArgumentExpression), typeChecker) != item {
		return false
	}
	options := styleOptions(input, false, typeChecker)
	return options != nil && typeChecker.GetSymbolAtLocation(options) == typeChecker.GetSymbolAtLocation(tsx.Unreparse(value.Expression())) &&
		len(coresyntaxast.ReferencesOf(input, ast.GetSourceFileOfNode(input).AsNode(), typeChecker)) == 1
}
