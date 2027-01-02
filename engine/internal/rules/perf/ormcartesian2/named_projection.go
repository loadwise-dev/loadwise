package ormcartesian2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func namedRelationCountProperty(options *ast.Node, context *rule.Context) *ast.Node {
	for _, key := range []string{"select", "include"} {
		property := optionProperty(options, key)
		if property == nil {
			continue
		}
		value := propertyValue(property)
		if ast.IsShorthandPropertyAssignment(property) {
			value = property.Name()
		}
		if value == nil || !ast.IsIdentifier(value) {
			continue
		}
		projection := localPrismaProjection(value, context)
		if projection == nil {
			continue
		}
		if count := optionProperty(projection, "_count"); count != nil {
			return count
		}
	}
	return nil
}

var projectionsByDeclaration = rule.NewKey[map[*ast.Node]*ast.Node]("ormcartesian2.prisma-projections")

// Shared projections need their reference list checked only once per program.
func localPrismaProjection(name *ast.Node, context *rule.Context) *ast.Node {
	symbol := sharedmisc.SymbolOf(name, context.Checker)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if !ast.IsVariableDeclaration(declaration) || ast.GetSourceFileOfNode(declaration) != context.File {
		return nil
	}
	cache := projectionsByDeclaration.InProgram(context.Program, func() map[*ast.Node]*ast.Node {
		return make(map[*ast.Node]*ast.Node)
	})
	if value, known := cache[declaration]; known {
		return value
	}
	value := privateProjectionLiteral(declaration, context)
	cache[declaration] = value
	return value
}

// A const protects the binding, not its contents. Only accept a private literal
// whose nested objects cannot be reached through another alias or a shallow copy.
func privateProjectionLiteral(declaration *ast.Node, context *rule.Context) *ast.Node {
	if !ast.IsIdentifier(declaration.Name()) || !coresyntaxast.IsConstDeclaration(declaration) || isExportedDeclaration(declaration) {
		return nil
	}
	scope := tsx.Parent(tsx.Parent(tsx.Parent(declaration)))
	if !ast.IsBlock(scope) && !(ast.IsSourceFile(scope) && ast.IsExternalModule(context.File)) {
		return nil
	}
	literal := sharedmisc.UnwrapExpression(declaration.Initializer())
	if literal == nil || !ast.IsObjectLiteralExpression(literal) || !literalProjectionFields(literal) {
		return nil
	}
	for _, use := range coresyntaxast.ReferencesOf(declaration.Name(), context.File.AsNode(), context.Checker) {
		if !sharedmisc.IsTypeOnlyReference(use) && !prismaProjectionRead(use, context) {
			return nil
		}
	}
	return literal
}

func literalProjectionFields(literal *ast.Node) bool {
	for _, property := range literal.Properties() {
		value := propertyValue(property)
		if value == nil || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		if ast.IsObjectLiteralExpression(value) {
			if !literalProjectionFields(value) {
				return false
			}
		} else if value.Kind != ast.KindTrueKeyword && value.Kind != ast.KindFalseKeyword {
			return false
		}
	}
	return true
}

func prismaProjectionRead(use *ast.Node, context *rule.Context) bool {
	property := tsx.Parent(sharedmisc.OutermostExpression(use))
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return false
	}
	key, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
	options := tsx.Parent(property)
	if !known || (key != "select" && key != "include") || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	// Accessors can mutate this.select or this.include without naming the projection.
	for _, member := range options.Properties() {
		if ast.IsGetAccessorDeclaration(member) || ast.IsSetAccessorDeclaration(member) {
			return false
		}
	}
	argument := sharedmisc.OutermostExpression(options)
	call := tsx.Parent(argument)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 || tsx.Arguments(call)[0] != argument {
		return false
	}
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "findMany" {
		return false
	}
	modelName, _ := ormprisma.PrismaModelName(context.FS(), access.Name(), context.Checker)
	return modelName != ""
}
