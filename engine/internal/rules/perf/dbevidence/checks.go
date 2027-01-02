// Catalog checks and planFinding from lib/performance/db/plan-estimates.ts.
package dbevidence

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const (
	sizeGateRows        = 10_000
	minimumStatsAgeDays = 7
	heavyScanMultiple   = 10
	maxIdentifierLength = 63
	bytesPerKilobyte    = 1024
)

const partitionedBuildNote = " The table is partitioned, so the index cannot be built concurrently: this statement builds it on every " +
	"partition and blocks writes until it finishes. To avoid that, create it ON ONLY the parent, build each " +
	"partition's index concurrently and attach it with ALTER INDEX ... ATTACH PARTITION."

// indexKey is one IndexKey; nil fields are absent.
type indexKey struct {
	column, expression, opclass, direction, semantics *string
	fullMysqlColumn                                   bool
}

type indexModel struct {
	name            string
	keys            []indexKey
	unique, primary bool
	method          string
	backsConstraint bool
	protected       bool
	notUsable       bool // usable === false
	mysqlVisible    bool // Only explicit visibility proves that MySQL can use this index.
	notComparable   bool // duplicateComparable === false
	neverScanned    bool // scans === 0
	sizeBytes       *float64
	predicate       string
}

type foreignKeyModel struct {
	name            string
	columns         []string
	referencesTable string
}

type tableModel struct {
	key                                    string
	schema, name                           string
	rowEstimate, sizeBytes                 *float64
	seqScan, seqTupRead, idxScan, liveRows *float64
	partitioned                            bool
	columns                                []string
	indexes                                []*indexModel
	foreignKeys                            []foreignKeyModel
}

// schemaModel is a SchemaModel: tables in insertion order.
type schemaModel []*tableModel

// InspectCatalog checks an ordered schema from a live database session. The
// driver uses qualified table names as keys, so JSON preserves catalog order.
func InspectCatalog(document any) ([]*rule.Finding, error) {
	if memberOf(document, "engine") == "mongo" {
		return inspectMongoCatalog(document)
	}
	tables, ok := asRecord(memberOf(document, "tables"))
	if !ok {
		return nil, errors.New("expected database catalog tables")
	}
	model := make(schemaModel, 0, tables.Len())
	tables.Each(func(key string, table any) {
		model = append(model, decodeTable(key, table))
	})
	switch memberOf(document, "engine") {
	case "postgres":
		return postgresCatalogFindings(model, optionalNumber(member(document, "statsAgeDays")))
	case "mysql":
		unused := recordRows(memberOf(document, "unusedIndexes"))
		redundant := recordRows(memberOf(document, "redundantIndexes"))
		return mysqlCatalogFindings(model, unused, redundant, optionalNumber(member(document, "uptimeDays"))), nil
	default:
		return nil, errors.New("unknown database catalog engine")
	}
}

func optionalNumber(value any, present bool) *float64 {
	if !present {
		return nil
	}
	number := toNumber(value, true)
	return &number
}

func optionalString(value any, present bool) *string {
	if !present || value == nil {
		return nil
	}
	text := jsString(value, true)
	return &text
}

func stringList(value any) []string {
	items, _ := value.([]any)
	result := make([]string, len(items))
	for index, item := range items {
		result[index] = jsString(item, true)
	}
	return result
}

func decodeIndex(value any) *indexModel {
	object, _ := asRecord(value)
	index := &indexModel{
		name:            jsString(member(object, "name")),
		unique:          truthy(memberOf(object, "unique")),
		primary:         truthy(memberOf(object, "primary")),
		method:          jsString(member(object, "method")),
		backsConstraint: truthy(memberOf(object, "backsConstraint")),
		protected:       truthy(memberOf(object, "protected")),
		notUsable:       memberOf(object, "usable") == false,
		mysqlVisible:    memberOf(object, "usable") == true,
		notComparable:   memberOf(object, "duplicateComparable") == false,
		neverScanned:    strictEqual(memberOf(object, "scans"), 0.0),
		sizeBytes:       optionalNumber(member(object, "sizeBytes")),
	}
	if predicate, ok := memberOf(object, "predicate").(string); ok {
		index.predicate = predicate
	}
	keys, _ := memberOf(object, "keys").([]any)
	for _, raw := range keys {
		prefixLength, recorded := member(raw, "prefixLength")
		index.keys = append(index.keys, indexKey{
			fullMysqlColumn: recorded && prefixLength == nil,
			column:          optionalString(member(raw, "column")),
			expression:      optionalString(member(raw, "expression")),
			opclass:         optionalString(member(raw, "opclass")),
			direction:       optionalString(member(raw, "direction")),
			semantics:       optionalString(member(raw, "semantics")),
		})
	}
	return index
}

