// The filters that keep an ORM list query to one row or to a list of ids: a unique key matched
// against a single value, or a unique key matched against a list whose length decides the rows.

package orm

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var typeormPackages = []string{"typeorm"}
var drizzlePackages = []string{"drizzle-orm"}

// callee is `call.expression` of a call.
func callee(call *ast.Node) *ast.Node {
	return tsx.Unreparse(call.Expression())
}

func isUniqueColumn(table *model.SchemaTable, name string) bool {
	if table == nil {
		return name == "id"
	}
	for _, index := range table.Indexes {
		if index.Unique && index.Predicate == "" && len(index.Keys) == 1 && index.Keys[0].Column == name {
			return true
		}
	}
	return false
}

// The library export an operator is bound to: `oneOf` in `import { In as oneOf }` is In.
func operatorName(context *rule.Context, function *ast.Node) string {
	if binding := coresyntaxast.ResolveImportedBinding(function, context.Checker, nil); binding != nil && binding.Exported != nil {
		return *binding.Exported
	}
	return function.Text()
}

// A fixed-size literal list or a single value; an `in` over a variable can hold any number of ids.
// Among TypeORM's operators only `Equal` and `In` over a literal pin values: `MoreThan(cursor)` or
// `Not(id)` match most of the table.
func isBoundedValue(value *ast.Node, context *rule.Context) bool {
	node := sharedmisc.UnwrapExpression(value)
	if ast.IsArrayLiteralExpression(node) {
		return true
	}
	if ast.IsObjectLiteralExpression(node) {
		for _, property := range node.Properties() {
			if !ast.IsPropertyAssignment(property) {
				continue
			}
			name := propertyNameOf(property)
			if name == "equals" || (name == "in" && ast.IsArrayLiteralExpression(sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer())))) {
				return true
			}
		}
		return false
	}
	if ast.IsCallExpression(node) && ast.IsIdentifier(callee(node)) {
		function := callee(node)
		argument := astkit.Argument(node, 0)
		name := operatorName(context, function)
		if name == "In" {
			return argument != nil && ast.IsArrayLiteralExpression(sharedmisc.UnwrapExpression(argument))
		}
		if perfanalysis.DeclaredInPackage(context.FS(), function, context.Checker, typeormPackages) {
			return name == "Equal"
		}
	}
	return true
}

// `id: { in: ids }`, `_id: { $in: ids }`, `id: { [Op.in]: ids }` and `id: In(ids)`: the list a
// unique column is matched against. Such a query returns at most as many rows as the list holds.
func idListOf(context *rule.Context, filter *ast.Node, table *model.SchemaTable) *ast.Node {
	literal := sharedmisc.UnwrapExpression(filter)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	for _, property := range literal.Properties() {
		name := ""
		if ast.IsPropertyAssignment(property) {
			name = propertyNameOf(property)
		}
		if name == "" || !(name == "_id" || isUniqueColumn(table, name)) {
			continue
		}
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		if ast.IsCallExpression(value) && ast.IsIdentifier(callee(value)) && operatorName(context, callee(value)) == "In" {
			return astkit.Argument(value, 0)
		}
		operator := firstIDListOperator(context, value)
		if operator != nil && ast.IsPropertyAssignment(operator) {
			return tsx.Unreparse(operator.Initializer())
		}
	}
	return nil
}

// firstIDListOperator is the first `in` operator of an object literal value, or nil.
func firstIDListOperator(context *rule.Context, value *ast.Node) *ast.Node {
	if !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	for _, candidate := range value.Properties() {
		if isIdListOperator(context, candidate) {
			return candidate
		}
	}
	return nil
}

