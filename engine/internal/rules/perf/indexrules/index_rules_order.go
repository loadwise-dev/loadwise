package indexrules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// An index with its key columns in lower case.
type orderableIndex struct {
	index       perfmisc.IndexSummary
	keys        []string
	replaceable bool
}

// A limited, sorted read that no index serves. Replaced is nil and NarrowedBy is "" when undefined.
type OrderGap struct {
	Info            *perfmisc.TableInfo
	EqualityColumns []string
	SortColumns     []string
	Columns         []string
	Node            *ast.Node
	Replaced        *perfmisc.IndexSummary
	NarrowedBy      string
}

func namesOf(table *model.SchemaTable, columns []string) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	for _, column := range columns {
		for _, name := range perfmisc.LowerNames(table, column).Values() {
			names.Add(name)
		}
	}
	return names
}

// allKeysDefined is allDefined of the schema model over key columns, where "" stands for undefined.
func allKeysDefined(keys []string) bool {
	return !slices.Contains(keys, "")
}

// The suggested index uses plain ascending keys. A specialized index can
// still serve this query without being safe to replace for other lookups.
func plainOrderPrefix(index *model.SchemaIndex) bool {
	return !index.Unique && !index.Primary && !index.Constraint && index.Predicate == "" &&
		!slices.ContainsFunc(index.Keys, func(key model.SchemaIndexKey) bool {
			return key.Expression != "" || key.Opclass != "" || (key.Direction != "" && key.Direction != "asc")
		})
}

// Btree indexes from the model or snapshot plus those migrations create, as lower-case key names.
// Partial ones are included because the query might imply their predicate, which is not checked.
func orderableIndexes(info *perfmisc.TableInfo) []orderableIndex {
	var declared []orderableIndex
	for position := range info.Table.Indexes {
		index := &info.Table.Indexes[position]
		keys := make([]string, 0, len(index.Keys))
		for _, key := range index.Keys {
			keys = append(keys, jskit.ToLowerCase(key.Column))
		}
		if index.Method == "btree" && allKeysDefined(keys) {
			declared = append(declared, orderableIndex{index: indexSummaryOf(index), keys: keys, replaceable: plainOrderPrefix(index)})
		}
	}
	// Migration indexes read as plain btree are never partial; the others carry their own `partial`
	// flag.
	var migratedPlain, migratedOthers []orderableIndex
	if info.Migration != nil {
		migratedPlain = plainMigrationIndexes(info.Migration)
		migratedOthers = otherMigrationIndexes(info.Migration)
	}
	result := append([]orderableIndex{}, declared...)
	result = append(result, migratedPlain...)
	return append(result, migratedOthers...)
}

func plainMigrationIndexes(migration *model.MigrationTableEntry) []orderableIndex {
	var plain []orderableIndex
	for position := range migration.Indexes {
		index := &migration.Indexes[position]
		keys := make([]string, 0, len(index.Keys))
		for _, key := range index.Keys {
			keys = append(keys, key.Column)
		}
		if allKeysDefined(keys) {
			summary := indexSummaryOf(index)
			summary.Predicate = ""
			// Migration summaries preserve key coverage but discard ordering,
			// collation and INCLUDE columns. They cannot justify dropping an index.
			plain = append(plain, orderableIndex{index: summary, keys: keys})
		}
	}
	return plain
}

// The migration indexes with options that plain btree reading does not carry.
func otherMigrationIndexes(migration *model.MigrationTableEntry) []orderableIndex {
	var others []orderableIndex
	for _, index := range migration.Others {
		keys := make([]string, 0, len(index.Keys))
		summaryKeys := make([]perfmisc.IndexSummaryKey, 0, len(index.Keys))
		for _, key := range index.Keys {
			keys = append(keys, key.Column)
			summaryKeys = append(summaryKeys, perfmisc.IndexSummaryKey{Column: key.Column})
		}
		if jskit.ToLowerCase(index.Method) == "btree" && allKeysDefined(keys) {
			// Only the truthiness of a predicate is read, and TypeScript stores the boolean `partial` here.
			predicate := ""
			if index.Partial {
				predicate = "true"
			}
			others = append(others, orderableIndex{
				index: perfmisc.IndexSummary{Keys: summaryKeys, Unique: index.Unique, Predicate: predicate},
				keys:  keys,
			})
		}
	}
	return others
}

// A migration expression index over a sort column might serve it in a way the rules cannot read.
func expressionMentions(info *perfmisc.TableInfo, columns []string) bool {
	names := namesOf(info.Table, columns)
	if info.Migration == nil {
		return false
	}
	for _, index := range info.Migration.Others {
		if indexesColumn(index, names) {
			return true
		}
	}
	return false
}

func indexesColumn(index model.OtherIndex, names *jskit.Set[string]) bool {
	for _, key := range index.Keys {
		if slices.ContainsFunc(key.Columns, names.Has) {
			return true
		}
	}
	return false
}

