package ormprisma

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	schemahelpers "github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Without a generated client the declaration is unknown, so the model is looked up in the schemas
// of the packages around the file. A model name that two schemas define differently could belong to
// either, so it stays unresolved.
func schemaDefiningModel(fileSystem vfs.FS, fileName, modelName string) *model.PrismaSchema {
	declaring := jskit.NewMap[string, *model.PrismaSchema]()
	for _, root := range schemaOwnerDirectories(fileSystem, tspath.GetDirectoryPath(fileName)) {
		schema := LoadPrismaSchema(fileSystem, root)
		if schema == nil {
			continue
		}
		if table, found := schema.Models.Get(modelName); found {
			line := "undefined"
			if table.Line != nil {
				line = jskit.NumberToString(float64(*table.Line))
			}
			declaring.Set(table.File+":"+line, schema)
		}
	}
	if declaring.Len() == 1 {
		return declaring.Values()[0]
	}
	return nil
}

// The shared query rules implement PostgreSQL and MySQL semantics. Recognizing
// a schema provider for DDL does not make those query rules applicable.
func SupportsPrismaQueries(table *model.SchemaTable) bool {
	return table.Dialect == "postgres" || table.Dialect == "mysql"
}

// PrismaSchemaFor is the schema behind a model access: the one its client was generated from, else the only schema in
// the packages around the file that defines the model.
func PrismaSchemaFor(fileSystem vfs.FS, access *ast.Node, modelName string, typeChecker *checker.Checker) *model.PrismaSchema {
	if symbol := typeChecker.GetSymbolAtLocation(access.Name()); symbol != nil && len(symbol.Declarations) != 0 {
		declarationFile := ast.GetSourceFileOfNode(symbol.Declarations[0]).FileName()
		return LoadPrismaSchema(fileSystem, schemahelpers.ProjectRootOf(fileSystem, declarationFile))
	}
	return schemaDefiningModel(fileSystem, ast.GetSourceFileOfNode(access).FileName(), modelName)
}

// PrismaTableFor is prismaTableFor; extraProviders is the ReadonlySet (membership only), nil for the empty default;
// the result is nil where TypeScript returns undefined.
func PrismaTableFor(fileSystem vfs.FS, access *ast.Node, typeChecker *checker.Checker, extraProviders map[string]bool) *model.SchemaTable {
	modelName, _ := PrismaModelName(fileSystem, access.Name(), typeChecker)
	if modelName == "" {
		return nil
	}
	schema := PrismaSchemaFor(fileSystem, access, modelName, typeChecker)
	if schema == nil {
		return nil
	}
	table, found := schema.Models.Get(modelName)
	provider := ""
	if schema.Provider != nil {
		provider = *schema.Provider
	}
	if !found || !(SupportsPrismaQueries(table) || extraProviders[provider]) {
		return nil
	}
	table.Orm = model.SchemaOrmPrisma
	return table
}

func addPrismaOperator(target schemadrizzle.FieldTarget, operator string, operand *ast.Node, insensitive bool) {
	condition := schemadrizzle.ConditionTarget{
		Site: target.Site, Table: target.Table, Column: target.Column, Node: target.Node,
	}
	var extra *schemadrizzle.ConditionExtra
	switch operator {
	case "equals", "in":
		switch {
		case insensitive:
			condition.Kind = model.ConditionKindExpression
			extra = &schemadrizzle.ConditionExtra{Operator: "insensitive"}
		case operator == "in":
			condition.Kind = model.ConditionKindIn
		case schemadrizzle.IsNullLiteral(operand):
			condition.Kind = model.ConditionKindNull
		default:
			condition.Kind = model.ConditionKindEq
		}
	case "gt", "gte", "lt", "lte":
		condition.Kind = model.ConditionKindRange
	case "contains", "endsWith", "startsWith":
		condition.Kind = model.ConditionKindPattern
		if operator == "startsWith" && !insensitive {
			condition.Kind = model.ConditionKindOther
		}
		extra = &schemadrizzle.ConditionExtra{Operator: operator, Insensitive: insensitive}
	case "not", "notIn", "has", "hasSome", "hasEvery", "isEmpty", "isSet":
		condition.Kind = model.ConditionKindOther
	default:
		target.Site.Uncertain = true
		return
	}
	schemadrizzle.AddCondition(condition, extra)
}

