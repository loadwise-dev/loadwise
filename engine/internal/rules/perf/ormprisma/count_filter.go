package ormprisma

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// mayCountManyRows reports that the count's filter is readable and fixes no primary key or unique constraint of the
// model, so it can match more than one row.
func mayCountManyRows(context *rule.Context, call *ast.Node, modelName string) bool {
	pinned := jskit.NewSet[string]()
	if arguments := tsx.Arguments(call); len(arguments) != 0 {
		options := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
		for _, property := range options.Properties() {
			// The caller allows only a `where` option, and a shorthand one hides its filter.
			if !ast.IsPropertyAssignment(property) || !equalityFields(tsx.Unreparse(property.Initializer()), pinned, context) {
				return false
			}
		}
	}
	return modelAllowsMultipleRows(context, modelName, pinned.Values())
}

func modelAllowsMultipleRows(context *rule.Context, modelName string, fields []string) bool {
	fileSystem := prismaFileSystem(context)
	directory := tspath.GetDirectoryPath(prismaResolvedPath(fileSystem, context.File.FileName()))
	known := false
	for _, owner := range schemaOwnerDirectories(fileSystem, directory) {
		schema := LoadPrismaSchema(fileSystem, owner)
		if schema == nil {
			continue
		}
		table, ok := schema.Models.Get(modelName)
		if !ok {
			continue
		}
		known = true
		if pinsOneRow(perfmisc.Describe(context, table), fields) {
			return false
		}
	}
	return known
}

// One syntactic element can expand to many values when it is a spread.
func singletonFilterList(value *ast.Node) bool {
	value = sharedmisc.UnwrapExpression(tsx.Unreparse(value))
	return ast.IsArrayLiteralExpression(value) && len(value.Elements()) == 1 && !ast.IsSpreadElement(value.Elements()[0])
}

// equalityFields adds the fields a `where` object fixes to one value, and reports whether all of it could be read.
func equalityFields(where *ast.Node, fields *jskit.Set[string], context *rule.Context) bool {
	where = sharedmisc.UnwrapExpression(where)
	if where == nil || !ast.IsObjectLiteralExpression(where) {
		return false
	}
	for _, property := range where.Properties() {
		name, _ := perfanalysis.PropertyName(property)
		if name == "" || (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)) {
			return false
		}
		value := property.Name()
		if ast.IsPropertyAssignment(property) {
			value = sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		}
		// A field alias can hide a multi-value filter such as { in: [a, b] }.
		if ast.IsIdentifier(value) && name != "AND" && name != "OR" && name != "NOT" {
			if resolved := sharedmisc.SingleUseConstValue(value, context.Checker, nil); resolved != nil {
				value = resolved
			}
		}
		switch {
		case name == "NOT" || (name == "OR" && !singletonFilterList(value)):
			continue
		case name == "AND" || name == "OR":
			parts := []*ast.Node{value}
			if ast.IsArrayLiteralExpression(value) {
				parts = value.Elements()
			}
			for _, part := range parts {
				if !equalityFields(part, fields, context) {
					return false
				}
			}
		case !ast.IsObjectLiteralExpression(value):
			fields.Add(name)
		default:
			for _, operator := range value.Properties() {
				operatorName, _ := perfanalysis.PropertyName(operator)
				if operatorName == "" {
					return false
				}
				singleton := operatorName == "in" && ast.IsPropertyAssignment(operator) && singletonFilterList(operator.Initializer())
				if operatorName == "equals" || singleton {
					fields.Add(name)
				}
			}
		}
	}
	return true
}

// pinsOneRow reports that every key of a primary key or unique index of the table is among the fields.
func pinsOneRow(info *perfmisc.TableInfo, fields []string) bool {
	names := jskit.NewSet[string]()
	for _, field := range fields {
		for _, name := range perfmisc.LowerNames(info.Table, field).Values() {
			names.Add(name)
		}
	}
	covered := func(index model.SchemaIndex) bool {
		return (index.Unique || index.Primary) && len(index.Keys) != 0 &&
			!slices.ContainsFunc(index.Keys, func(key model.SchemaIndexKey) bool {
				return key.Column == "" || !names.Has(jskit.ToLowerCase(key.Column))
			})
	}
	if slices.ContainsFunc(info.Table.Indexes, covered) {
		return true
	}
	return info.Migration != nil && slices.ContainsFunc(info.Migration.Indexes, covered)
}
