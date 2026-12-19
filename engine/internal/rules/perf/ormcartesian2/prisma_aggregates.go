// Port of lib/performance/orm/prisma-aggregates.ts.
package ormcartesian2

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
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

func propertyKey(property *ast.Node) (string, bool) {
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return "", false
	}
	name := property.Name()
	if ast.IsIdentifier(name) || ast.IsStringLiteral(name) {
		return name.Text(), true
	}
	return "", false
}

func optionProperty(options *ast.Node, key string) *ast.Node {
	for _, property := range options.Properties() {
		if name, ok := propertyKey(property); ok && name == key {
			return property
		}
	}
	return nil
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

// Commas inside `field(length: 10, sort: Desc)` arguments do not separate fields.
func splitTopLevel(list string) []string {
	var parts []string
	depth, start := 0, 0
	// The delimiters are ASCII and the offsets are used only to slice the same string.
	for index, character := range list {
		switch character {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, list[start:index])
				start = index + 1
			}
		}
	}
	return append(parts, list[start:])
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

func checkDistinct(call, access, options *ast.Node, context *rule.Context) {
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
	context.Report(access.Name(), prismaDistinctRuleID,
		modelName+".findMany({ distinct: ["+list+"] }) reads every matching row and removes duplicates inside Prisma's query engine, not with SQL DISTINCT, so the database still returns all duplicates. Use `groupBy({ by: ["+list+"], where })` when only those fields are selected, or a raw `SELECT DISTINCT`/`DISTINCT ON` query otherwise. Ignore this if the schema enables the nativeDistinct preview feature.",
		"", nil)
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
	for _, property := range selected.Properties() {
		if name, ok := propertyKey(property); ok && name != "" {
			relations = append(relations, name)
		}
	}
	return relations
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

func checkRelationCount(access, options *ast.Node, context *rule.Context) {
	if optionProperty(options, "take") == nil {
		return
	}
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
	context.Report(access.Name(), prismaRelationCountRuleID,
		"Paged "+modelName+".findMany() selects `_count` of "+counted+". Prisma computes it with a LEFT JOIN on a GROUP BY over the whole related table, not just this page, so cost grows with the related table instead of `take`. Fetch the page, then run `groupBy({ by: ['fk'], where: { fk: { in: pageIds } }, _count: { _all: true } })` and merge the counts by id. Ignore this if the related table stays small.",
		"", nil)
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
	checkDistinct(node, access, options, context)
	checkRelationCount(access, options, context)
}
