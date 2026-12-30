package indexrules

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ForeignKeyFindingResult is the TypeScript interface ForeignKeyFinding (renamed: the function below owns that name).
// ContextualReason is nil when undefined.
type ForeignKeyFindingResult struct {
	Message          string
	Suggestion       string
	ContextualReason *string
}

// PostgreSQL checks all referencing columns for equality. A full B-tree
// prefix can serve that lookup in any order, even if it starts with a later field.
func coversCompositeForeignKey(info *perfmisc.TableInfo, columns []string) bool {
	if len(columns) < 2 {
		return false
	}
	for _, candidate := range orderableIndexes(info) {
		if candidate.index.Predicate != "" || len(candidate.keys) < len(columns) {
			continue
		}
		prefix := candidate.keys[:len(columns)]
		covered := true
		for _, column := range columns {
			if !info.Table.Columns.Has(column) || !slices.ContainsFunc(prefix, perfmisc.LowerNames(info.Table, column).Has) {
				covered = false
				break
			}
		}
		if covered {
			return true
		}
	}
	return false
}

// PostgreSQL does not index the referencing side of a foreign key, unlike MySQL's InnoDB.
// Returns nil when the TypeScript returns undefined. orm is "" when undefined.
// The leading context is not in the TypeScript signature: describe reads the scan's current snapshot and the file
// system through it (perfmisc.Describe, perfmisc.ContextForFile).
func ForeignKeyFinding(context *rule.Context, table *model.SchemaTable, columnName string, orm model.SchemaOrm) *ForeignKeyFindingResult {
	column, _ := table.Columns.Get(columnName)
	target := ""
	if column != nil && column.ForeignKey != nil {
		target = column.ForeignKey.Table
	}
	if target == "" {
		return nil
	}
	if column.ForeignKey.Position != nil && *column.ForeignKey.Position > 0 {
		return nil
	}
	if table.Complete != nil && !*table.Complete {
		return nil
	}
	info := perfmisc.Describe(context, table)
	if info.Dialect != "postgres" || perfmisc.IsCovering(info, perfmisc.IndexProbe{Column: columnName, Kind: model.ConditionKindEq}) ||
		coversCompositeForeignKey(info, column.ForeignKey.CompositeColumns) {
		return nil
	}
	label := "`" + table.Name + "." + columnName + "`"
	partial := perfmisc.NonLeadingIndex(info.Table, columnName)
	var observation string
	if partial != nil {
		observation = label + " references `" + target + "` but is only the " + perfmisc.Ordinal(partial.Position+1) +
			" column of " + perfmisc.IndexLabel(indexSummaryOf(partial.Index))
	} else {
		observation = label + " references `" + target + "` and no index starts with it"
	}
	consequence := "so deleting or updating a `" + target + "` row scans `" + table.DbName + "` to check the reference, " +
		"and joins from `" + target + "` cannot use an index"
	fix := perfmisc.IndexFixIn(context.Scan.CurrentDirectory, info, []string{columnName}, orm)
	caveat := " PostgreSQL does not create this index for a foreign key automatically."
	file := column.File
	if file == "" {
		file = table.File
	}
	var contextualReason *string
	if file != "" {
		reason, found := perfmisc.ContextForFile(context.FS(), info, file, "Schema")
		if found {
			contextualReason = &reason
		}
	}
	return &ForeignKeyFindingResult{
		Message:          observation + ", " + consequence + ". " + fix.Text + caveat + perfmisc.SizeCaveat(info),
		Suggestion:       fix.Suggestion,
		ContextualReason: contextualReason,
	}
}

// indexSummaryOf is a SchemaIndex read as the IndexSummary the label logic takes (TypeScript passes the index itself).
func indexSummaryOf(index *model.SchemaIndex) perfmisc.IndexSummary {
	keys := make([]perfmisc.IndexSummaryKey, 0, len(index.Keys))
	for _, key := range index.Keys {
		keys = append(keys, perfmisc.IndexSummaryKey{Column: key.Column})
	}
	return perfmisc.IndexSummary{
		Name:      index.Name,
		Keys:      keys,
		Unique:    index.Unique,
		Primary:   index.Primary,
		Predicate: index.Predicate,
	}
}

