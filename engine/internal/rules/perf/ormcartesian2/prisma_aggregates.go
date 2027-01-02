package ormcartesian2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	prismaDistinctRuleID      = "prisma-distinct-in-memory"
	prismaRelationCountRuleID = "prisma-relation-count-in-list"
)

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/prisma-aggregates#check", Unit: "R-perf-orm-cartesian-2",
		Rules: []string{prismaDistinctRuleID, prismaRelationCountRuleID}, Node: PrismaAggregatesCheck,
	})
}

func optionProperty(options *ast.Node, key string) *ast.Node {
	property, _ := coresyntaxast.EffectiveProperty(options, key, nil, 0)
	return property
}

func propertyValue(property *ast.Node) *ast.Node {
	if property == nil || !ast.IsPropertyAssignment(property) {
		return nil
	}
	return ast.SkipOuterExpressions(tsx.Unreparse(property.Initializer()), ast.OEKAll)
}

// `distinct: 'a'` or `distinct: ['a', 'b']`; anything computed is not understood.
func distinctFields(property *ast.Node) []string {
	value := propertyValue(property)
	if value == nil {
		return nil
	}
	elements := []*ast.Node{value}
	if ast.IsArrayLiteralExpression(value) {
		elements = value.Elements()
	}
	var literals []string
	for _, element := range elements {
		element = tsx.Unreparse(element)
		if !ast.IsStringLiteralLike(element) {
			return nil
		}
		literals = append(literals, element.Text())
	}
	return literals
}

func primaryKeyOf(prismaSchema *model.PrismaSchema, modelName string) []string {
	if prismaSchema == nil {
		return nil
	}
	table, ok := prismaSchema.Models.Get(modelName)
	if !ok {
		return nil
	}
	for _, index := range table.Indexes {
		if !index.Primary {
			continue
		}
		keys := make([]string, len(index.Keys))
		for position, key := range index.Keys {
			if key.Column == "" {
				return nil
			}
			keys[position] = key.Column
		}
		return keys
	}
	return nil
}

func checkDistinct(call, access, options *ast.Node, paged bool, context *rule.Context) {
	fields := distinctFields(optionProperty(options, "distinct"))
	if fields == nil {
		return
	}
	modelName, _ := ormprisma.PrismaModelName(context.FS(), access.Name(), context.Checker)
	if modelName == "" {
		return
	}
	// A shared generated client may enable nativeDistinct even when the
	// calling package's own schema does not.
	directory := tspath.GetDirectoryPath(tspath.NormalizeSlashes(ast.GetSourceFileOfNode(call).FileName()))
	root := schema.FindProjectRoot(context.FS(), directory)
	prismaSchema := ormprisma.LoadPrismaSchema(context.FS(), root)
	if prismaSchema != nil && prismaSchema.NativeDistinct {
		return
	}
	clientSchema := ormprisma.PrismaSchemaFor(context.FS(), access, modelName, context.Checker)
	if clientSchema != nil && clientSchema.NativeDistinct {
		return
	}
	if prismaSchema == nil {
		prismaSchema = clientSchema
	}
	primaryKey := primaryKeyOf(prismaSchema, modelName)
	// Rows already differ on the resolved primary key (or conventional `id` when schema is absent).
	if len(primaryKey) == 0 {
		primaryKey = []string{"id"}
	}
	if !slices.ContainsFunc(primaryKey, func(key string) bool { return !slices.Contains(fields, key) }) {
		return
	}
	list := strings.Join(fields, ", ")
	var details *rule.Object
	// Only a schema can establish that nativeDistinct is off. A page still reads every match.
	if prismaSchema != nil && (paged || len(tsx.Arguments(call)) == 1 &&
		wholeColumnDistinct(options, prismaSchema, modelName, fields) && ormprisma.ConsumesPrismaQuery(call, context.Checker)) {
		details = confirmedDetails(evidence.UnboundedDistinctPage)
	}
	context.Report(access.Name(), prismaDistinctRuleID,
		modelName+".findMany({ distinct: ["+list+"] }) reads every matching row and removes duplicates inside Prisma's query engine, not with SQL DISTINCT, so the database still returns all duplicates. Use `groupBy` or `SELECT DISTINCT` only when selecting exactly the distinct fields. For extra fields, preserve which row wins per key and apply pagination after deduplication. Ignore this if the schema enables the nativeDistinct preview feature.",
		"", details)
}

