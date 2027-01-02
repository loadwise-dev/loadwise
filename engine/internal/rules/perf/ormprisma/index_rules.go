package ormprisma

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/indexrules"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func reportFilter(site *model.QuerySite, info *perfmisc.TableInfo, candidates []model.QueryCondition, order *indexrules.OrderGap, context *rule.Context) {
	equality := jskit.NewSet[string]()
	var rangeColumn *string
	for _, condition := range candidates {
		if condition.Kind != model.ConditionKindRange {
			equality.Add(condition.Column)
		} else if rangeColumn == nil {
			rangeColumn = &condition.Column
		}
	}
	if rangeColumn != nil && *rangeColumn != "" {
		equality.Add(*rangeColumn)
	}
	filtered := equality.Values()
	keyed := perfmisc.IndexedColumns(info, filtered)
	// One composite serves the filter and the sort when no range column sits between them.
	var sortColumns []string
	if order != nil && order.Info == info && !(rangeColumn != nil && slices.Contains(keyed, *rangeColumn)) {
		for _, column := range order.SortColumns {
			if !slices.Contains(keyed, column) {
				sortColumns = append(sortColumns, column)
			}
		}
	}
	fix := perfmisc.IndexFixIn(context.Scan.CurrentDirectory, info, append(keyed, sortColumns...), site.Orm)
	sortNote := ""
	if len(sortColumns) != 0 {
		sortNote = " Ending it with " + perfmisc.LabelList(sortColumns) + " also serves the sort."
	}
	message := perfmisc.FilterObservation(info, filtered) + ", " + perfmisc.ScanPhrase(info) + ". " + fix.Text + sortNote + perfmisc.SizeCaveat(info)
	node := candidates[0].Node
	reason, _ := perfmisc.ContextFor(context.FS(), info, node)
	details := rule.NewObject().Set("suggestion", fix.Suggestion)
	if related := perfmisc.RelatedToIn(context.Scan.CurrentDirectory, info.Table); related != nil {
		links := make([]*rule.Object, 0, len(related))
		for _, link := range related {
			links = append(links, rule.NewObject().Set("file", link.File).Set("line", link.Line).Set("column", link.Column).Set("message", link.Message))
		}
		details.Set("related", links)
	}
	if filtersOwnedRows(info, candidates, context) {
		details.Set("confidence", "confirmed").Set("confidenceReason", evidence.UnindexedOwnedRows)
	}
	context.Report(node, "index-missing-filter", message, reason, details)
}

// filtersOwnedRows reports an exact filter on the foreign key to the row's account or to a parent row of its own
// table. Such tables gain rows with every account or node, unlike settings and catalog tables that stay small.
func filtersOwnedRows(info *perfmisc.TableInfo, candidates []model.QueryCondition, context *rule.Context) bool {
	source := ast.GetSourceFileOfNode(candidates[0].Node)
	if info.Dialect != "postgres" || isCachedTestSource(context) || requestnode.IsToolingSource(context, source) {
		return false
	}
	return slices.ContainsFunc(candidates, func(condition model.QueryCondition) bool {
		if condition.Kind != model.ConditionKindEq && condition.Kind != model.ConditionKindIn {
			return false
		}
		column, _ := info.Table.Columns.Get(condition.Column)
		if column == nil || column.ForeignKey == nil {
			return false
		}
		return column.ForeignKey.Table == info.Table.Name || IsAccountModel(context, column.ForeignKey.Table)
	})
}

// IsAccountModel reports a Prisma model that people sign in with: its email alone is unique.
func IsAccountModel(context *rule.Context, modelName string) bool {
	fileSystem := prismaFileSystem(context)
	directory := tspath.GetDirectoryPath(prismaResolvedPath(fileSystem, context.File.FileName()))
	for _, owner := range schemaOwnerDirectories(fileSystem, directory) {
		schema := LoadPrismaSchema(fileSystem, owner)
		if schema == nil {
			continue
		}
		if table, ok := schema.Models.Get(modelName); ok {
			return IsAccountTable(table)
		}
	}
	return false
}

// IsAccountTable reports a table of the people who sign in: its email alone is unique.
func IsAccountTable(table *model.SchemaTable) bool {
	return slices.ContainsFunc(table.Indexes, func(index model.SchemaIndex) bool {
		return (index.Unique || index.Primary) && len(index.Keys) == 1 && index.Keys[0].Column == "email"
	})
}

// Follow database cascades from accounts through required keys. An indexed
// intermediate key still propagates the delete to its own children.
func accountCascadeTargets(schema *model.PrismaSchema) map[*model.ColumnForeignKey]bool {
	if schema.Prisma8 || len(schema.RequiredCascades) == 0 {
		return nil
	}
	type child struct {
		name          string
		key           *model.ColumnForeignKey
		uniqueByEmail bool
	}
	children := map[string][]child{}
	visited := map[string]bool{}
	var queue []string
	for _, table := range schema.Models.Values() {
		if IsAccountTable(table) {
			visited[table.Name] = true
			queue = append(queue, table.Name)
		}
		// An email register is exempt itself, but deletes still reach its children.
		uniqueByEmail := slices.ContainsFunc(table.Indexes, func(index model.SchemaIndex) bool {
			return (index.Unique || index.Primary) && len(index.Keys) == 1 && strings.Contains(strings.ToLower(index.Keys[0].Column), "email")
		})
		for _, column := range table.Columns.Values() {
			if key := column.ForeignKey; schema.RequiredCascades[key] {
				children[key.Table] = append(children[key.Table], child{table.Name, key, uniqueByEmail})
			}
		}
	}
	confirmed := map[*model.ColumnForeignKey]bool{}
	for len(queue) != 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, dependent := range children[parent] {
			if !dependent.uniqueByEmail {
				confirmed[dependent.key] = true
			}
			if !visited[dependent.name] {
				visited[dependent.name] = true
				queue = append(queue, dependent.name)
			}
		}
	}
	return confirmed
}

