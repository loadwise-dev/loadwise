package ormcartesian2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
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
	// The nearest project's schema decides, as `prisma generate` would.
	directory := tspath.GetDirectoryPath(tspath.NormalizeSlashes(ast.GetSourceFileOfNode(call).FileName()))
	root := schema.FindProjectRoot(context.FS(), directory)
	prismaSchema := ormprisma.LoadPrismaSchema(context.FS(), root)
	if prismaSchema == nil {
		prismaSchema = ormprisma.PrismaSchemaFor(context.FS(), access, modelName, context.Checker)
	}
	if prismaSchema != nil && prismaSchema.NativeDistinct {
		return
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
	// Without nativeDistinct the engine cannot put LIMIT in the SQL, so a page still reads every match. Only the schema
	// shows that the feature is off.
	if paged && prismaSchema != nil {
		details = confirmedDetails(evidence.UnboundedDistinctPage)
	}
	context.Report(access.Name(), prismaDistinctRuleID,
		modelName+".findMany({ distinct: ["+list+"] }) reads every matching row and removes duplicates inside Prisma's query engine, not with SQL DISTINCT, so the database still returns all duplicates. Use `groupBy({ by: ["+list+"], where })` when only those fields are selected, or a raw `SELECT DISTINCT`/`DISTINCT ON` query otherwise. Ignore this if the schema enables the nativeDistinct preview feature.",
		"", details)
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

// A page of one row is a lookup, not a list whose counts grow with the page.
func isSingleRow(take *ast.Node) bool {
	value := propertyValue(take)
	return value != nil && ast.IsNumericLiteral(value) && value.Text() == "1"
}

func checkRelationCount(access, options, take *ast.Node, context *rule.Context) {
	countProperty := relationCountProperty(options)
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
	if !isSingleRow(take) {
		details = confirmedDetails(evidence.PagedRelationCount)
	}
	context.Report(access.Name(), prismaRelationCountRuleID,
		"Paged "+modelName+".findMany() selects `_count` of "+counted+". Prisma computes it with a LEFT JOIN on a GROUP BY over the whole related table, not just this page, so cost grows with the related table instead of `take`. Fetch the page, then run `groupBy({ by: ['fk'], where: { fk: { in: pageIds } }, _count: { _all: true } })` and merge the counts by id. Ignore this if the related table stays small.",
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
	if value := propertyValue(take); value != nil && coresyntaxast.StaticFalsy(value, context.Checker) {
		// An omitted limit leaves distinct unbounded. A zero limit returns no rows.
		if !coresyntaxast.StaticNullish(value, context.Checker) {
			return
		}
		take = nil
	}
	checkDistinct(node, access, options, take != nil, context)
	if take != nil {
		checkRelationCount(access, options, take, context)
	}
}