func decodeTable(key string, value any) *tableModel {
	object, _ := asRecord(value)
	table := &tableModel{
		key:         key,
		schema:      jsString(member(object, "schema")),
		name:        jsString(member(object, "name")),
		rowEstimate: optionalNumber(member(object, "rowEstimate")),
		sizeBytes:   optionalNumber(member(object, "sizeBytes")),
		seqScan:     optionalNumber(member(object, "seqScan")),
		seqTupRead:  optionalNumber(member(object, "seqTupRead")),
		idxScan:     optionalNumber(member(object, "idxScan")),
		liveRows:    optionalNumber(member(object, "liveTuples")),
		partitioned: truthy(memberOf(object, "partitioned")),
		columns:     stringList(memberOf(object, "columns")),
	}
	indexes, _ := memberOf(object, "indexes").([]any)
	for _, raw := range indexes {
		table.indexes = append(table.indexes, decodeIndex(raw))
	}
	foreignKeys, _ := memberOf(object, "foreignKeys").([]any)
	for _, raw := range foreignKeys {
		table.foreignKeys = append(table.foreignKeys, foreignKeyModel{
			name:            jsString(member(raw, "name")),
			columns:         stringList(memberOf(raw, "columns")),
			referencesTable: jsString(member(memberOf(raw, "references"), "table")),
		})
	}
	return table
}

func decodeSchemaModel(value any) (schemaModel, error) {
	entries, ok := value.(entryList)
	if !ok {
		return nil, errors.New("expected a recorded SchemaModel map")
	}
	model := make(schemaModel, 0, len(entries))
	for _, entry := range entries {
		model = append(model, decodeTable(jsString(entry.key, true), entry.value))
	}
	return model, nil
}

func formatCount(value float64) string {
	return jskit.ToLocaleString(jskit.Round(value))
}

func formatBytes(bytes float64) string {
	units := []string{"bytes", "kB", "MB", "GB", "TB"}
	value := bytes
	unit := 0
	for value >= bytesPerKilobyte && unit < len(units)-1 {
		value /= bytesPerKilobyte
		unit++
	}
	if unit == 0 {
		return jskit.NumberToString(value) + " " + units[unit]
	}
	return jskit.ToFixed(value, 1) + " " + units[unit]
}

func formatDays(days float64) string {
	if days < 1 {
		return "less than a day"
	}
	whole := math.Floor(days)
	suffix := "s"
	if whole == 1 {
		suffix = ""
	}
	return formatCount(whole) + " day" + suffix
}

func sinceEvent(days *float64, event string) string {
	switch {
	case days == nil:
		return "since " + event
	case *days < 1:
		return "since " + event + " less than a day ago"
	}
	return "in the " + formatDays(*days) + " since " + event
}

func quoteIdent(identifier string) (string, error) {
	if identifier == "" || strings.ContainsRune(identifier, 0) {
		return "", errors.New("Invalid identifier.")
	}
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`, nil
}

func quoteDottedPart(name string) (string, error) {
	if strings.ContainsAny(name, `."`) {
		return quoteIdent(name)
	}
	return name, nil
}

// postgresTableKey quotes a component only when it could be read as several components or as a quoted name.
func postgresTableKey(schema string, name string) (string, error) {
	quotedSchema, err := quoteDottedPart(schema)
	if err != nil {
		return "", err
	}
	quotedName, err := quoteDottedPart(name)
	if err != nil {
		return "", err
	}
	return quotedSchema + "." + quotedName, nil
}