// A query selecting just the distinct field across the entire table can move
// deduplication into SQL without deciding which other values to keep.
func wholeColumnDistinct(options *ast.Node, prismaSchema *model.PrismaSchema, modelName string, fields []string) bool {
	if len(fields) != 1 || len(options.Properties()) != 2 {
		return false
	}
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
	}
	selected := propertyValue(optionProperty(options, "select"))
	if selected == nil || !ast.IsObjectLiteralExpression(selected) || len(selected.Properties()) != 1 {
		return false
	}
	field := fields[0]
	selection := optionProperty(selected, field)
	if enabled := propertyValue(selection); selection != selected.Properties()[0] || enabled == nil || enabled.Kind != ast.KindTrueKeyword {
		return false
	}
	table, ok := prismaSchema.Models.Get(modelName)
	if !ok || !ormprisma.SupportsPrismaQueries(table) || (table.Complete != nil && !*table.Complete) {
		return false
	}
	column, ok := table.Columns.Get(field)
	if !ok || column.Array || (column.Type != "String" && column.Type != "enum") {
		return false
	}
	for _, index := range table.Indexes {
		if (index.Primary || index.Unique) && len(index.Keys) == 1 && index.Keys[0].Column == field {
			return false
		}
	}
	return true
}

// Relation names listed in `_count: { select: { rel: true } }`; nil for `_count: true` (every relation).
func countedRelations(countProperty *ast.Node) []string {
	value := propertyValue(countProperty)
	if value != nil && value.Kind == ast.KindTrueKeyword {
		return nil
	}
	relations := []string{}
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return relations
	}
	selected := propertyValue(optionProperty(value, "select"))
	if selected == nil || !ast.IsObjectLiteralExpression(selected) {
		return relations
	}
	relations, _ = collectCountedRelations(selected, make(map[string]bool), relations)
	slices.Reverse(relations)
	return relations
}

