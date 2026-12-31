package indexrules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// jsUndefinedText is how a TypeScript template literal spells an undefined value.
const jsUndefinedText = "undefined"

var (
	indexNameInPattern    = jsre.MustCompile(`INDEX CONCURRENTLY "([^"]+)"`, "")
	indexSuffixPattern    = jsre.MustCompile(`"([a-z0-9_]+)_idx" ON `, "")
	indexKeyListPattern   = jsre.MustCompile(` \(([^()]*)\);$`, "")
	castSuffixPattern     = jsre.MustCompile(`::(\w+)$`, "")
	functionPrefixPattern = jsre.MustCompile(`^(\w+)\(`, "")
)

// The same statement shape as fixFor's DDL, renamed and switched to the given method and key.
// suffix is nil and method is "" when undefined.
func variantSql(info *perfmisc.TableInfo, column string, suffix *string, method string, key func(list string) string) string {
	sql := schema.FixFor(info.Table, []string{column}, model.SchemaOrmSQL).SQL
	suffixText := jsUndefinedText
	if suffix != nil {
		suffixText = *suffix
	}
	ending := "_" + suffixText + "_idx"
	renamed := indexSuffixPattern.Replace(sql, func(match *jsre.Match) string {
		base, _ := match.Group(1)
		return `"` + jskit.Slice(base, 0, schema.MaxIdentifierLength-jskit.Length(ending)) + ending + `" ON `
	})
	return indexKeyListPattern.Replace(renamed, func(match *jsre.Match) string {
		list, _ := match.Group(1)
		using := ""
		if method != "" {
			using = " USING " + method
		}
		return using + " (" + key(list) + ");"
	})
}

// indexNameIn is the index name of the DDL; it is only ever printed, so an absent name reads as TypeScript's
// `undefined`.
func indexNameIn(sql string) string {
	match := indexNameInPattern.Exec(sql)
	if match == nil {
		return jsUndefinedText
	}
	name, _ := match.Group(1)
	return name
}

func trigramFix(currentDirectory string, info *perfmisc.TableInfo, column string, orm model.SchemaOrm) perfmisc.IndexFixText {
	table := info.Table
	sql := variantSql(info, column, stringPointer("trgm"), "gin", func(list string) string { return list + " gin_trgm_ops" })
	name := indexNameIn(sql)
	where := perfmisc.PlaceIn(currentDirectory, table)
	var snippet *[2]string
	switch orm {
	case model.SchemaOrmPrisma:
		snippet = &[2]string{
			"@@index([" + column + `(ops: raw("gin_trgm_ops"))], type: Gin, map: "` + name + `")`,
			"to model `" + table.Name + "` (" + where + ")",
		}
	case model.SchemaOrmDrizzle:
		snippet = &[2]string{
			"index('" + name + "').using('gin', table." + column + ".op('gin_trgm_ops'))",
			"to the indexes of table `" + table.Name + "` (" + where + ")",
		}
	case model.SchemaOrmSequelize:
		snippet = &[2]string{
			"{ name: '" + name + "', fields: [{ name: '" + column + "', operator: 'gin_trgm_ops' }], using: 'gin' }",
			"to the `indexes` of model `" + table.Name + "` (" + where + ")",
		}
	}
	// TypeORM decorators cannot name an operator class, so the index belongs in a migration.
	if snippet == nil {
		return perfmisc.IndexFixText{Suggestion: sql, Text: "Add a trigram index in a migration: `" + sql + "`"}
	}
	return perfmisc.IndexFixText{
		Suggestion: snippet[0],
		Text:       "Add a trigram index: `" + snippet[0] + "` " + snippet[1] + "; on a live database build it with `" + sql + "`",
	}
}

func stringPointer(value string) *string {
	return &value
}

var prismaPatterns = map[string]string{
	"contains":   "'%...%'",
	"endsWith":   "'%...'",
	"startsWith": "'...%'",
}

func patternSubject(condition model.QueryCondition, orm model.SchemaOrm) string {
	operator, insensitive := condition.Operator, condition.Insensitive
	if pattern, known := prismaPatterns[operator]; orm == model.SchemaOrmPrisma && operator != "" && known {
		mode := ""
		if insensitive {
			mode = " with `mode: 'insensitive'`"
		}
		keyword := "LIKE"
		if insensitive {
			keyword = "ILIKE"
		}
		return "`" + operator + "`" + mode + " compiles to `" + keyword + " " + pattern + "`"
	}
	operatorText := operator
	if operatorText == "" {
		operatorText = jsUndefinedText
	}
	leading := "%"
	if condition.Expression == "_" {
		leading = "_"
	}
	return "`" + operatorText + "` with a leading `" + leading + "`"
}