// An index serves the sort when the first sort column follows a run of equality-filtered columns.
// Later sort columns such as an `id` tiebreaker are cheap: PostgreSQL 13+ sorts only the ties
// (incremental sort).
func servesOrder(keys []string, equality *jskit.Set[string], sortNames []*jskit.Set[string]) bool {
	for start := 0; start < len(keys); start++ {
		if start > 0 && !equality.Has(keys[start-1]) {
			return false
		}
		if sortNames[0].Has(keys[start]) {
			return true
		}
	}
	return false
}

// The existing index on exactly the equality columns, which an extended index would make redundant.
func redundantIndex(info *perfmisc.TableInfo, indexes []orderableIndex, equalityColumns []string) *perfmisc.IndexSummary {
	if len(equalityColumns) == 0 {
		return nil
	}
	// Equality filters can use either order, but an existing (b, a) index
	// also supports b alone. The proposed (a, b, sort) index cannot replace it.
	for position := range indexes {
		candidate := &indexes[position]
		if candidate.replaceable && slices.EqualFunc(candidate.keys, equalityColumns, func(key, column string) bool {
			return perfmisc.LowerNames(info.Table, column).Has(key)
		}) {
			return &candidate.index
		}
	}
	return nil
}

// allIn is `keys.every((key) => names.has(key))`.
func allIn(keys []string, names *jskit.Set[string]) bool {
	for _, key := range keys {
		if !names.Has(key) {
			return false
		}
	}
	return true
}

// uniqueColumns is `[...new Set(columns)]`.
func uniqueColumns(columns []string) []string {
	return jskit.NewSet(columns...).Values()
}

func probeOf(condition model.QueryCondition) perfmisc.IndexProbe {
	return perfmisc.IndexProbe{
		Column:     condition.Column,
		Kind:       condition.Kind,
		Operator:   condition.Operator,
		Expression: condition.Expression,
	}
}

// What a limited, sorted single-table read is missing, or nil when an index (or doubt) covers
// it. infos is read as TypeScript's ReadonlyMap (the caller iterates it in order), and a table missing from it panics
// like infoOf's throw.
func IndexRulesOrderOrderGap(site *model.QuerySite, infos *jskit.Map[*model.SchemaTable, *perfmisc.TableInfo]) *OrderGap {
	if (site.Joins != nil && *site.Joins != 0) || !site.Limited || !site.Order.Seen || site.Order.Unreadable ||
		len(site.Order.Entries) == 0 {
		return nil
	}
	table := site.Order.Entries[0].Table
	for _, entry := range site.Order.Entries {
		if entry.Table != table {
			return nil
		}
	}
	for _, condition := range site.Conditions {
		if condition.Table != table {
			return nil
		}
	}
	info := perfmisc.InfoOf(infos, table)
	if info.Migration != nil && info.Migration.Opaque {
		return nil
	}
	// An indexed `IN` list, such as `id: In(ids)`, reads only the listed rows, so the sort covers few
	// of them.
	for _, condition := range site.Conditions {
		if condition.Kind == model.ConditionKindIn && perfmisc.IsCovering(info, probeOf(condition)) {
			return nil
		}
	}
	var equalityColumns []string
	for _, condition := range site.Conditions {
		if condition.Kind == model.ConditionKindEq || condition.Kind == model.ConditionKindNull {
			equalityColumns = append(equalityColumns, condition.Column)
		}
	}
	equalityColumns = uniqueColumns(equalityColumns)
	var orderColumns []string
	for _, entry := range site.Order.Entries {
		orderColumns = append(orderColumns, entry.Column)
	}
	var sortColumns []string
	for _, column := range uniqueColumns(orderColumns) {
		if !slices.Contains(equalityColumns, column) {
			sortColumns = append(sortColumns, column)
		}
	}
	if len(sortColumns) == 0 || len(equalityColumns) > perfmisc.MaxSortedEqualityColumns {
		return nil
	}
	columns := append(append([]string{}, equalityColumns...), sortColumns...)
	if expressionMentions(info, sortColumns) {
		return nil
	}
	equality := namesOf(info.Table, equalityColumns)
	indexes := orderableIndexes(info)
	// IS NULL still serves an ordering prefix, but a unique index may contain many null keys.
	var equalColumns []string
	for _, condition := range site.Conditions {
		if condition.Kind == model.ConditionKindEq {
			equalColumns = append(equalColumns, condition.Column)
		}
	}
	equalValues := namesOf(info.Table, equalColumns)
	for _, candidate := range indexes {
		if candidate.index.Predicate == "" && (candidate.index.Unique || candidate.index.Primary) &&
			len(candidate.keys) > 0 && allIn(candidate.keys, equalValues) {
			return nil
		}
	}
	sortNames := make([]*jskit.Set[string], 0, len(sortColumns))
	for _, column := range sortColumns {
		sortNames = append(sortNames, perfmisc.LowerNames(info.Table, column))
	}
	for _, candidate := range indexes {
		if servesOrder(candidate.keys, equality, sortNames) {
			return nil
		}
	}
	replaced := redundantIndex(info, indexes, equalityColumns)
	narrowedBy := indexNarrowing(info, indexes, equality, equalityColumns)
	return &OrderGap{
		Info:            info,
		EqualityColumns: equalityColumns,
		SortColumns:     sortColumns,
		Columns:         columns,
		Node:            site.Order.Entries[0].Node,
		Replaced:        replaced,
		NarrowedBy:      narrowedBy,
	}
}