func qualified(schema string, name string) (string, error) {
	quotedSchema, err := quoteIdent(schema)
	if err != nil {
		return "", err
	}
	quotedName, err := quoteIdent(name)
	if err != nil {
		return "", err
	}
	return quotedSchema + "." + quotedName, nil
}

func identifierPrefix(value string, byteLimit int) string {
	var prefix strings.Builder
	for _, character := range value {
		byteLimit -= len(string(character))
		if byteLimit < 0 {
			break
		}
		prefix.WriteRune(character)
	}
	return prefix.String()
}

func generatedIndexName(table string, columns []string, taken map[string]bool) string {
	base := table + "_" + strings.Join(columns, "_") + "_idx"
	name := identifierPrefix(base, maxIdentifierLength)
	for suffix := 1; taken[name]; suffix++ {
		text := strconv.Itoa(suffix)
		name = identifierPrefix(base, maxIdentifierLength-len(text)) + text
	}
	return name
}

// createIndexSql names the index after PostgreSQL's own default; a partitioned parent refuses CONCURRENTLY.
func createIndexSql(table *tableModel, columns []string, taken map[string]bool) (string, error) {
	indexName := generatedIndexName(table.name, columns, taken)
	taken[indexName] = true
	name, err := quoteIdent(indexName)
	if err != nil {
		return "", err
	}
	create := "CREATE INDEX CONCURRENTLY"
	if table.partitioned {
		create = "CREATE INDEX"
	}
	target, err := qualified(table.schema, table.name)
	if err != nil {
		return "", err
	}
	quotedColumns := make([]string, len(columns))
	for position, column := range columns {
		if quotedColumns[position], err = quoteIdent(column); err != nil {
			return "", err
		}
	}
	return create + " " + name + " ON " + target + " (" + strings.Join(quotedColumns, ", ") + ");", nil
}

func sizeNote(table *tableModel) string {
	if table.rowEstimate == nil {
		return "Table size is unknown (not yet analyzed)."
	}
	return "Table has about " + formatCount(*table.rowEstimate) + " rows (estimated from planner statistics)."
}

func setSizeGate(finding *rule.Finding, table *tableModel) {
	if table.rowEstimate == nil || *table.rowEstimate >= sizeGateRows {
		return
	}
	finding.Set("contextualReason", "Table has about "+formatCount(*table.rowEstimate)+" rows (estimated), below the "+formatCount(sizeGateRows)+"-row threshold.")
}

func servesLookupsOn(index *indexModel, columns []string) bool {
	if index.notUsable || index.predicate != "" || index.method != "btree" || len(index.keys) < len(columns) {
		return false
	}
	leading := map[string]bool{}
	for _, key := range index.keys[:len(columns)] {
		if key.column != nil {
			leading[*key.column] = true
		}
	}
	for _, column := range columns {
		if !leading[column] {
			return false
		}
	}
	return true
}

func backtickList(columns []string) string {
	quoted := make([]string, len(columns))
	for position, column := range columns {
		quoted[position] = "`" + column + "`"
	}
	return strings.Join(quoted, ", ")
}

func anyServesLookupsOn(indexes []*indexModel, columns []string) bool {
	for _, index := range indexes {
		if servesLookupsOn(index, columns) {
			return true
		}
	}
	return false
}

func unindexedForeignKeys(model schemaModel) ([]*rule.Finding, error) {
	reserved := map[string]map[string]bool{}
	for _, table := range model {
		names := reserved[table.schema]
		if names == nil {
			names = map[string]bool{}
			reserved[table.schema] = names
		}
		names[table.name] = true
		for _, index := range table.indexes {
			names[index.name] = true
		}
	}
	findings := []*rule.Finding{}
	for _, table := range model {
		for _, foreignKey := range table.foreignKeys {
			if anyServesLookupsOn(table.indexes, foreignKey.columns) {
				continue
			}
			fix, err := createIndexSql(table, foreignKey.columns, reserved[table.schema])
			if err != nil {
				return nil, err
			}
			target, err := postgresTableKey(table.schema, table.name)
			if err != nil {
				return nil, err
			}
			message := "Foreign key `" + foreignKey.name + "` (" + backtickList(foreignKey.columns) + ") references `" + foreignKey.referencesTable + "` and no " +
				"index starts with it, so joins on it scan `" + table.name + "` and every delete or key update on the " +
				"referenced table scans it too. Add `" + fix + "` " + sizeNote(table)
			if table.partitioned {
				message += partitionedBuildNote
			}
			finding := rule.EmptyFinding().
				Set("target", target).
				Set("ruleId", "db-unindexed-foreign-key").
				Set("message", message).
				Set("suggestion", fix)
			setSizeGate(finding, table)
			findings = append(findings, finding)
		}
	}
	return findings, nil
}