// proveDefeatedIndex confirms a filter on a column the schema indexes: its author expected an indexed lookup, so
// this is not a guess about an unindexed column of a table that may stay small.
func proveDefeatedIndex(details *rule.Object, info *perfmisc.TableInfo, condition model.QueryCondition, ruleID string, context *rule.Context) {
	if info.Dialect != "postgres" || info.Table.Modelless || schema.Coverage(info.Table, condition.Column) != schema.IndexCoverageLeading ||
		requestnode.IsToolingSource(context, ast.GetSourceFileOfNode(condition.Node)) ||
		hasCaseBlindAccess(info, condition) {
		return
	}
	details.Set("confidence", "confirmed").Set("confidenceReason", evidence.ShownWhenConfirmed[ruleID])
}

// hasCaseBlindAccess reports a citext column, or an index over an expression or part of the column, which may already
// serve the match in a way the declared index does not show.
func hasCaseBlindAccess(info *perfmisc.TableInfo, condition model.QueryCondition) bool {
	if column, _ := info.Table.Columns.Get(condition.Column); column != nil &&
		(strings.EqualFold(column.NativeType, "citext") || strings.EqualFold(column.Type, "citext")) {
		return true
	}
	// Only expression keys count: a partial or other plain-column index cannot serve a case-blind or wildcard match.
	for _, name := range perfmisc.LowerNames(info.Table, condition.Column).Values() {
		if info.Migration != nil && info.Migration.ExpressionColumns.Has(name) {
			return true
		}
		if slices.ContainsFunc(info.Table.Indexes, func(index model.SchemaIndex) bool {
			return slices.ContainsFunc(index.Keys, func(key model.SchemaIndexKey) bool {
				return strings.Contains(strings.ToLower(key.Expression), name)
			})
		}) {
			return true
		}
	}
	return false
}

func ReportPattern(site *model.QuerySite, info *perfmisc.TableInfo, condition model.QueryCondition, context *rule.Context) {
	table := info.Table
	label := "`" + table.Name + "." + condition.Column + "`"
	var message string
	suggestion := ""
	if info.Dialect == "mongo" {
		message = "This regular expression on " + label + " is unanchored or case-insensitive, so an index cannot narrow it and " +
			"MongoDB examines every document (or every key of an index on the field). Anchor it with `^` and keep it " +
			"case-sensitive, or match a lower-cased copy of the field that is indexed." +
			perfmisc.SizeCaveat(info)
	} else {
		fix := trigramFix(context.Scan.CurrentDirectory, info, condition.Column, site.Orm)
		suggestion = fix.Suggestion
		alternative := ""
		if site.Orm == model.SchemaOrmPrisma && !condition.Insensitive && condition.Operator == "contains" {
			alternative = ", or use `startsWith`"
		}
		// Without a model the rules cannot see the table's indexes, so the claim is conditional.
		consequence := ""
		if table.Modelless {
			consequence = ", so this scans the table unless a trigram index exists"
		}
		message = patternSubject(condition, site.Orm) + ", which a btree index on " + label + " cannot serve" + consequence + ". " +
			fix.Text + " (requires `pg_trgm`)" + alternative + "." + perfmisc.SizeCaveat(info)
	}
	contextualReason, _ := perfmisc.ContextFor(context.FS(), info, condition.Node)
	details := rule.NewObject().SetIf(suggestion != "", "suggestion", suggestion)
	setRelated(context.Scan.CurrentDirectory, details, table)
	proveDefeatedIndex(details, info, condition, "index-unusable-pattern", context)
	context.Report(condition.Node, "index-unusable-pattern", message, contextualReason, details)
}

// The readers build `fn(column, ...)` or `column::type`, so the column starts right after the opening
// parenthesis or at the start. Replacing it by position keeps a function name that contains the
// column name intact (`date(date)`). fn is nil when undefined.
func withColumn(expression string, fn *string, dbName string, replacement string) string {
	start := 0
	if fn != nil {
		start = jskit.Length(*fn) + 1
	}
	return jskit.Slice(expression, 0, start) + replacement + jskit.SliceFrom(expression, start+jskit.Length(dbName))
}