// An equality column inside the leading keys an index shares with the filter. That index already
// narrows the read, so the sort covers only the rows it leaves (one parent's, one status's). (A
// fully matched unique key silences the rule earlier.) A parent reference is preferred because its
// note is the more specific. Returns "" when undefined.
func indexNarrowing(info *perfmisc.TableInfo, indexes []orderableIndex, equality *jskit.Set[string], equalityColumns []string) string {
	narrows := func(column string) bool {
		names := perfmisc.LowerNames(info.Table, column)
		for _, candidate := range indexes {
			if candidate.index.Predicate != "" {
				continue
			}
			prefixLength := slices.IndexFunc(candidate.keys, func(key string) bool { return !equality.Has(key) })
			prefix := candidate.keys
			if prefixLength >= 0 {
				prefix = candidate.keys[:prefixLength]
			}
			for _, key := range prefix {
				if names.Has(key) {
					return true
				}
			}
		}
		return false
	}
	var narrowing []string
	for _, column := range equalityColumns {
		if narrows(column) {
			narrowing = append(narrowing, column)
		}
	}
	for _, column := range narrowing {
		if perfmisc.IsParentReference(info.Table, column) {
			return column
		}
	}
	if len(narrowing) > 0 {
		return narrowing[0]
	}
	return ""
}

func sortedRows(info *perfmisc.TableInfo) string {
	if info.Rows == nil {
		return ""
	}
	unit := "rows"
	if info.Dialect == "mongo" {
		unit = "documents"
	}
	source := ""
	if info.CapturedOn != "" {
		source = ", estimated from the snapshot of " + info.CapturedOn
	}
	return " (the " + perfmisc.Noun(info) + " has about " + jskit.ToLocaleString(float64(*info.Rows)) + " " + unit + source + ")"
}

func orderObservation(gap *OrderGap) string {
	info, equalityColumns, sortColumns, columns := gap.Info, gap.EqualityColumns, gap.SortColumns, gap.Columns
	sortedLabels := make([]string, 0, len(sortColumns))
	for _, column := range sortColumns {
		sortedLabels = append(sortedLabels, "`"+info.Table.Name+"."+column+"`")
	}
	sorted := strings.Join(sortedLabels, ", then ")
	verb := "order"
	if len(sortColumns) == 1 {
		verb = "orders"
	}
	if len(equalityColumns) == 0 {
		pronoun := "them"
		if len(sortColumns) == 1 {
			pronoun = "it"
		}
		return sorted + " " + verb + " this limited read and no index starts with " + pronoun + ", " +
			"so the database sorts the whole " + perfmisc.Noun(info) + sortedRows(info) + " to return the first rows"
	}
	columnLabels := make([]string, 0, len(columns))
	for _, column := range columns {
		columnLabels = append(columnLabels, "`"+column+"`")
	}
	return sorted + " " + verb + " this limited read after filtering on " + perfmisc.LabelList(equalityColumns) + ", and no index has " +
		"(" + strings.Join(columnLabels, ", ") + ") as leading columns, " +
		"so the database sorts every matching row" + sortedRows(info) + " to return the first ones"
}

func narrowedNote(info *perfmisc.TableInfo, column string) string {
	if perfmisc.IsParentReference(info.Table, column) {
		return "An index on the parent reference `" + column + "` already narrows this read to one parent's rows; " +
			"the sort matters only if a parent can have many."
	}
	return "An index on `" + column + "` already narrows this read; the sort matters only if many rows match it."
}

func ReportOrder(site *model.QuerySite, gap *OrderGap, context *rule.Context) {
	info, columns, node, replaced := gap.Info, gap.Columns, gap.Node, gap.Replaced
	fix := perfmisc.IndexFixIn(context.Scan.CurrentDirectory, info, columns, site.Orm)
	cleanup := ""
	if replaced != nil {
		cleanup = " Then drop " + perfmisc.IndexLabel(*replaced) + ", which the new index makes redundant."
	}
	message := orderObservation(gap) + ". " + fix.Text + cleanup + perfmisc.SizeCaveat(info)
	narrowed := ""
	if gap.NarrowedBy != "" {
		narrowed = narrowedNote(info, gap.NarrowedBy)
	}
	contextualReason, found := perfmisc.ContextFor(context.FS(), info, node)
	if !found {
		contextualReason = narrowed
	}
	details := rule.NewObject().Set("suggestion", fix.Suggestion)
	setRelated(context.Scan.CurrentDirectory, details, info.Table)
	context.Report(node, "index-missing-order", message, contextualReason, details)
}
