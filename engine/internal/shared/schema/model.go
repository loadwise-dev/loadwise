package schema

import (
	"errors"
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// TableInit is the TableInit of the TypeScript. An empty string stands for an omitted string, and a nil pointer for an
// omitted number.
type TableInit struct {
	Name        string
	DbName      string
	Dialect     string
	File        string
	Line        *int
	Column      *int
	RowEstimate *int
}

// ColumnInit is the ColumnInit of the TypeScript.
type ColumnInit struct {
	Name       string
	DbName     string
	Type       string
	File       string
	Line       *int
	Column     *int
	ForeignKey *model.ColumnForeignKey
}

// IndexInit is the IndexInit of the TypeScript.
type IndexInit struct {
	Name      string
	Keys      []model.SchemaIndexKey
	Unique    bool
	Primary   bool
	Method    string
	Predicate string
	File      string
	Line      *int
}

// AllDefined is allDefined: true when no entry is undefined (nil); callers then read the entries as values.
func AllDefined[Item any](items []*Item) bool {
	for _, item := range items {
		if item == nil {
			return false
		}
	}
	return true
}

// IndexCoverage is the IndexCoverage of the TypeScript.
type IndexCoverage string

const (
	IndexCoverageLeading    IndexCoverage = "leading"
	IndexCoverageNonLeading IndexCoverage = "non-leading"
	IndexCoverageNone       IndexCoverage = "none"
)

type suggestion struct {
	name string
	sql  string
}

// IndexFix is the IndexFix of the TypeScript.
type IndexFix struct {
	Suggestion string
	SQL        string
	Name       string
}

// PostgreSQL truncates longer identifiers, which would make two generated index names collide
// silently.
const MaxIdentifierLength = 63

// `_trgm_ops$` is spelled as strings.HasSuffix at its use.
var prefixOperatorClasses = jskit.NewSet("text_pattern_ops", "varchar_pattern_ops", "bpchar_pattern_ops")

// CreateTable is createTable. An empty DbName defaults to the name, like an omitted one.
func CreateTable(init TableInit) *model.SchemaTable {
	dbName := init.DbName
	if dbName == "" {
		dbName = init.Name
	}
	table := &model.SchemaTable{
		Name:    init.Name,
		DbName:  dbName,
		Dialect: init.Dialect,
		File:    init.File,
		Line:    init.Line,
		Column:  init.Column,
		Columns: jskit.NewMap[string, *model.SchemaColumn](),
		Indexes: []model.SchemaIndex{},
	}
	if init.RowEstimate != nil {
		table.RowEstimate = init.RowEstimate
	}
	return table
}

// CreateColumn is createColumn. An empty DbName defaults to the name, like an omitted one.
func CreateColumn(init ColumnInit) *model.SchemaColumn {
	dbName := init.DbName
	if dbName == "" {
		dbName = init.Name
	}
	created := &model.SchemaColumn{Name: init.Name, DbName: dbName, Type: init.Type, File: init.File, Line: init.Line, Column: init.Column}
	if init.ForeignKey != nil {
		created.ForeignKey = init.ForeignKey
	}
	return created
}

// CreateIndex is createIndex. An empty Method defaults to btree, like an omitted one.
func CreateIndex(init IndexInit) model.SchemaIndex {
	method := init.Method
	if method == "" {
		method = "btree"
	}
	index := model.SchemaIndex{Keys: init.Keys, Unique: init.Unique, Primary: init.Primary, Method: method}
	if init.Name != "" {
		index.Name = init.Name
	}
	if init.Predicate != "" {
		index.Predicate = init.Predicate
	}
	if init.File != "" {
		index.File = init.File
	}
	if init.Line != nil {
		index.Line = init.Line
	}
	return index
}

// MergePrimaryKeys is mergePrimaryKeys: several primary-key columns form one composite key; only its first column
// leads an index.
func MergePrimaryKeys(table *model.SchemaTable) {
	var primaries []model.SchemaIndex
	for _, index := range table.Indexes {
		if index.Primary {
			primaries = append(primaries, index)
		}
	}
	if len(primaries) < 2 {
		return
	}
	remaining := []model.SchemaIndex{}
	for _, index := range table.Indexes {
		if !index.Primary {
			remaining = append(remaining, index)
		}
	}
	table.Indexes = remaining
	var keys []model.SchemaIndexKey
	for _, index := range primaries {
		keys = append(keys, index.Keys...)
	}
	table.Indexes = append(table.Indexes, CreateIndex(IndexInit{
		Keys:    keys,
		Unique:  true,
		Primary: true,
		Line:    primaries[0].Line,
	}))
}

func namesOf(table *model.SchemaTable, column string) map[string]bool {
	declared, found := table.Columns.Get(column)
	if !found {
		for _, field := range table.Columns.Values() {
			if field.DbName == column {
				declared = field
				found = true
				break
			}
		}
	}
	if found {
		return map[string]bool{declared.Name: true, declared.DbName: true}
	}
	return map[string]bool{column: true}
}

// Partial indexes help only queries whose predicate implies theirs, which a column name alone
// cannot show.
func orderedIndexes(table *model.SchemaTable) []model.SchemaIndex {
	ordered := []model.SchemaIndex{}
	for _, index := range table.Indexes {
		if index.Method == "btree" && index.Predicate == "" {
			ordered = append(ordered, index)
		}
	}
	return ordered
}

// Coverage is coverage.
func Coverage(table *model.SchemaTable, column string) IndexCoverage {
	names := namesOf(table, column)
	found := IndexCoverageNone
	for _, index := range orderedIndexes(table) {
		position := -1
		for keyIndex, key := range index.Keys {
			if key.Column != "" && names[key.Column] {
				position = keyIndex
				break
			}
		}
		if position == 0 {
			return IndexCoverageLeading
		}
		if position > 0 {
			found = IndexCoverageNonLeading
		}
	}
	return found
}

// PatternIndex is patternIndex; prefix is the `prefix` option.
func PatternIndex(table *model.SchemaTable, column string, prefix bool) bool {
	names := namesOf(table, column)
	for _, index := range table.Indexes {
		if index.Predicate != "" {
			continue
		}
		if index.Method == "gin" || index.Method == "gist" {
			if hasTrigramKey(index.Keys, names) {
				return true
			}
			continue
		}
		if len(index.Keys) == 0 {
			continue
		}
		leading := index.Keys[0]
		if prefix &&
			index.Method == "btree" &&
			leading.Column != "" &&
			names[leading.Column] &&
			leading.Opclass != "" &&
			prefixOperatorClasses.Has(leading.Opclass) {
			return true
		}
	}
	return false
}

func hasTrigramKey(keys []model.SchemaIndexKey, names map[string]bool) bool {
	for _, key := range keys {
		if key.Column != "" && names[key.Column] && strings.HasSuffix(key.Opclass, "_trgm_ops") {
			return true
		}
	}
	return false
}

// Catalogs and schema files spell the same expression with different quoting, spacing and
// parentheses.
func normalizeExpression(expression string) string {
	var stripped strings.Builder
	for _, character := range expression {
		if character == '"' || character == '`' || jskit.IsWhitespace(character) {
			continue
		}
		stripped.WriteRune(character)
	}
	normalized := jskit.ToLowerCase(stripped.String())
	// `^\(.*\)$`: the text holds no line terminator any more, so `.` matches everything.
	for len(normalized) >= 2 && strings.HasPrefix(normalized, "(") && strings.HasSuffix(normalized, ")") && balanced(normalized[1:len(normalized)-1]) {
		normalized = normalized[1 : len(normalized)-1]
	}
	return normalized
}

func balanced(text string) bool {
	depth := 0
	for _, character := range text {
		if character == '(' {
			depth++
		} else if character == ')' {
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

// ExpressionIndex is expressionIndex.
func ExpressionIndex(table *model.SchemaTable, expression string) bool {
	wanted := normalizeExpression(expression)
	for _, index := range orderedIndexes(table) {
		if len(index.Keys) == 0 {
			continue
		}
		leading := index.Keys[0]
		if leading.Expression != "" && normalizeExpression(leading.Expression) == wanted {
			return true
		}
	}
	return false
}

var (
	lowerToUpperBoundary = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")
	nonAlphanumericRun   = jsre.MustCompile(`[^A-Za-z0-9]+`, "g")
)

func snakeCase(name string) string {
	separated := lowerToUpperBoundary.Replace(name, func(match *jsre.Match) string {
		return match.Groups[1] + "_" + match.Groups[2]
	})
	return jskit.ToLowerCase(nonAlphanumericRun.Replace(separated, func(match *jsre.Match) string { return "_" }))
}

func lowerFirst(name string) string {
	return jskit.ToLowerCase(jskit.CharAt(name, 0)) + jskit.SliceFrom(name, 1)
}

// indexName names the index over databaseColumns of a table.
func indexName(table *model.SchemaTable, databaseColumns []string) string {
	tableName := table.DbName
	if dot := strings.LastIndex(tableName, "."); dot >= 0 {
		tableName = tableName[dot+1:]
	}
	parts := []string{}
	for _, part := range append([]string{tableName}, databaseColumns...) {
		parts = append(parts, snakeCase(part))
	}
	// snakeCase leaves ASCII only, so the byte slice is the UTF-16 slice.
	joined := strings.Join(parts, "_")
	return joined[:min(len(joined), MaxIdentifierLength-4)] + "_idx"
}

func databaseDdl(table *model.SchemaTable, columns []string, databaseColumns []string, name string) string {
	if table.Dialect == "mongo" {
		keys := []string{}
		for _, column := range columns {
			keys = append(keys, column+": 1")
		}
		return fmt.Sprintf("db.%s.createIndex({ %s }, { name: '%s' })", table.DbName, strings.Join(keys, ", "), name)
	}
	quote := "\""
	if table.Dialect == "mysql" {
		quote = "`"
	}
	quoted := []string{}
	for _, column := range databaseColumns {
		quoted = append(quoted, system.QuoteIdentifier(column, quote))
	}
	target := fmt.Sprintf("%s ON %s (%s)", system.QuoteIdentifier(name, quote), system.QuoteTable(table.DbName, quote), strings.Join(quoted, ", "))
	// MySQL has no CONCURRENTLY; stating the algorithm makes it fail instead of silently copying the
	// table.
	if table.Dialect == "mysql" {
		return "CREATE INDEX " + target + " ALGORITHM=INPLACE LOCK=NONE;"
	}
	if table.Dialect == "sqlite" || table.Dialect == "sqlserver" {
		return "CREATE INDEX " + target + ";"
	}
	return "CREATE INDEX CONCURRENTLY " + target + ";"
}

func quotedList(columns []string, quote string) string {
	quoted := []string{}
	for _, column := range columns {
		quoted = append(quoted, quote+column+quote)
	}
	return strings.Join(quoted, ", ")
}

// Every ORM suggestion names the index explicitly, so the ORM and the suggested SQL agree on one
// name and running both does not create a duplicate. The TypeScript keeps these in a record by ORM name.
func suggestionFor(orm model.SchemaOrm, table *model.SchemaTable, columns []string, named suggestion) (string, bool) {
	switch string(orm) {
	case "prisma":
		return fmt.Sprintf("@@index([%s], map: \"%s\")", strings.Join(columns, ", "), named.name), true
	case "drizzle":
		qualified := []string{}
		for _, column := range columns {
			qualified = append(qualified, "table."+column)
		}
		return fmt.Sprintf("index('%s').on(%s)", named.name, strings.Join(qualified, ", ")), true
	case "typeorm":
		if len(columns) == 1 {
			return fmt.Sprintf("@Index('%s') on the property `%s`", named.name, columns[0]), true
		}
		return fmt.Sprintf("@Index('%s', [%s]) on the class", named.name, quotedList(columns, "'")), true
	case "sequelize":
		return fmt.Sprintf("{ name: '%s', fields: [%s] } in `indexes`", named.name, quotedList(columns, "'")), true
	case "mongoose":
		keys := []string{}
		for _, column := range columns {
			keys = append(keys, column+": 1")
		}
		return fmt.Sprintf("%sSchema.index({ %s }, { name: '%s' })", lowerFirst(table.Name), strings.Join(keys, ", "), named.name), true
	case "sql":
		return named.sql, true
	}
	return "", false
}

// FixFor is fixFor. It panics with the TypeScript's Error for an unknown schema source.
func FixFor(table *model.SchemaTable, columns []string, orm model.SchemaOrm) IndexFix {
	databaseColumns := []string{}
	for _, column := range columns {
		databaseColumn := column
		if declared, found := table.Columns.Get(column); found {
			databaseColumn = declared.DbName
		}
		databaseColumns = append(databaseColumns, databaseColumn)
	}
	name := indexName(table, databaseColumns)
	sql := databaseDdl(table, columns, databaseColumns, name)
	text, known := suggestionFor(orm, table, columns, suggestion{name: name, sql: sql})
	if !known {
		panic(errors.New("Unknown schema source: " + string(orm)))
	}
	return IndexFix{Suggestion: text, SQL: sql, Name: name}
}
