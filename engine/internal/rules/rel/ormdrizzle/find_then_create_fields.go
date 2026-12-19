// Port of lib/performance/orm/find-then-create-fields.ts.

package ormdrizzle

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// objectFieldAssignment is `PropertyAssignment | ShorthandPropertyAssignment`.
type objectFieldAssignment = *ast.Node

// fieldValues is the TS `FieldValues` of find-then-create-fields.ts: field name to the normalized text of the value it
// is looked up or created with. The names are iterated in insertion order.
type fieldValues = *jskit.Map[string, string]

// findCreateLibrary is the library a lookup or insert goes through; it picks the fix the finding suggests.
type findCreateLibrary string

const (
	libraryPrisma    findCreateLibrary = "prisma"
	libraryTypeorm   findCreateLibrary = "typeorm"
	librarySequelize findCreateLibrary = "sequelize"
	libraryMongoose  findCreateLibrary = "mongoose"
	libraryMongodb   findCreateLibrary = "mongodb"
	libraryMikroOrm  findCreateLibrary = "mikro-orm"
	libraryKnex      findCreateLibrary = "knex"
	libraryKysely    findCreateLibrary = "kysely"
	libraryObjection findCreateLibrary = "objection"
	libraryRedis     findCreateLibrary = "redis"
)

// lookupSite is a lookup call that pins one row (or key) by equality on the listed fields.
type lookupSite struct {
	library findCreateLibrary
	model   string
	// table is nil where TypeScript has undefined.
	table  *model.SchemaTable
	call   *ast.Node
	method string
	fields fieldValues
}

// creationSite is an insert call and the fields it writes.
type creationSite struct {
	library findCreateLibrary
	model   string
	// table is nil where TypeScript has undefined.
	table *model.SchemaTable
	// node is a MemberName.
	node   *ast.Node
	method string
	fields fieldValues
}

var logicalFilters = map[string]bool{"AND": true, "OR": true, "NOT": true}

var whitespaceRuns = jsre.MustCompile(`\s+`, "g")

func normalized(node *ast.Node) string {
	text := tsx.Text(ast.GetSourceFileOfNode(node), node)
	return whitespaceRuns.Replace(text, func(match *jsre.Match) string { return "" })
}

// objectFields reads `{ email, name: dto.name }` as name -> value text; nil when a spread or method could hide the
// key. valueOf returns false where the TypeScript callback returns undefined.
func objectFields(literal *ast.Node, valueOf func(property objectFieldAssignment) (string, bool)) fieldValues {
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	fields := jskit.NewMap[string, string]()
	for _, property := range literal.Properties() {
		if !ast.IsShorthandPropertyAssignment(property) && !ast.IsPropertyAssignment(property) {
			return nil
		}
		name, ok := perfanalysis.PropertyName(property)
		if !ok || name == "" {
			return nil
		}
		value, ok := valueOf(property)
		if !ok {
			return nil
		}
		fields.Set(name, value)
	}
	if fields.Len() > 0 {
		return fields
	}
	return nil
}

func plainValue(property objectFieldAssignment) (string, bool) {
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name().Text(), true
	}
	return normalized(property.Initializer()), true
}

// equalityValue is an equality filter: a plain value, or `{ equals: value }`. Operators and nested filters do not pin
// one row.
func equalityValue(property objectFieldAssignment, context *rule.Context) (string, bool) {
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name().Text(), true
	}
	value := skipOuterExpressions(property.Initializer())
	if ast.IsObjectLiteralExpression(value) {
		properties := value.Properties()
		if len(properties) == 1 && ast.IsPropertyAssignment(properties[0]) {
			if name, ok := perfanalysis.PropertyName(properties[0]); ok && name == "equals" {
				return normalized(properties[0].Initializer()), true
			}
		}
		return "", false
	}
	if ast.IsArrayLiteralExpression(value) {
		return "", false
	}
	if ast.IsCallExpression(value) && ast.IsIdentifier(tsx.Unreparse(value.Expression())) &&
		perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(value.Expression()), context.Checker, []string{"typeorm"}) {
		return "", false
	}
	return normalized(value), true
}

// whereFields: logical operators (`OR`, Mongo `$or`) widen the match, so they do not pin one row.
func whereFields(literal *ast.Node, context *rule.Context) fieldValues {
	fields := objectFields(literal, func(property objectFieldAssignment) (string, bool) {
		return equalityValue(property, context)
	})
	if fields == nil {
		return nil
	}
	for _, name := range fields.Keys() {
		if logicalFilters[name] || len(name) > 0 && name[0] == '$' {
			return nil
		}
	}
	return fields
}

// optionProperty is the initializer of the named option of an options object literal; nil where TypeScript returns
// undefined.
func optionProperty(options *ast.Node, name string) *ast.Node {
	literal := skipOuterExpressions(options)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	// A spread may override the option, so its value is unknown.
	for _, property := range literal.Properties() {
		if ast.IsSpreadAssignment(property) {
			return nil
		}
	}
	for _, property := range literal.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		if propertyName, ok := perfanalysis.PropertyName(property); ok && propertyName == name {
			return skipOuterExpressions(property.Initializer())
		}
	}
	return nil
}

// The helpers below are not in the TypeScript file; they stand for inline expressions that several files of the unit
// use.

// skipOuterExpressions is ts.skipOuterExpressions(node); nil stays nil.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// firstArgument is `call.arguments[0]`; nil where TypeScript has undefined.
func firstArgument(call *ast.Node) *ast.Node {
	return argumentAt(call, 0)
}

// argumentAt is `call.arguments[index]`; nil where TypeScript has undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return arguments[index]
}