func isRemovable(index *indexModel) bool {
	return !index.notUsable && !index.protected && !index.unique && !index.primary && !index.backsConstraint
}

func dropIndexSql(table *tableModel, index *indexModel) (string, error) {
	target, err := qualified(table.schema, index.name)
	if err != nil {
		return "", err
	}
	return "DROP INDEX CONCURRENTLY " + target + ";", nil
}

func statsReason(days *float64, describe func(period string) string) (string, bool) {
	if days != nil && !(*days < minimumStatsAgeDays) {
		return "", false
	}
	period := "an unknown period"
	if days != nil {
		period = formatDays(*days)
	}
	return describe(period), true
}

func unusedIndexes(model schemaModel, statsAgeDays *float64) ([]*rule.Finding, error) {
	findings := []*rule.Finding{}
	for _, table := range model {
		for _, index := range table.indexes {
			if !index.neverScanned || !isRemovable(index) {
				continue
			}
			fix, err := dropIndexSql(table, index)
			if err != nil {
				return nil, err
			}
			target, err := postgresTableKey(table.schema, table.name)
			if err != nil {
				return nil, err
			}
			size := " It"
			if index.sizeBytes != nil {
				size = " It takes " + formatBytes(*index.sizeBytes) + " (measured) and"
			}
			finding := rule.EmptyFinding().
				Set("target", target).
				Set("ruleId", "db-unused-index").
				Set("message", "Index `"+index.name+"` on `"+table.name+"` was scanned 0 times (measured) "+sinceEvent(statsAgeDays, "statistics were reset")+" on this server; "+
					"replicas keep their own counters and are not counted."+size+" slows every write to the table. "+
					"If no replica uses it, drop it: `"+fix+"`").
				Set("suggestion", fix)
			if reason, ok := statsReason(statsAgeDays, func(period string) string {
				return "Statistics cover " + period + ", less than 7 days; weekly or monthly jobs may still use this index."
			}); ok {
				finding.Set("contextualReason", reason)
			}
			findings = append(findings, finding)
		}
	}
	return findings, nil
}

func sameIndexKey(left, right indexKey) bool {
	equal := func(first, second *string) bool {
		return first == second || first != nil && second != nil && *first == *second
	}
	direction := func(value *string) string {
		if value == nil {
			return "asc"
		}
		return *value
	}
	return equal(left.column, right.column) &&
		equal(left.expression, right.expression) &&
		equal(left.opclass, right.opclass) &&
		direction(left.direction) == direction(right.direction) &&
		equal(left.semantics, right.semantics)
}

func isPrefix(shorter *indexModel, longer *indexModel) bool {
	for position, key := range shorter.keys {
		if position >= len(longer.keys) || !sameIndexKey(key, longer.keys[position]) {
			return false
		}
	}
	return true
}

func describeKeys(index *indexModel) string {
	parts := make([]string, len(index.keys))
	for position, key := range index.keys {
		label := "undefined"
		if key.column != nil {
			label = *key.column
		} else if key.expression != nil {
			label = *key.expression
		}
		parts[position] = "`" + label + "`"
	}
	return strings.Join(parts, ", ")
}

