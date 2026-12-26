package perfmisc

import (
	"errors"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// smallTableRows: below this many rows a scan is cheap; the snapshot's estimate turns a finding contextual.
const smallTableRows = 10_000

// candidateKinds and selectiveTypes are Sets in TypeScript that are only tested for membership.
var candidateKinds = map[model.ConditionKind]bool{model.ConditionKindEq: true, model.ConditionKindIn: true, model.ConditionKindRange: true}

var selectiveTypes = map[string]bool{"boolean": true, "enum": true, "bool": true}

var parentReferenceName = jsre.MustCompile(`[a-z0-9](?:Id|_id)$`, "")

// MaxSortedEqualityColumns: three or more equality filters leave few rows to sort, and the composite they imply is
// poor advice.
const MaxSortedEqualityColumns = 2

// TableInfo is the table as the rules see it: snapshot indexes win over code, migrations add what entities omit.
// Dialect and CapturedOn are "" and Rows and Migration nil where TypeScript has undefined.
type TableInfo struct {
	Table      *model.SchemaTable
	Dialect    string
	Migration  *model.MigrationTableEntry
	Rows       *int
	CapturedOn string
}

// indexProbe is IndexProbe: what a coverage check reads of a condition; foreign keys are checked without a query.
type indexProbe struct {
	Column     string
	Kind       model.ConditionKind
	Operator   string
	Expression string
}

type IndexProbe = indexProbe

// IndexSummaryKey is one key of an IndexSummary.
type IndexSummaryKey struct {
	Column string
}

// IndexSummary is the parts of an index the sort and label logic reads, from the model or from a migration.
type IndexSummary struct {
	Name      string
	Keys      []IndexSummaryKey
	Unique    bool
	Primary   bool
	Predicate string
}

type IndexFixText struct {
	Suggestion string
	Text       string
}

// NonLeadingIndexMatch is the `{ index, position }` result of nonLeadingIndex.
type NonLeadingIndexMatch struct {
	Index    *model.SchemaIndex
	Position int
}

// describeKey is the WeakMap entry of tableInfos: a table described under one snapshot.
type describeKey struct {
	table    *model.SchemaTable
	snapshot *model.SchemaSnapshot
}

var tableInfos = rule.NewKey[*rule.Memo[describeKey, *TableInfo]]("perfmisc.tableInfos")

func Ordinal(position int) string {
	suffix := "th"
	if !(position > 3 && position < 21) {
		switch position % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return strconv.Itoa(position) + suffix
}

func snapshotEntry(snapshot *model.SchemaSnapshot, table *model.SchemaTable) *model.SnapshotTable {
	if snapshot == nil || (table.Dialect != "" && snapshot.Dialect != table.Dialect) {
		return nil
	}
	return schema.SnapshotTableEntry(snapshot, table.DbName, nil)
}

func migrationEntry(context *rule.Context, table *model.SchemaTable, root string) *model.MigrationTableEntry {
	migrations := schema.MigrationIndexes(context, root)
	keys := []string{schema.TableKey(table.DbName), jskit.ToLowerCase(table.Name)}
	for _, key := range keys {
		if entry, found := migrations.Get(key); found && entry != nil {
			return entry
		}
	}
	return nil
}

// columnOf is `table.columns.get(column)`; nil where TypeScript has undefined.
func columnOf(table *model.SchemaTable, column string) *model.SchemaColumn {
	if table.Columns == nil {
		return nil
	}
	found, _ := table.Columns.Get(column)
	return found
}

// Describe reads the current snapshot (scan state) and project files, so it takes the context.
func Describe(context *rule.Context, table *model.SchemaTable) *TableInfo {
	snapshot := schema.CurrentSnapshot(context.Scan)
	cache := tableInfos.InScan(context.Scan, func() *rule.Memo[describeKey, *TableInfo] {
		return &rule.Memo[describeKey, *TableInfo]{}
	})
	return cache.Get(describeKey{table: table, snapshot: snapshot}, func() *TableInfo {
		fileSystem := context.FS()
		root := table.Root
		if root == "" && table.File != "" {
			root = schema.ProjectRootOf(fileSystem, table.File)
		}
		dialect := table.Dialect
		if dialect == "" && root != "" {
			dialect = schema.ProjectDialect(fileSystem, root)
		}
		entry := snapshotEntry(snapshot, table)
		effective := *table
		effective.Dialect = dialect
		if entry != nil && entry.Indexes != nil {
			effective.Indexes = make([]model.SchemaIndex, 0, len(entry.Indexes))
			for _, index := range entry.Indexes {
				effective.Indexes = append(effective.Indexes, schema.CreateIndex(schema.IndexInit{
					Name:      index.Name,
					Keys:      schemaIndexKeys(index.Keys),
					Unique:    index.Unique,
					Primary:   index.Primary,
					Method:    index.Method,
					Predicate: index.Predicate,
				}))
			}
		}
		info := &TableInfo{Table: &effective, Dialect: dialect}
		if root != "" && table.Dialect != "mongo" {
			info.Migration = migrationEntry(context, table, root)
		}
		if entry != nil {
			info.Rows = entry.RowEstimate
		}
		if snapshot != nil {
			info.CapturedOn = jskit.Slice(snapshot.CapturedAt, 0, 10)
		}
		return info
	})
}

// schemaIndexKeys turns the keys of a snapshot index into the keys of a model index.
func schemaIndexKeys(keys []model.IndexKey) []model.SchemaIndexKey {
	if keys == nil {
		return nil
	}
	converted := make([]model.SchemaIndexKey, len(keys))
	for index, key := range keys {
		converted[index] = model.SchemaIndexKey{Column: key.Column, Expression: key.Expression, Opclass: key.Opclass, Direction: string(key.Direction)}
	}
	return converted
}

func LowerNames(table *model.SchemaTable, column string) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	candidates := []string{column}
	if declared := columnOf(table, column); declared != nil {
		candidates = append(candidates, declared.DbName)
	}
	for _, name := range candidates {
		if name != "" {
			names.Add(jskit.ToLowerCase(name))
		}
	}
	return names
}

func migrationLeads(info *TableInfo, column string) bool {
	names := LowerNames(info.Table, column)
	if info.Migration == nil {
		return false
	}
	for _, index := range info.Migration.Indexes {
		if len(index.Keys) > 0 && index.Keys[0].Column != "" && names.Has(index.Keys[0].Column) {
			return true
		}
	}
	return false
}

func migrationMentions(info *TableInfo, column string) bool {
	names := LowerNames(info.Table, column)
	if info.Migration == nil {
		return false
	}
	for _, name := range names.Values() {
		if info.Migration.Mentioned.Has(name) {
			return true
		}
	}
	return false
}

// startsWithName: an index whose first key is one of the column's names.
func startsWithName(index *model.SchemaIndex, names *jskit.Set[string]) bool {
	if len(index.Keys) == 0 || index.Keys[0].Column == "" {
		return false
	}
	return names.Has(jskit.ToLowerCase(index.Keys[0].Column))
}

func hashLeads(table *model.SchemaTable, column string) bool {
	names := LowerNames(table, column)
	for position := range table.Indexes {
		index := &table.Indexes[position]
		if index.Method == "hash" && index.Predicate == "" && startsWithName(index, names) {
			return true
		}
	}
	return false
}

// partialLeads: a partial index serves the query only when the query implies its predicate, which is not checked:
// stay silent.
func partialLeads(table *model.SchemaTable, column string) bool {
	names := LowerNames(table, column)
	for position := range table.Indexes {
		index := &table.Indexes[position]
		if index.Predicate != "" && startsWithName(index, names) {
			return true
		}
	}
	return false
}

// IsCovering is true when this conjunct can narrow the scan through an index, or might through one the model cannot
// read.
func IsCovering(info *TableInfo, condition IndexProbe) bool {
	table := info.Table
	column, kind := condition.Column, condition.Kind
	// A migration builder whose unique and index options are unread leaves the table's index set unknown.
	if info.Migration != nil && info.Migration.Opaque {
		return true
	}
	if kind == model.ConditionKindPattern || (kind == model.ConditionKindExpression && condition.Operator == "insensitive") {
		return HasPatternIndex(info, column) || (info.Dialect != "postgres" && migrationMentions(info, column))
	}
	if migrationMentions(info, column) && coveredByOtherMigrationIndex(info.Migration.Others, LowerNames(table, column), kind) {
		return true
	}
	if kind == model.ConditionKindEq || kind == model.ConditionKindIn || kind == model.ConditionKindNull || kind == model.ConditionKindRange {
		if schema.Coverage(table, column) == schema.IndexCoverageLeading || migrationLeads(info, column) {
			return true
		}
		if partialLeads(table, column) {
			return true
		}
		return kind != model.ConditionKindRange && hashLeads(table, column)
	}
	if kind == model.ConditionKindExpression {
		return HasExpressionIndex(info, condition)
	}
	if kind == model.ConditionKindOther {
		return coveredByOtherIndexKind(table, LowerNames(table, column))
	}
	return false
}

// coveredByOtherMigrationIndex reports whether a partial or non-btree index of the migrations has a usable key named
// like the column.
func coveredByOtherMigrationIndex(others []model.OtherIndex, names *jskit.Set[string], kind model.ConditionKind) bool {
	for _, other := range others {
		if other.Method == "hash" && kind == model.ConditionKindRange {
			continue
		}
		// Plain equality and ranges require the leading B-tree key. Other access
		// methods may support independent keys through operator classes.
		candidates := other.Keys
		if other.Method == "btree" && len(candidates) > 1 {
			candidates = candidates[:1]
		}
		for _, key := range candidates {
			if key.Column != "" && names.Has(key.Column) {
				return true
			}
		}
	}
	return false
}

// coveredByOtherIndexKind reports whether an index other than a full btree has a key on the column.
func coveredByOtherIndexKind(table *model.SchemaTable, names *jskit.Set[string]) bool {
	for position := range table.Indexes {
		index := &table.Indexes[position]
		if index.Method == "btree" && index.Predicate == "" {
			continue
		}
		for _, key := range index.Keys {
			if key.Column != "" && names.Has(jskit.ToLowerCase(key.Column)) {
				return true
			}
		}
	}
	return false
}

func IsCandidate(info *TableInfo, condition *model.QueryCondition) bool {
	if !candidateKinds[condition.Kind] {
		return false
	}
	declared := columnOf(info.Table, condition.Column)
	if declared == nil || declared.Type == "" {
		return true
	}
	return !selectiveTypes[jskit.ToLowerCase(declared.Type)]
}

func Noun(info *TableInfo) string {
	if info.Dialect == "mongo" {
		return "collection"
	}
	return "table"
}

func ScanPhrase(info *TableInfo) string {
	if info.Rows == nil {
		return "so this lookup scans the " + Noun(info) + " as it grows"
	}
	unit := "rows"
	if info.Dialect == "mongo" {
		unit = "documents"
	}
	source := " (estimated from the snapshot)"
	if info.CapturedOn != "" {
		source = " (estimated from the snapshot of " + info.CapturedOn + ")"
	}
	return "so this lookup scans about " + jskit.ToLocaleString(float64(*info.Rows)) + " " + unit + source
}

func SizeCaveat(info *TableInfo) string {
	if info.Rows != nil {
		return ""
	}
	label := "Table"
	if Noun(info) != "table" {
		label = "Collection"
	}
	return " " + label + " size is unknown; pass `--schema` to gate this rule by row count."
}

// IsTestSource is judged inside the owning project, so a project that itself sits under a `test/` folder is not a
// test source.
func IsTestSource(fileSystem vfs.FS, filename string) bool {
	return sharedmisc.TestPathKindInProject(fileSystem, filename, nil) != sharedmisc.TestPathNone
}

// ContextFor: operator tooling is judged from the parsed file, which a schema file passed by name to ContextForFile
// lacks. The second result is false where TypeScript returns undefined.
func ContextFor(fileSystem vfs.FS, info *TableInfo, node *ast.Node) (string, bool) {
	source := ast.GetSourceFileOfNode(node)
	fileName := source.FileName()
	if !IsTestSource(fileSystem, fileName) && !requestnode.IsSeedSource(fileSystem, fileName) && isToolingSource(fileSystem, source) {
		return "Query in operator tooling (scripts, standalone entry points, deployment, migrations or commands).", true
	}
	return ContextForFile(fileSystem, info, fileName, "Query")
}

// isToolingSource needs a context but ContextFor has only a file system, so the context is rebuilt around it. The
// scan's working directory and policy come from the scan the file system belongs to, and the reads go through the file
// system given, so they are recorded for the job. TODO(F-scan-program): ContextFor should take the *rule.Context its
// callers hold; the rebuilt context has no program, so the per-program path caches of the review context are recomputed
// (the result is the same).
func isToolingSource(fileSystem vfs.FS, source *ast.SourceFile) bool {
	scan := &rule.Scan{FS: fileSystem}
	if known := scanOfFileSystem(fileSystem); known != nil {
		scan.CurrentDirectory, scan.Policy = known.CurrentDirectory, known.Policy
	}
	return requestnode.IsToolingSource(rule.NewContext(scan, nil, source, "performance"), source)
}

// scanOfFileSystem is rule.ScanOf, nil for a file system the engine did not hand out.
func scanOfFileSystem(fileSystem vfs.FS) (scan *rule.Scan) {
	defer func() {
		if recover() != nil {
			scan = nil
		}
	}()
	return rule.ScanOf(fileSystem)
}

// ContextForFile: the TypeScript default of `subject` is "Query". The second result is false where TypeScript returns
// undefined.
func ContextForFile(fileSystem vfs.FS, info *TableInfo, filename string, subject string) (string, bool) {
	if IsTestSource(fileSystem, filename) {
		return subject + " in a test source.", true
	}
	if requestnode.IsSeedSource(fileSystem, filename) {
		return subject + " in seed or demo-data setup.", true
	}
	if info.Rows != nil && *info.Rows < smallTableRows {
		label := "Table"
		if Noun(info) != "table" {
			label = "Collection"
		}
		return label + " has about " + jskit.ToLocaleString(float64(*info.Rows)) + " rows.", true
	}
	return "", false
}

// PlaceIn takes `currentDirectory`, the process.cwd() of the scan.
func PlaceIn(currentDirectory string, table *model.SchemaTable) string {
	if table.File == "" {
		return ""
	}
	line := "undefined"
	if table.Line != nil {
		line = strconv.Itoa(*table.Line)
	}
	return system.RelativeToCurrentDirectory(currentDirectory, table.File) + ":" + line
}

// RelatedToIn is `{ related?: DeclarationLink[] }`: nil means the object is empty and the key is absent.
// Raw SQL tables known only from a snapshot or by name have no declaration to link.
func RelatedToIn(currentDirectory string, table *model.SchemaTable) []model.DeclarationLink {
	if table.File == "" {
		return nil
	}
	return []model.DeclarationLink{DeclarationLinkIn(currentDirectory, table)}
}

// DeclarationLinkIn takes `currentDirectory`, the process.cwd() of the scan.
func DeclarationLinkIn(currentDirectory string, table *model.SchemaTable) model.DeclarationLink {
	kind := "Table"
	switch table.Orm {
	case model.SchemaOrmPrisma, model.SchemaOrmSequelize:
		kind = "Model"
	case model.SchemaOrmTypeorm:
		kind = "Entity"
	case model.SchemaOrmMongoose:
		kind = "Schema"
	}
	line, column := 0, 1
	if table.Line != nil {
		line = *table.Line
	}
	if table.Column != nil {
		column = *table.Column
	}
	return model.DeclarationLink{
		File:    system.RelativeToCurrentDirectory(currentDirectory, table.File),
		Line:    line,
		Column:  column,
		Message: kind + " `" + table.Name + "` is declared here.",
	}
}

func quoted(columns []string) string {
	parts := make([]string, len(columns))
	for index, column := range columns {
		parts[index] = "'" + column + "'"
	}
	return strings.Join(parts, ", ")
}

// knownOrm: query sites and tables always come from an ORM or raw SQL reader that names its source.
func knownOrm(orm model.SchemaOrm) model.SchemaOrm {
	if orm == "" {
		panic(errors.New("A table or query without a schema source"))
	}
	return orm
}

// IndexFixIn panics (TypeScript throws) when schemaSource is empty. It holds the code to add, where to add it, and the
// DDL a live database needs. `currentDirectory` is process.cwd() of the scan.
func IndexFixIn(currentDirectory string, info *TableInfo, columns []string, schemaSource model.SchemaOrm) IndexFixText {
	orm := knownOrm(schemaSource)
	table := info.Table
	generatedOrm := model.SchemaOrmPrisma
	if orm == model.SchemaOrmSQL {
		generatedOrm = model.SchemaOrmSQL
	}
	fix := schema.FixFor(table, columns, generatedOrm)
	generated, sql, name := fix.Suggestion, fix.SQL, fix.Name
	// Each ORM snippet names the index like the SQL does, so applying both cannot create a duplicate.
	var suggestion string
	switch orm {
	case model.SchemaOrmPrisma:
		suggestion = generated
	case model.SchemaOrmDrizzle:
		suggestion = schema.FixFor(table, columns, model.SchemaOrmDrizzle).Suggestion
	case model.SchemaOrmTypeorm:
		if len(columns) == 1 {
			suggestion = "@Index('" + name + "')"
		} else {
			suggestion = "@Index('" + name + "', [" + quoted(columns) + "])"
		}
	case model.SchemaOrmSequelize:
		suggestion = "{ name: '" + name + "', fields: [" + quoted(columns) + "] }"
	case model.SchemaOrmMongoose:
		schemaName := "schema"
		if table.SchemaName != "" {
			schemaName = table.SchemaName
		}
		keys := make([]string, len(columns))
		for index, column := range columns {
			keys[index] = column + ": 1"
		}
		suggestion = schemaName + ".index({ " + strings.Join(keys, ", ") + " }, { name: '" + name + "' })"
	case model.SchemaOrmSQL:
		suggestion = sql
	default:
		panic(errors.New("snippets[orm] is not a function"))
	}
	where := PlaceIn(currentDirectory, table)
	var target string
	switch orm {
	case model.SchemaOrmPrisma:
		target = "Add `" + suggestion + "` to model `" + table.Name + "` (" + where + ")"
	case model.SchemaOrmDrizzle:
		target = "Add `" + suggestion + "` to the indexes of table `" + table.Name + "` (" + where + ")"
	case model.SchemaOrmTypeorm:
		if len(columns) == 1 {
			target = "Add `" + suggestion + "` to the `" + columns[0] + "` property of entity `" + table.Name + "` (" + where + ")"
		} else {
			target = "Add `" + suggestion + "` to entity `" + table.Name + "` (" + where + ")"
		}
	case model.SchemaOrmSequelize:
		target = "Add `" + suggestion + "` to the `indexes` of model `" + table.Name + "` (" + where + ")"
	case model.SchemaOrmMongoose:
		target = "Add `" + suggestion + "` (" + where + ")"
	case model.SchemaOrmSQL:
		target = "Create it with `" + suggestion + "`"
	}
	ddl := ""
	if !(orm == model.SchemaOrmSQL || info.Dialect == "mongo" || info.Dialect == "") {
		ddl = "; on a live database build it with `" + sql + "`"
	}
	return IndexFixText{Suggestion: suggestion, Text: target + ddl + "."}
}

// NonLeadingIndex is nil where TypeScript returns undefined.
func NonLeadingIndex(table *model.SchemaTable, column string) *NonLeadingIndexMatch {
	names := LowerNames(table, column)
	for indexPosition := range table.Indexes {
		index := &table.Indexes[indexPosition]
		if index.Method != "btree" || index.Predicate != "" {
			continue
		}
		position := -1
		for keyPosition, key := range index.Keys {
			if key.Column != "" && names.Has(jskit.ToLowerCase(key.Column)) {
				position = keyPosition
				break
			}
		}
		if position > 0 {
			return &NonLeadingIndexMatch{Index: index, Position: position}
		}
	}
	return nil
}

func IndexLabel(index IndexSummary) string {
	if index.Name != "" {
		return "`" + index.Name + "`"
	}
	labels := make([]string, len(index.Keys))
	for position, key := range index.Keys {
		column := key.Column
		if column == "" {
			column = "undefined"
		}
		labels[position] = "`" + column + "`"
	}
	return "the index on (" + strings.Join(labels, ", ") + ")"
}

// lastLabel is `labels.at(-1)` templated into a string: an empty list gives "undefined".
func lastLabel(labels []string) string {
	if len(labels) == 0 {
		return "undefined"
	}
	return labels[len(labels)-1]
}

// leadingLabels is `labels.slice(0, -1).join(', ')`.
func leadingLabels(labels []string) string {
	if len(labels) == 0 {
		return ""
	}
	return strings.Join(labels[:len(labels)-1], ", ")
}

func FilterObservation(info *TableInfo, columns []string) string {
	labels := make([]string, len(columns))
	for position, column := range columns {
		labels[position] = "`" + info.Table.Name + "." + column + "`"
	}
	if len(columns) == 1 {
		if partial := NonLeadingIndex(info.Table, columns[0]); partial != nil {
			label := IndexLabel(IndexSummary{Name: partial.Index.Name, Keys: summaryKeys(partial.Index.Keys)})
			return labels[0] + " is filtered here but is only the " + Ordinal(partial.Position+1) + " column of " + label
		}
		return labels[0] + " is filtered here and no index starts with it"
	}
	return leadingLabels(labels) + " and " + lastLabel(labels) + " are filtered here and no index starts with any of them"
}

// summaryKeys is the keys of an index as IndexSummary reads them.
func summaryKeys(keys []model.SchemaIndexKey) []IndexSummaryKey {
	summary := make([]IndexSummaryKey, len(keys))
	for position, key := range keys {
		summary[position] = IndexSummaryKey{Column: key.Column}
	}
	return summary
}

func LabelList(columns []string) string {
	labels := make([]string, len(columns))
	for position, column := range columns {
		labels[position] = "`" + column + "`"
	}
	if len(labels) == 1 {
		return labels[0]
	}
	return leadingLabels(labels) + " and " + lastLabel(labels)
}

// IsParentReference: a declared foreign key, or a column named like one (`storeId`, `school_id`) when the model
// declares none.
func IsParentReference(table *model.SchemaTable, column string) bool {
	declared := columnOf(table, column)
	if declared != nil && declared.ForeignKey != nil {
		return true
	}
	if parentReferenceName.Test(column) {
		return true
	}
	return declared != nil && declared.DbName != "" && parentReferenceName.Test(declared.DbName)
}

// IndexedColumns are the columns the suggested index keys on. A foreign key already narrows the rows to one parent's,
// so when the filter has one the index keys on the foreign keys alone, not also on wide or barely selective columns.
func IndexedColumns(info *TableInfo, filtered []string) []string {
	foreignKeys := []string{}
	for _, column := range filtered {
		if IsParentReference(info.Table, column) {
			foreignKeys = append(foreignKeys, column)
		}
	}
	if len(foreignKeys) > 0 {
		return foreignKeys
	}
	return filtered
}

// InfoOf panics (TypeScript throws) when the table has no information.
func InfoOf(infos *jskit.Map[*model.SchemaTable, *TableInfo], table *model.SchemaTable) *TableInfo {
	info, found := infos.Get(table)
	if !found || info == nil {
		panic(errors.New("No table information for " + table.Name))
	}
	return info
}

func HasPatternIndex(info *TableInfo, column string) bool {
	if schema.PatternIndex(info.Table, column, false) {
		return true
	}
	if info.Migration == nil {
		return false
	}
	for _, name := range LowerNames(info.Table, column).Values() {
		if info.Migration.PatternColumns.Has(name) {
			return true
		}
	}
	return false
}

func HasExpressionIndex(info *TableInfo, condition IndexProbe) bool {
	if migrationMentions(info, condition.Column) {
		return true
	}
	if info.Migration != nil {
		for _, name := range LowerNames(info.Table, condition.Column).Values() {
			if info.Migration.ExpressionColumns.Has(name) {
				return true
			}
		}
	}
	if condition.Expression == "" {
		return false
	}
	return schema.ExpressionIndex(info.Table, condition.Expression) || schema.ExpressionIndex(info.Table, "("+condition.Expression+")")
}
