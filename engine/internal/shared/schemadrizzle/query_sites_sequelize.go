// Port of lib/performance/schema/query-sites-sequelize.ts.
package schemadrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var sequelizeReads = map[string]bool{"findAll": true, "findOne": true, "findAndCountAll": true, "count": true}
var sequelizeOperators = map[string]model.ConditionKind{
	"eq":       model.ConditionKindEq,
	"is":       model.ConditionKindNull,
	"in":       model.ConditionKindIn,
	"gt":       model.ConditionKindRange,
	"gte":      model.ConditionKindRange,
	"lt":       model.ConditionKindRange,
	"lte":      model.ConditionKindRange,
	"between":  model.ConditionKindRange,
	"ne":       model.ConditionKindOther,
	"not":      model.ConditionKindOther,
	"notIn":    model.ConditionKindOther,
	"contains": model.ConditionKindOther,
	"overlap":  model.ConditionKindOther,
}

// sequelizeOperator: `[Op.gte]` -> 'gte'; false when undefined.
func sequelizeOperator(property *ast.Node, typeChecker *checker.Checker) (string, bool) {
	name := property.Name()
	if name == nil || !ast.IsComputedPropertyName(name) {
		return "", false
	}
	expression := sharedmisc.UnwrapExpression(name.Expression())
	if !ast.IsPropertyAccessExpression(expression) ||
		!declaredInPackage(expression.Expression(), typeChecker, []string{"sequelize", "@sequelize/core"}) {
		return "", false
	}
	return expression.Name().Text(), true
}

func sequelizeValue(site *model.QuerySite, table *model.SchemaTable, column string, property ConditionProperty, typeChecker *checker.Checker) {
	var node *ast.Node
	if ast.IsShorthandPropertyAssignment(property) {
		node = property.Name()
	} else {
		node = property.Initializer()
	}
	value := sharedmisc.UnwrapExpression(node)
	if IsNullLiteral(value) {
		AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindNull, Node: property.Name()}, nil)
		return
	}
	if ast.IsArrayLiteralExpression(value) {
		AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindIn, Node: property.Name()}, nil)
		return
	}
	if !ast.IsObjectLiteralExpression(value) {
		if IsScalarValue(value, typeChecker) {
			AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindEq, Node: property.Name()}, nil)
		} else {
			site.Uncertain = true
		}
		return
	}
	for _, operator := range value.Properties() {
		name, hasName := "", false
		if ast.IsPropertyAssignment(operator) {
			name, hasName = sequelizeOperator(operator, typeChecker)
		}
		if !hasName || name == "" || !ast.IsPropertyAssignment(operator) {
			site.Uncertain = true
		} else if name == "like" || name == "iLike" {
			wildcard, known := leadingWildcard(operator.Initializer())
			if !known {
				site.Uncertain = true
			} else if wildcard {
				AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindPattern, Node: property.Name()},
					&ConditionExtra{Operator: name, Insensitive: name == "iLike"})
			} else {
				AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindOther, Node: property.Name()}, nil)
			}
		} else if declared, ok := sequelizeOperators[name]; ok {
			kind := declared
			if name == "eq" && IsNullLiteral(operator.Initializer()) {
				kind = model.ConditionKindNull
			}
			AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: kind, Node: property.Name()}, nil)
		} else {
			site.Uncertain = true
		}
	}
}

func sequelizeWhere(site *model.QuerySite, table *model.SchemaTable, where *ast.Node, typeChecker *checker.Checker) {
	object := sharedmisc.UnwrapExpression(where)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		site.Uncertain = true
		return
	}
	for _, property := range object.Properties() {
		column, _ := perfanalysis.PropertyName(property)
		if column == "" || (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)) {
			// `[Op.or]`, `[Op.and]` and spreads.
			site.Uncertain = true
		} else if !table.Columns.Has(column) {
			site.Uncertain = true
		} else {
			sequelizeValue(site, table, column, property, typeChecker)
		}
	}
}

// sequelizeOrder: `[['createdAt', 'DESC']]` or `['createdAt']`; false where TypeScript returns null.
func sequelizeOrder(table *model.SchemaTable, order *ast.Node) ([]model.QueryOrderEntry, bool) {
	list := sharedmisc.UnwrapExpression(order)
	if !ast.IsArrayLiteralExpression(list) {
		return nil, false
	}
	columns := []model.QueryOrderEntry{}
	for _, element := range list.Elements() {
		item := sharedmisc.UnwrapExpression(element)
		first := item
		if ast.IsArrayLiteralExpression(item) && len(item.Elements()) <= 2 {
			first = argumentAt(item.Elements(), 0)
		}
		if first == nil {
			return nil, false
		}
		column, ok := perfanalysis.StringValue(first)
		if !ok || column == "" || !table.Columns.Has(column) {
			return nil, false
		}
		columns = append(columns, model.QueryOrderEntry{ColumnReference: model.ColumnReference{Table: table, Column: column}, Node: element})
	}
	return columns, true
}

func SequelizeSite(call *ast.Node, checker *checker.Checker) *model.QuerySite {
	access := call.Expression()
	if !ast.IsPropertyAccessExpression(access) || !sequelizeReads[access.Name().Text()] {
		return nil
	}
	if !declaredInPackage(access, checker, []string{"sequelize", "sequelize-typescript", "@sequelize/core"}) {
		return nil
	}
	table := SequelizeTableOf(access.Expression(), checker)
	if table == nil {
		return nil
	}
	site := NewSite(model.SchemaOrmSequelize, access.Name())
	site.Limited = access.Name().Text() == "findOne"
	options := sharedmisc.UnwrapExpression(argumentAt(tsx.Arguments(call), 0))
	if options == nil {
		return site
	}
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	for _, property := range options.Properties() {
		name, _ := perfanalysis.PropertyName(property)
		if name == "" || !ast.IsPropertyAssignment(property) {
			site.Uncertain = true
		} else if name == "where" {
			sequelizeWhere(site, table, property.Initializer(), checker)
		} else if name == "order" {
			entries, ok := sequelizeOrder(table, property.Initializer())
			site.Order = model.QueryOrder{Seen: true, Unreadable: !ok, Entries: entries}
		} else if name == "limit" {
			site.Limited = true
		} else if name == "include" {
			site.Joins = intPointer(1)
		}
	}
	return site
}