// redundantPair returns the redundant index and the one kept; identical indexes keep the one a constraint needs.
func redundantPair(first *indexModel, second *indexModel) (*indexModel, *indexModel) {
	for _, index := range []*indexModel{first, second} {
		if index.notComparable || index.notUsable {
			return nil, nil
		}
	}
	if first.method != second.method || first.predicate != second.predicate {
		return nil, nil
	}
	if len(first.keys) == len(second.keys) {
		switch {
		case !isPrefix(first, second):
			return nil, nil
		case isRemovable(second):
			return second, first
		case isRemovable(first):
			return first, second
		}
		return nil, nil
	}
	if first.method != "btree" {
		return nil, nil
	}
	shorter, longer := second, first
	if len(first.keys) < len(second.keys) {
		shorter, longer = first, second
	}
	if isRemovable(shorter) && isPrefix(shorter, longer) {
		return shorter, longer
	}
	return nil, nil
}

func tableDuplicateIndexes(table *tableModel) ([]*rule.Finding, error) {
	var findings []*rule.Finding
	reported := map[string]bool{}
	for position, first := range table.indexes {
		for _, second := range table.indexes[position+1:] {
			redundant, kept := redundantPair(first, second)
			if redundant == nil || reported[redundant.name] {
				continue
			}
			reported[redundant.name] = true
			fix, err := dropIndexSql(table, redundant)
			if err != nil {
				return nil, err
			}
			target, err := postgresTableKey(table.schema, table.name)
			if err != nil {
				return nil, err
			}
			relation := "is a leading prefix of"
			if len(redundant.keys) == len(kept.keys) {
				relation = "has the same keys as"
			}
			findings = append(findings, rule.EmptyFinding().
				Set("target", target).
				Set("ruleId", "db-duplicate-index").
				Set("message", "Index `"+redundant.name+"` ("+describeKeys(redundant)+") "+relation+" `"+kept.name+"` "+
					"("+describeKeys(kept)+"), which serves the same lookups, so it only slows writes. Drop it: `"+fix+"`").
				Set("suggestion", fix))
		}
	}
	return findings, nil
}

func seqScanHeavyTables(model schemaModel, statsAgeDays *float64) ([]*rule.Finding, error) {
	findings := []*rule.Finding{}
	for _, table := range model {
		if table.seqScan == nil || table.seqTupRead == nil || table.liveRows == nil {
			continue
		}
		seqScan, seqTupRead, liveRows := *table.seqScan, *table.seqTupRead, *table.liveRows
		idxScan := 0.0
		if table.idxScan != nil {
			idxScan = *table.idxScan
		}
		if liveRows < sizeGateRows || seqScan <= idxScan || seqTupRead < heavyScanMultiple*liveRows {
			continue
		}
		target, err := postgresTableKey(table.schema, table.name)
		if err != nil {
			return nil, err
		}
		findings = append(findings, rule.EmptyFinding().
			Set("target", target).
			Set("ruleId", "db-seq-scan-heavy-table").
			Set("message", "`"+table.name+"` had "+formatCount(seqScan)+" sequential scans reading "+formatCount(seqTupRead)+" rows "+
				"against "+formatCount(idxScan)+" index scans "+sinceEvent(statsAgeDays, "statistics were reset")+" (measured counters), and holds about "+
				formatCount(liveRows)+" live rows (estimated). Index the columns its frequent queries filter on; "+
				"enable pg_stat_statements or pass `--queries` so `db` can name them."))
	}
	return findings, nil
}

// postgresCatalogFindings reports unindexed foreign keys, unused and duplicate indexes and scan-heavy tables.
func postgresCatalogFindings(model schemaModel, statsAgeDays *float64) ([]*rule.Finding, error) {
	findings, err := unindexedForeignKeys(model)
	if err != nil {
		return nil, err
	}
	unused, err := unusedIndexes(model, statsAgeDays)
	if err != nil {
		return nil, err
	}
	findings = append(findings, unused...)
	for _, table := range model {
		duplicates, err := tableDuplicateIndexes(table)
		if err != nil {
			return nil, err
		}
		findings = append(findings, duplicates...)
	}
	heavy, err := seqScanHeavyTables(model, statsAgeDays)
	if err != nil {
		return nil, err
	}
	return append(findings, heavy...), nil
}

func mysqlQuote(identifier string) string {
	return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
}