type tableInfos = jskit.Map[*model.SchemaTable, *perfmisc.TableInfo]

func hasCoveringCondition(site *model.QuerySite, infos *tableInfos) bool {
	for _, condition := range site.Conditions {
		probe := perfmisc.IndexProbe{Column: condition.Column, Kind: condition.Kind, Operator: condition.Operator, Expression: condition.Expression}
		if perfmisc.IsCovering(perfmisc.InfoOf(infos, condition.Table), probe) {
			return true
		}
	}
	return false
}

func evaluateFilter(site *model.QuerySite, infos *tableInfos, order *indexrules.OrderGap, context *rule.Context) bool {
	// The planner narrows by any indexed conjunct first, so the others are filtered on few rows.
	if len(site.Conditions) == 0 || hasCoveringCondition(site, infos) {
		return false
	}
	reported := false
	infos.Each(func(table *model.SchemaTable, info *perfmisc.TableInfo) {
		var candidates []model.QueryCondition
		for i := range site.Conditions {
			condition := &site.Conditions[i]
			if condition.Table == table && perfmisc.IsCandidate(info, condition) {
				candidates = append(candidates, *condition)
			}
		}
		if len(candidates) == 0 {
			return
		}
		reportFilter(site, info, candidates, order, context)
		reported = true
	})
	return reported
}

// Pattern and expression conjuncts, reported only when no other conjunct lets an index narrow the
// rows first.
func evaluateUnusable(site *model.QuerySite, infos *tableInfos, context *rule.Context) {
	if hasCoveringCondition(site, infos) {
		return
	}
	for _, condition := range site.Conditions {
		info := perfmisc.InfoOf(infos, condition.Table)
		if condition.Kind == model.ConditionKindExpression && info.Dialect == "postgres" {
			indexrules.ReportExpression(site, info, condition, context)
		}
		if condition.Kind != model.ConditionKindPattern || perfmisc.HasPatternIndex(info, condition.Column) {
			continue
		}
		if info.Dialect == "postgres" || info.Dialect == "mongo" {
			indexrules.ReportPattern(site, info, condition, context)
		}
	}
}

func evaluateSite(site *model.QuerySite, context *rule.Context) {
	if site.Uncertain {
		return
	}
	tables := jskit.NewSet[*model.SchemaTable]()
	for _, condition := range site.Conditions {
		tables.Add(condition.Table)
	}
	if site.Order.Seen && !site.Order.Unreadable {
		for _, entry := range site.Order.Entries {
			tables.Add(entry.Table)
		}
	}
	if tables.Len() == 0 {
		return
	}
	infos := jskit.NewMap[*model.SchemaTable, *perfmisc.TableInfo]()
	for _, table := range tables.Values() {
		info := perfmisc.Describe(context, table)
		infos.Set(table, info)
	}
	modelless := false
	for _, info := range infos.Values() {
		if info.Table.Complete != nil && !*info.Table.Complete {
			return
		}
		modelless = modelless || info.Table.Modelless
	}
	// A raw SQL table without a model: only a lone pattern or expression conjunct is certain to scan.
	if modelless {
		if len(site.Conditions) == 1 {
			evaluateUnusable(site, infos, context)
		}
		return
	}
	order := indexrules.IndexRulesOrderOrderGap(site, infos)
	// An index for the filter narrows the rows first, after which the sort and patterns are cheap.
	if evaluateFilter(site, infos, order, context) {
		return
	}
	if order != nil {
		indexrules.ReportOrder(site, order, context)
	}
	evaluateUnusable(site, infos, context)
}

var testSourceCache = rule.NewKey[bool]("R-perf-orm-prisma.testSourceCache")

func isCachedTestSource(context *rule.Context) bool {
	return testSourceCache.InFile(context, func() bool {
		return perfmisc.IsTestSource(context.FS(), context.File.FileName())
	})
}

func CheckIndexUsage(node *ast.Node, context *rule.Context) {
	if ast.IsTaggedTemplateExpression(node) {
		if isCachedTestSource(context) {
			return
		}
		if site := rawSqlSite(node, context); site != nil {
			evaluateSite(site, context)
		}
		return
	}
	if !ast.IsCallExpression(node) {
		return
	}
	checkRedundantIndexes(node, context)
	if ast.IsDecorator(tsx.Parent(node)) {
		indexrules.CheckDecoratorForeignKey(node, context)
		return
	}
	indexrules.CheckColumnForeignKeys(node, context)
	// A query only tests run needs no production index, and the suggested one may undo a deliberate drop.
	if isCachedTestSource(context) {
		return
	}
	site := QuerySite(prismaFileSystem(context), node, context.Checker)
	if site == nil {
		site = rawSqlSite(node, context)
	}
	if site != nil {
		evaluateSite(site, context)
	}
}