func pinsUniqueRow(context *rule.Context, where *ast.Node, table *model.SchemaTable) bool {
	filter := sharedmisc.UnwrapExpression(where)
	if filter == nil || !ast.IsObjectLiteralExpression(filter) {
		return false
	}
	for _, property := range filter.Properties() {
		if ast.IsShorthandPropertyAssignment(property) {
			if isUniqueColumn(table, property.Name().Text()) {
				return true
			}
			continue
		}
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		name := propertyNameOf(property)
		if name != "" && isUniqueColumn(table, name) && isBoundedValue(tsx.Unreparse(property.Initializer()), context) {
			return true
		}
	}
	return false
}

func idPropertyValue(property *ast.Node) *ast.Node {
	if ast.IsShorthandPropertyAssignment(property) {
		if property.Name().Text() == "id" {
			return property.Name()
		}
		return nil
	}
	if ast.IsPropertyAssignment(property) && propertyNameOf(property) == "id" {
		return tsx.Unreparse(property.Initializer())
	}
	return nil
}

// Sequelize turns an array value into `IN (...)`, so `where: { id: ids }` matches as many rows as
// the array holds, the same as `[Op.in]: ids`. A literal array has a fixed size.
func sequelizeArrayIdList(context *rule.Context, where *ast.Node) *ast.Node {
	filter := sharedmisc.UnwrapExpression(where)
	if filter == nil || !ast.IsObjectLiteralExpression(filter) {
		return nil
	}
	for _, property := range filter.Properties() {
		value := idPropertyValue(property)
		if value != nil && !ast.IsArrayLiteralExpression(sharedmisc.UnwrapExpression(value)) &&
			context.Checker.IsArrayType(context.Checker.GetTypeAtLocation(value)) {
			return value
		}
	}
	return nil
}

func drizzleConditionPins(context *rule.Context, condition *ast.Node) bool {
	if !ast.IsCallExpression(condition) || !ast.IsIdentifier(callee(condition)) {
		return false
	}
	function := callee(condition)
	// Every conjunct of `and(...)` holds, so one that pins the row pins the result; `or` does not.
	name := operatorName(context, function)
	if name == "and" && perfanalysis.DeclaredInPackage(context.FS(), function, context.Checker, drizzlePackages) {
		for _, conjunct := range tsx.Arguments(condition) {
			if drizzleConditionPins(context, sharedmisc.UnwrapExpression(tsx.Unreparse(conjunct))) {
				return true
			}
		}
		return false
	}
	first := astkit.Argument(condition, 0)
	if name != "eq" || first == nil {
		return false
	}
	reference := schemadrizzle.DrizzleColumn(first, context.Checker)
	if reference == nil {
		return false
	}
	return isUniqueColumn(reference.Table, reference.Column)
}

// whereCondition is `whereCall && unwrap(whereCall.arguments[0])`.
func whereCondition(whereCall *ast.Node) *ast.Node {
	if whereCall == nil {
		return nil
	}
	return sharedmisc.UnwrapExpression(astkit.Argument(whereCall, 0))
}

func drizzlePinsUniqueRow(context *rule.Context, whereCall *ast.Node) bool {
	condition := whereCondition(whereCall)
	return condition != nil && drizzleConditionPins(context, condition)
}

// `inArray(users.id, ids)`: the list of ids a unique column is matched against.
func drizzleIdList(context *rule.Context, whereCall *ast.Node) *ast.Node {
	condition := whereCondition(whereCall)
	if condition == nil {
		return nil
	}
	return drizzleConditionIdList(context, condition)
}

func drizzleConditionIdList(context *rule.Context, condition *ast.Node) *ast.Node {
	if !ast.IsCallExpression(condition) || !ast.IsIdentifier(callee(condition)) {
		return nil
	}
	if operatorName(context, callee(condition)) != "inArray" || len(tsx.Arguments(condition)) < 2 {
		return nil
	}
	reference := schemadrizzle.DrizzleColumn(astkit.Argument(condition, 0), context.Checker)
	if reference != nil && isUniqueColumn(reference.Table, reference.Column) {
		return astkit.Argument(condition, 1)
	}
	return nil
}