func mysqlDropIndexSql(table *tableModel, indexName string) string {
	return "ALTER TABLE " + mysqlQuote(table.name) + " DROP INDEX " + mysqlQuote(indexName) + ", ALGORITHM=INPLACE, LOCK=NONE;"
}

func removableMysqlIndex(tables map[string]*tableModel, row record, nameKey string) (*tableModel, *indexModel) {
	table := tables[jsString(member(row, "schema_name"))+"."+jsString(member(row, "table_name"))]
	if table == nil {
		return nil, nil
	}
	wanted := memberOf(row, nameKey)
	for _, index := range table.indexes {
		if strictEqual(index.name, wanted) {
			if index.unique || index.primary || !index.mysqlVisible {
				return nil, nil
			}
			return table, index
		}
	}
	return nil, nil
}

// Only an explicit SQL NULL in SUB_PART proves a full column. A truncated
// trailing column is irrelevant to the coverage of earlier columns.
func fullMysqlPrefix(index *indexModel, count int) bool {
	if count == 0 || len(index.keys) < count || index.method != "btree" || !index.mysqlVisible {
		return false
	}
	for _, key := range index.keys[:count] {
		if key.column == nil || !key.fullMysqlColumn {
			return false
		}
	}
	return true
}

func mysqlCovers(candidate, dominant *indexModel) bool {
	return dominant != candidate && !dominant.notComparable && dominant.predicate == "" &&
		fullMysqlPrefix(dominant, len(candidate.keys)) && isPrefix(candidate, dominant)
}

func mysqlDominant(table *tableModel, candidate *indexModel, name any) *indexModel {
	for _, dominant := range table.indexes {
		if strictEqual(dominant.name, name) && mysqlCovers(candidate, dominant) {
			return dominant
		}
	}
	return nil
}

// InnoDB requires the foreign key columns in order at the start of an index.
// Its key checks do not count as reads, so every supporting index may look unused.
func matchesMysqlForeignKey(index *indexModel, columns []string) bool {
	if !servesLookupsOn(index, columns) {
		return false
	}
	for position, column := range columns {
		if key := index.keys[position]; key.column == nil || *key.column != column {
			return false
		}
	}
	return true
}

func mysqlIndexDrops(tables map[string]*tableModel, unusedRows, redundantRows []record) (map[*indexModel]bool, map[*indexModel]*indexModel) {
	drops := make(map[*indexModel]bool)
	for _, row := range unusedRows {
		if _, index := removableMysqlIndex(tables, row, "index_name"); index != nil {
			drops[index] = true
		}
	}
	covers := make(map[*indexModel]*indexModel)
	dominants := make(map[*indexModel]bool)
	for _, row := range redundantRows {
		table, index := removableMysqlIndex(tables, row, "redundant_index_name")
		if index == nil {
			continue
		}
		if dominant := mysqlDominant(table, index, memberOf(row, "dominant_index_name")); dominant != nil {
			drops[index] = true
			covers[index] = dominant
			dominants[dominant] = true
		}
	}

	// A drop from either list cannot serve as another drop's replacement.
	for _, table := range tables {
		for _, foreignKey := range table.foreignKeys {
			keepMysqlForeignKeyIndex(table, foreignKey.columns, drops)
		}
	}
	// A dominant index can itself be unused or redundant. For a chain of
	// prefixes, retain a verified cover and cite the index that will remain.
	for _, row := range redundantRows {
		table, index := removableMysqlIndex(tables, row, "redundant_index_name")
		keep := covers[index]
		if !drops[index] || !drops[keep] {
			continue
		}
		for _, other := range table.indexes {
			if (!other.primary && !dominants[other]) || !mysqlCovers(index, other) {
				continue
			}
			if !drops[other] {
				keep = other
				break
			}
			if len(other.keys) > len(keep.keys) || len(other.keys) == len(keep.keys) && other.name < keep.name {
				keep = other
			}
		}
		delete(drops, keep)
		covers[index] = keep
	}
	return drops, covers
}