func reportForeignKey(context *rule.Context, node *ast.Node, table *model.SchemaTable, columnName string) {
	finding := ForeignKeyFinding(context, table, columnName, table.Orm)
	if finding == nil {
		return
	}
	contextualReason := ""
	if finding.ContextualReason != nil {
		contextualReason = *finding.ContextualReason
	}
	context.Report(node, "index-missing-foreign-key", finding.Message, contextualReason,
		rule.NewObject().Set("suggestion", finding.Suggestion))
}

var drizzleTableBuilders = map[string]bool{"pgTable": true, "table": true}

// Drizzle table definitions and Sequelize init/define calls carry references on the column itself.
func CheckColumnForeignKeys(call *ast.Node, context *rule.Context) {
	builder, found := perfanalysis.CalleeName(call)
	if !found {
		return
	}
	drizzle := drizzleTableBuilders[builder]
	if !drizzle && builder != "init" && builder != "define" {
		return
	}
	var table *model.SchemaTable
	if drizzle {
		table = schemadrizzle.DrizzleTableFromCall(call, context.Checker)
	} else {
		table = schemadrizzle.SequelizeDefinition(call, context.Checker)
	}
	attributesIndex := 1
	if builder == "init" {
		attributesIndex = 0
	}
	var columns *ast.Node
	if arguments := tsx.Arguments(call); attributesIndex < len(arguments) {
		columns = ast.SkipOuterExpressions(tsx.Unreparse(arguments[attributesIndex]), ast.OEKAll)
	}
	if drizzle {
		columns = schemadrizzle.DrizzleColumnsObject(columns)
	}
	if table == nil || columns == nil || !ast.IsObjectLiteralExpression(columns) {
		return
	}
	for _, property := range columns.Properties() {
		name, named := perfanalysis.PropertyName(property)
		if !named || name == "" || property.Name() == nil {
			continue
		}
		if column, _ := table.Columns.Get(name); column != nil && column.ForeignKey != nil {
			reportForeignKey(context, property.Name(), table, name)
		}
	}
}

// The column whose foreign key a property declares with an explicit column name.
func explicitForeignKeyColumn(table *model.SchemaTable, property string) *model.SchemaColumn {
	for _, candidate := range table.Columns.Values() {
		if candidate.ForeignKey != nil && candidate.ForeignKey.Property == property && candidate.ForeignKey.ExplicitName {
			return candidate
		}
	}
	return nil
}

// `@ManyToOne(() => School) @JoinColumn({ name: 'school_id' })` or sequelize-typescript
// `@ForeignKey(() => Store)`.
func CheckDecoratorForeignKey(call *ast.Node, context *rule.Context) {
	decorator := tsx.Parent(call)
	property := tsx.Parent(decorator)
	if !ast.IsPropertyDeclaration(property) || !ast.IsIdentifier(property.Name()) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
		return
	}
	name := property.Name().Text()
	checker := context.Checker
	callee := tsx.Unreparse(call.Expression())
	if callee.Text() == "ManyToOne" && perfanalysis.DeclaredInPackage(context.FS(), callee, checker, []string{"typeorm"}) {
		table := schemadrizzle.TypeormTable(property.Parent, checker)
		var column *model.SchemaColumn
		if table != nil {
			column = explicitForeignKeyColumn(table, name)
		}
		if column != nil {
			reportForeignKey(context, property.Name(), table, column.Name)
		}
	} else if callee.Text() == "ForeignKey" &&
		perfanalysis.DeclaredInPackage(context.FS(), callee, checker, []string{"sequelize-typescript"}) &&
		property.Parent.Name() != nil {
		table := schemadrizzle.SequelizeTableOf(property.Parent.Name(), checker)
		if table != nil {
			if column, _ := table.Columns.Get(name); column != nil && column.ForeignKey != nil {
				reportForeignKey(context, property.Name(), table, name)
			}
		}
	}
}

// setRelated is the `...relatedTo(table)` spread of a details object: the key is present only when the table has a
// declaration to link. The links are written as plain objects because that is the JSON TypeScript produces.
func setRelated(currentDirectory string, details *rule.Object, table *model.SchemaTable) {
	links := perfmisc.RelatedToIn(currentDirectory, table)
	if links == nil {
		return
	}
	related := make([]any, 0, len(links))
	for _, link := range links {
		related = append(related, rule.NewObject().
			Set("file", link.File).
			Set("line", link.Line).
			Set("column", link.Column).
			Set("message", link.Message))
	}
	details.Set("related", related)
}