// expressionPartsResult is the object expressionParts returns; Suffix is nil when undefined.
type expressionPartsResult struct {
	Suffix   *string
	SqlKey   func(list string) string
	Template string
}

// `lower(email)` or `created_at::date` -> the index key, the SQL key list and the drizzle sql tagged
// template.
func expressionParts(info *perfmisc.TableInfo, column string, expression string) expressionPartsResult {
	dbName := column
	if schemaColumn, _ := info.Table.Columns.Get(column); schemaColumn != nil {
		dbName = schemaColumn.DbName
	}
	var cast, fn *string
	if match := castSuffixPattern.Exec(expression); match != nil {
		value, _ := match.Group(1)
		cast = &value
	}
	if match := functionPrefixPattern.Exec(expression); match != nil {
		value, _ := match.Group(1)
		fn = &value
	}
	sqlKey := func(list string) string {
		if cast != nil {
			return "(" + list + "::" + *cast + ")"
		}
		return withColumn(expression, fn, dbName, list)
	}
	template := withColumn(expression, fn, dbName, "${table."+column+"}")
	suffix := fn
	if cast != nil {
		suffix = cast
	}
	return expressionPartsResult{Suffix: suffix, SqlKey: sqlKey, Template: template}
}

// expressionFix: Suggestion is "" when undefined.
func expressionFix(currentDirectory string, info *perfmisc.TableInfo, column string, expression string, orm model.SchemaOrm) perfmisc.IndexFixText {
	table := info.Table
	parts := expressionParts(info, column, expression)
	sql := variantSql(info, column, parts.Suffix, "", parts.SqlKey)
	if orm != model.SchemaOrmDrizzle {
		return perfmisc.IndexFixText{Text: "Create `" + sql + "`"}
	}
	name := indexNameIn(sql)
	suggestion := "index('" + name + "').on(sql`" + parts.Template + "`)"
	return perfmisc.IndexFixText{
		Suggestion: suggestion,
		Text: "Add `" + suggestion + "` to the indexes of table `" + table.Name + "` (" + perfmisc.PlaceIn(currentDirectory, table) + "); " +
			"on a live database build it with `" + sql + "`",
	}
}

func ReportExpression(site *model.QuerySite, info *perfmisc.TableInfo, condition model.QueryCondition, context *rule.Context) {
	table := info.Table
	label := "`" + table.Name + "." + condition.Column + "`"
	var message string
	suggestion := ""
	if condition.Operator == "insensitive" {
		if perfmisc.HasPatternIndex(info, condition.Column) {
			return
		}
		fix := trigramFix(context.Scan.CurrentDirectory, info, condition.Column, site.Orm)
		suggestion = fix.Suggestion
		message = "`mode: 'insensitive'` compiles to `ILIKE`, which a btree index on " + label + " cannot serve. " + fix.Text + " " +
			"(requires `pg_trgm`), or store the value lower-cased and match it with `equals`."
	} else {
		expression := condition.Expression
		if expression == "" || perfmisc.HasExpressionIndex(info, probeOf(condition)) {
			return
		}
		fix := expressionFix(context.Scan.CurrentDirectory, info, condition.Column, expression, site.Orm)
		suggestion = fix.Suggestion
		effect := "keeps PostgreSQL from using a plain index on " + label
		if schema.Coverage(table, condition.Column) == schema.IndexCoverageLeading {
			effect = "hides the index on " + label
		}
		consequence := ""
		if table.Modelless {
			consequence = ", so this scans the table unless an expression index exists"
		}
		message = "`" + condition.Expression + "` " + effect + consequence + ". " + fix.Text + ", or store a normalized column."
	}
	contextualReason, _ := perfmisc.ContextFor(context.FS(), info, condition.Node)
	details := rule.NewObject().SetIf(suggestion != "", "suggestion", suggestion)
	setRelated(context.Scan.CurrentDirectory, details, table)
	proveDefeatedIndex(details, info, condition, "index-unusable-expression", context)
	context.Report(condition.Node, "index-unusable-expression", message+perfmisc.SizeCaveat(info), contextualReason, details)
}