func keepMysqlForeignKeyIndex(table *tableModel, columns []string, drops map[*indexModel]bool) {
	var keep *indexModel
	var unverified []*indexModel
	for _, index := range table.indexes {
		if !matchesMysqlForeignKey(index, columns) {
			continue
		}
		if !fullMysqlPrefix(index, len(columns)) {
			unverified = append(unverified, index)
			continue
		}
		if !drops[index] {
			return
		}
		// Keep the wider index that also serves shorter prefixes. Break ties by name.
		if keep == nil || len(index.keys) > len(keep.keys) ||
			(len(index.keys) == len(keep.keys) && index.name < keep.name) {
			keep = index
		}
	}
	if keep != nil {
		delete(drops, keep)
		return
	}
	// A legacy snapshot cannot say which of the matching indexes backs the constraint.
	for _, index := range unverified {
		delete(drops, index)
	}
}

func recordRows(value any) []record {
	items, _ := value.([]any)
	rows := make([]record, 0, len(items))
	for _, item := range items {
		row, _ := asRecord(item)
		rows = append(rows, row)
	}
	return rows
}

func mysqlCatalogFindings(model schemaModel, unusedRows []record, redundantRows []record, uptimeDays *float64) []*rule.Finding {
	findings := []*rule.Finding{}
	if len(unusedRows) == 0 && len(redundantRows) == 0 {
		return findings
	}
	tables := make(map[string]*tableModel, len(model))
	for _, table := range model {
		tables[table.key] = table
	}
	drops, covers := mysqlIndexDrops(tables, unusedRows, redundantRows)
	for _, row := range unusedRows {
		table, index := removableMysqlIndex(tables, row, "index_name")
		if !drops[index] || covers[index] != nil {
			continue
		}
		fix := mysqlDropIndexSql(table, index.name)
		finding := rule.EmptyFinding().
			Set("target", table.schema+"."+table.name).
			Set("ruleId", "db-unused-index").
			Set("message", "Index `"+index.name+"` on `"+table.name+"` had 0 reads (measured by performance_schema) "+
				sinceEvent(uptimeDays, "the server started")+"; replicas keep their own counters and are not counted. It slows every write to the table. "+
				"If no replica uses it, drop it: `"+fix+"`").
			Set("suggestion", fix)
		if reason, ok := statsReason(uptimeDays, func(period string) string {
			return "The server has run for " + period + ", less than 7 days; weekly or monthly jobs may still use this index."
		}); ok {
			finding.Set("contextualReason", reason)
		}
		findings = append(findings, finding)
	}
	for _, row := range redundantRows {
		table, index := removableMysqlIndex(tables, row, "redundant_index_name")
		keep := covers[index]
		if !drops[index] || keep == nil {
			continue
		}
		delete(covers, index)
		coverage := "`" + keep.name + "`"
		if strictEqual(keep.name, memberOf(row, "dominant_index_name")) {
			coverage += " (" + jsString(member(row, "dominant_index_columns")) + ")"
		}
		fix := mysqlDropIndexSql(table, index.name)
		findings = append(findings, rule.EmptyFinding().
			Set("target", table.schema+"."+table.name).
			Set("ruleId", "db-duplicate-index").
			Set("message", "Index `"+jsString(member(row, "redundant_index_name"))+"` ("+jsString(member(row, "redundant_index_columns"))+") is covered by "+
				coverage+", which serves the same lookups, so it "+
				"only slows writes. Drop it: `"+fix+"`").
			Set("suggestion", fix))
	}
	return findings
}

func plannerCost(value any) float64 {
	cost, ok := numberOf(value)
	if !ok || cost < 0 || math.IsInf(cost, 0) {
		return math.NaN()
	}
	return cost
}

// Preserve a small difference when rounding would display equal costs.
func estimatedCosts(hypothetical any) (float64, float64) {
	before := plannerCost(memberOf(hypothetical, "before"))
	after := plannerCost(memberOf(hypothetical, "after"))
	if before != after && jskit.Round(before) == jskit.Round(after) {
		return before, after
	}
	return jskit.Round(before), jskit.Round(after)
}

func formatCost(cost float64) string {
	if math.Trunc(cost) != cost {
		return jskit.NumberToString(cost)
	}
	return jskit.ToLocaleStringMax(cost, 0)
}