func prismaFieldFilter(site *model.QuerySite, table *model.SchemaTable, column string, property schemadrizzle.ConditionProperty, typeChecker *checker.Checker) {
	value := property.Name()
	if ast.IsPropertyAssignment(property) {
		value = tsx.Unreparse(property.Initializer())
	}
	value = sharedmisc.UnwrapExpression(value)
	if !ast.IsObjectLiteralExpression(value) {
		condition := schemadrizzle.ConditionTarget{Site: site, Table: table, Column: column, Node: property.Name()}
		switch {
		case schemadrizzle.IsNullLiteral(value):
			condition.Kind = model.ConditionKindNull
		case schemadrizzle.IsScalarValue(value, typeChecker):
			condition.Kind = model.ConditionKindEq
		default:
			site.Uncertain = true
			return
		}
		schemadrizzle.AddCondition(condition, nil)
		return
	}
	operators := jskit.NewMap[string, *ast.Node]()
	for _, operator := range value.Properties() {
		if !ast.IsPropertyAssignment(operator) && !ast.IsShorthandPropertyAssignment(operator) {
			site.Uncertain = true
			return
		}
		name, _ := perfanalysis.PropertyName(operator)
		if name == "" {
			site.Uncertain = true
			return
		}
		operand := operator.Name()
		if ast.IsPropertyAssignment(operator) {
			operand = tsx.Unreparse(operator.Initializer())
		}
		operators.Set(name, operand)
	}
	mode, _ := operators.Get("mode")
	modeText, _ := perfanalysis.StringValue(mode)
	operators.Delete("mode")
	operators.Each(func(operator string, operand *ast.Node) {
		addPrismaOperator(schemadrizzle.FieldTarget{Site: site, Table: table, Column: column, Node: property.Name()}, operator, operand, modeText == "insensitive")
	})
}

func prismaWhere(site *model.QuerySite, table *model.SchemaTable, where *ast.Node, typeChecker *checker.Checker) {
	object := sharedmisc.UnwrapExpression(tsx.Unreparse(where))
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		site.Uncertain = true
		return
	}
	for _, property := range object.Properties() {
		name, _ := perfanalysis.PropertyName(property)
		switch {
		case name == "" || (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)):
			site.Uncertain = true
		case name == "AND":
			var value *ast.Node
			if ast.IsPropertyAssignment(property) {
				value = sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
			}
			parts := []*ast.Node{value}
			if value != nil && ast.IsArrayLiteralExpression(value) {
				parts = value.Elements()
			}
			for _, part := range parts {
				prismaWhere(site, table, part, typeChecker)
			}
		case !table.Columns.Has(name):
			// OR, NOT and relation filters can narrow the rows in ways this rule does not model.
			site.Uncertain = true
		default:
			prismaFieldFilter(site, table, name, property, typeChecker)
		}
	}
}

func prismaOrder(table *model.SchemaTable, orderBy *ast.Node) []model.QueryOrderEntry {
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(orderBy))
	entries := []*ast.Node{value}
	if ast.IsArrayLiteralExpression(value) {
		entries = make([]*ast.Node, 0, len(value.Elements()))
		for _, element := range value.Elements() {
			entries = append(entries, sharedmisc.UnwrapExpression(tsx.Unreparse(element)))
		}
	}
	order := []model.QueryOrderEntry{}
	for _, entry := range entries {
		if !ast.IsObjectLiteralExpression(entry) || len(entry.Properties()) != 1 {
			return nil
		}
		property := entry.Properties()[0]
		column, found := perfanalysis.PropertyName(property)
		if !ast.IsPropertyAssignment(property) || !found || !table.Columns.Has(column) {
			return nil
		}
		direction := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		if !ast.IsStringLiteralLike(direction) && !ast.IsObjectLiteralExpression(direction) {
			return nil
		}
		order = append(order, model.QueryOrderEntry{ColumnReference: model.ColumnReference{Table: table, Column: column}, Node: property.Name()})
	}
	return order
}

func prismaSite(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) *model.QuerySite {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	method := access.Name().Text()
	switch method {
	case "findMany", "findFirst", "findFirstOrThrow", "count", "aggregate", "updateMany", "deleteMany":
	default:
		return nil
	}
	table := PrismaTableFor(fileSystem, access, typeChecker, nil)
	if table == nil {
		return nil
	}
	site := schemadrizzle.NewSite(model.SchemaOrmPrisma, access.Name())
	site.Table = table
	site.Limited = method == "findFirst" || method == "findFirstOrThrow"
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return site
	}
	options := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
	if options == nil || coresyntaxast.IsUnshadowedGlobal(options, "undefined", typeChecker) {
		return site
	}
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	for _, property := range options.Properties() {
		name, _ := perfanalysis.PropertyName(property)
		if name == "" || !ast.IsPropertyAssignment(property) {
			site.Uncertain = true
			continue
		}
		switch name {
		case "where":
			prismaWhere(site, table, property.Initializer(), typeChecker)
		case "orderBy":
			order := prismaOrder(table, property.Initializer())
			site.Order = model.QueryOrder{Seen: true, Unreadable: order == nil, Entries: order}
		case "take":
			site.Limited = true
		}
	}
	return site
}