// Walk right to left once, including literal spreads. An unknown key can replace
// any earlier selection, even in the containing object.
func collectCountedRelations(selected *ast.Node, seen map[string]bool, relations []string) ([]string, bool) {
	for _, property := range slices.Backward(selected.Properties()) {
		if ast.IsSpreadAssignment(property) {
			spread := ast.SkipOuterExpressions(tsx.Unreparse(property.Expression()), ast.OEKAll)
			if !ast.IsObjectLiteralExpression(spread) {
				return relations, false
			}
			var complete bool
			relations, complete = collectCountedRelations(spread, seen, relations)
			if !complete {
				return relations, false
			}
			continue
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known {
			return relations, false
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if enabled := propertyValue(property); enabled != nil && (enabled.Kind == ast.KindTrueKeyword || ast.IsObjectLiteralExpression(enabled)) {
			relations = append(relations, name)
		}
	}
	return relations, true
}

func relationCountProperty(options *ast.Node) *ast.Node {
	for _, key := range []string{"select", "include"} {
		value := propertyValue(optionProperty(options, key))
		if value != nil && ast.IsObjectLiteralExpression(value) {
			if property := optionProperty(value, "_count"); property != nil {
				return property
			}
		}
	}
	return nil
}

func confirmedDetails(reason string) *rule.Object {
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", reason)
}

func takeValue(take *ast.Node, context *rule.Context) *ast.Node {
	value := propertyValue(take)
	if take != nil && ast.IsShorthandPropertyAssignment(take) {
		value = take.Name()
	}
	const maxAliasHops = 3
	for hop := 0; hop < maxAliasHops && value != nil && ast.IsIdentifier(value); hop++ {
		initial := sharedmisc.ConstInitializer(value, context.Checker)
		if initial == nil {
			break
		}
		value = initial
	}
	return value
}

// A page of one row is a lookup in either pagination direction.
func singleRowPage(pageSize *ast.Node) bool {
	if pageSize == nil {
		return false
	}
	value := ast.SkipOuterExpressions(pageSize, ast.OEKAll)
	if ast.IsPrefixUnaryExpression(value) {
		unary := value.AsPrefixUnaryExpression()
		if unary.Operator == ast.KindMinusToken || unary.Operator == ast.KindPlusToken {
			value = unary.Operand
		}
	}
	size, known := collectionanalysis.SmallLiteralValue(value)
	return known && size == 1
}

// A compound key bounds the parent page even when take is large. Require
// non-null literal equality on every component: undefined may omit a filter,
// and a nullable unique key may admit many rows containing null.
func matchesCompoundKey(access, options *ast.Node, modelName string, context *rule.Context) bool {
	where := propertyValue(optionProperty(options, "where"))
	if where == nil || !ast.IsObjectLiteralExpression(where) {
		return false
	}
	properties := where.Properties()
	if len(properties) == 0 || (len(properties) == 1 && !ast.IsSpreadAssignment(properties[0])) {
		return false
	}
	client := ormprisma.PrismaSchemaFor(context.FS(), access, modelName, context.Checker)
	if client == nil {
		return false
	}
	table, found := client.Models.Get(modelName)
	if !found || (table.Complete != nil && !*table.Complete) {
		return false
	}
	for _, index := range table.Indexes {
		if !(index.Primary || index.Unique) || len(index.Keys) < 2 || index.Predicate != "" || index.Unenforced {
			continue
		}
		if !slices.ContainsFunc(index.Keys, func(key model.SchemaIndexKey) bool {
			return key.Expression != "" || !table.Columns.Has(key.Column) || !literalKeyEquality(where, key.Column)
		}) {
			return true
		}
	}
	return false
}

func literalKeyEquality(where *ast.Node, column string) bool {
	value := propertyValue(optionProperty(where, column))
	if value != nil && ast.IsObjectLiteralExpression(value) && len(value.Properties()) == 1 {
		value = propertyValue(optionProperty(value, "equals"))
	}
	return value != nil && (ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) ||
		value.Kind == ast.KindBigIntLiteral || value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword)
}

func checkRelationCount(access, options, pageSize *ast.Node, context *rule.Context) {
	countProperty := relationCountProperty(options)
	if countProperty == nil {
		countProperty = namedRelationCountProperty(options, context)
	}
	if countProperty == nil {
		return
	}
	relations := countedRelations(countProperty)
	if relations != nil && len(relations) == 0 {
		return
	}
	modelName, _ := ormprisma.PrismaModelName(context.FS(), access.Name(), context.Checker)
	if modelName == "" {
		return
	}
	counted := "every relation"
	if relations != nil {
		label := "relation"
		if len(relations) > 1 {
			label += "s"
		}
		counted = label + " " + strings.Join(relations, ", ")
	}
	var details *rule.Object
	if !singleRowPage(pageSize) && !matchesCompoundKey(access, options, modelName, context) {
		details = confirmedDetails(evidence.PagedRelationCount)
	}
	context.Report(access.Name(), prismaRelationCountRuleID,
		"Paged "+modelName+".findMany() selects `_count` for "+counted+". Check the generated SQL and execution plan before rewriting. "+
			"If counting rows for parents outside the page is costly, try fetching the page first and using `groupBy` on the foreign key for those page IDs. "+
			"Preserve each relation's filters, use zero for missing groups and keep both reads on the same snapshot.",
		"", details)
}

func PrismaAggregatesCheck(context *rule.Context, node *ast.Node) {
	access := tsx.Unreparse(node.Expression())
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "findMany" {
		return
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return
	}
	options := ast.SkipOuterExpressions(tsx.Unreparse(arguments[0]), ast.OEKAll)
	if !ast.IsObjectLiteralExpression(options) {
		return
	}
	take := optionProperty(options, "take")
	pageSize := takeValue(take, context)
	if pageSize != nil && coresyntaxast.StaticFalsy(pageSize, context.Checker) {
		// An omitted limit leaves distinct unbounded. A zero limit returns no rows.
		if !coresyntaxast.StaticNullish(pageSize, context.Checker) {
			return
		}
		take = nil
	}
	checkDistinct(node, access, options, take != nil, context)
	if take != nil {
		checkRelationCount(access, options, pageSize, context)
	}
}