// PlanFinding is one finding per scanned table of a statement; hypothetical is the HypoPG result and measured the
// --measure impact.
func PlanFinding(document any) (*rule.Finding, error) {
	input, ok := asRecord(document)
	if !ok {
		return nil, errors.New("expected a plan finding input")
	}
	candidate := memberOf(input, "candidate")
	table, ok := asRecord(memberOf(candidate, "table"))
	if !ok {
		return nil, errors.New("expected a plan candidate table")
	}
	schema, name := jsString(member(table, "schema")), jsString(member(table, "name"))
	tableKey, err := postgresTableKey(schema, name)
	if err != nil {
		return nil, err
	}
	columns := backtickList(stringList(memberOf(candidate, "columns")))
	subject := jsString(member(input, "subject"))
	columnNames := stringList(memberOf(candidate, "columns"))
	taken := map[string]bool{}
	for _, name := range stringList(memberOf(input, "takenNames")) {
		taken[name] = true
	}
	partitioned := truthy(memberOf(table, "partitioned"))
	fix, err := createIndexSql(&tableModel{schema: schema, name: name, partitioned: partitioned}, columnNames, taken)
	if err != nil {
		return nil, err
	}
	rows := jskit.ToLocaleString(jskit.Round(toNumber(member(table, "rowEstimate"))))
	scan := subject + " plans a sequential scan of `" + tableKey + "` (about " + rows + " rows, estimated) filtering on " + columns + "."
	measured, hasMeasured := input.Get("measured")
	hasMeasured = hasMeasured && truthy(measured)
	hypothetical, hasHypothetical := input.Get("hypothetical")
	hasHypothetical = hasHypothetical && truthy(hypothetical)
	used := hasHypothetical && truthy(memberOf(hypothetical, "used"))
	finding := rule.EmptyFinding()
	if location, ok := asRecord(memberOf(input, "location")); ok {
		location.Each(func(key string, value any) { finding.Set(key, jsonValue(value)) })
	} else {
		finding.Set("target", tableKey)
	}
	if hasMeasured && toNumber(member(measured, "after")) >= toNumber(member(measured, "before")) {
		return finding.Set("ruleId", "db-slow-query-plan").
			Set("message", scan+" Building the index in a rolled-back transaction did not reduce the median execution time.").
			Set("impact", jsonValue(measured)), nil
	}
	var advice string
	var estimate *rule.Object
	switch {
	case hasMeasured:
		advice = " Building the index inside a rolled-back transaction on this database confirmed the gain. Add it: `" + fix + "`"
	case used:
		before, after := estimatedCosts(hypothetical)
		estimate = rule.NewObject().
			Set("kind", "estimated").
			Set("before", finite(before)).
			Set("after", finite(after)).
			Set("unit", "planner cost").
			Set("method", "HypoPG hypothetical index, planner cost estimate")
		unknown := math.IsNaN(before) || math.IsNaN(after)
		if unknown || after >= before {
			reason := "the estimated cost did not decrease"
			if unknown {
				reason = "the estimated cost comparison is unavailable"
			}
			return finding.Set("ruleId", "db-slow-query-plan").
				Set("message", scan+" HypoPG selected the hypothetical index, but "+reason+".").
				Set("impact", estimate), nil
		}
		advice = " With a hypothetical `" + fix + "` the planner switches to it (cost " + formatCost(before) + " -> " +
			formatCost(after) + ", estimated by HypoPG). Add it."
	case hasHypothetical:
		return finding.Set("ruleId", "db-slow-query-plan").
			Set("message", scan+" The planner did not select the hypothetical index (HypoPG)."), nil
	default:
		return finding.Set("ruleId", "db-slow-query-plan").
			Set("message", scan+" Check whether an index would help with HypoPG or `--measure` on staging."), nil
	}
	finding.Set("ruleId", "db-missing-index").Set("message", scan+advice).Set("suggestion", fix)
	switch {
	case hasMeasured:
		finding.Set("impact", jsonValue(measured))
	case used:
		finding.Set("impact", estimate)
	}
	return finding, nil
}
