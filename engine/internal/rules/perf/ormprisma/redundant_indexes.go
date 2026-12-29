package ormprisma

import (
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const redundantIndexRuleID = "index-redundant-prefix"

// Watch mode reuses an unchanged file's nodes, and the tables the schema readers
// cache on them, across refreshes, so a process-wide set would hide the finding on the next one.
type evaluatedIndexes struct {
	tables      map[*model.SchemaTable]bool
	baseClasses map[*ast.Node]bool
}

var evaluatedByContext = rule.NewKey[*evaluatedIndexes]("R-perf-orm-prisma.evaluatedByContext")

// Per program: the redundant indexes entities inherit, grouped by the declaration they copy.
var inheritedByProgram = rule.NewKey[[]*inheritedGroup]("R-perf-orm-prisma.inheritedByProgram")

// How many inheriting entities a message names before it counts the rest.
const namedEntityLimit = 3

// One index key as the comparison reads it, whether it comes from a schema or from a migration.
type comparableKey struct {
	model.ParsedKey
	direction string
}

// An index as the comparison reads it, whether it comes from a schema, a decorator or a migration.
type comparableIndex struct {
	name              string
	keys              []comparableKey
	unique, primary   bool
	method, predicate string
	// Indexes from helpers whose key order is not read are never compared.
	unreadable bool
	file       string
	line       *int
	source     string
	constraint bool
	table      string
	dialect    string
	// history is the migrations folder, or its part for one database engine, that a migration index belongs to.
	history  string
	at       int
	testDump bool

	possibleRename, conditionalRebuild bool
	fromCreateTable                    bool
	// unprovenEngine marks a script that may be for one of several database engines.
	unprovenEngine bool
	// searchPath is the schema that the script selected before the index, or "".
	searchPath string
	// engines are the database engines that run the statement; the zero value holds every engine.
	engines engineSet
	// generation counts the creations of the table before the index; it is only certain when exactGeneration is set.
	generation      int
	exactGeneration bool
}

type redundantIndex struct {
	index, covering comparableIndex
}

type tableLabel struct {
	name, dbName string
	orm          model.SchemaOrm
	unresolved   bool
}

type inheritedGroup struct {
	file       string
	line       int
	inheritors []string
	found      []inheritedRedundancy
}

type inheritedRedundancy struct {
	redundantIndex
	table *model.SchemaTable
}

type schemaIndexOptions struct {
	isChangedFile func(string) bool
	dialect       string
}

func schemaIndexes(indexes []model.SchemaIndex) []comparableIndex {
	result := make([]comparableIndex, 0, len(indexes))
	for _, index := range indexes {
		keys := make([]comparableKey, 0, len(index.Keys))
		for _, key := range index.Keys {
			keys = append(keys, comparableKey{model.ParsedKey{Column: key.Column, Expression: key.Expression, Opclass: key.Opclass}, key.Direction})
		}
		result = append(result, comparableIndex{
			name: index.Name, keys: keys, unique: index.Unique, primary: index.Primary, method: index.Method,
			predicate: index.Predicate, file: index.File, line: index.Line, source: index.Source, constraint: index.Constraint, table: index.Table,
		})
	}
	return result
}

// Spelling only changes how a key is shown, never which index can stand in for another.
func keySignature(key comparableKey) string {
	// Object.entries(rest) in localeCompare order.
	extras := []any{}
	if key.Columns != nil {
		extras = append(extras, []any{"columns", key.Columns})
	}
	if key.Expression != "" {
		extras = append(extras, []any{"expression", key.Expression})
	}
	if key.Opclass != "" {
		extras = append(extras, []any{"opclass", key.Opclass})
	}
	if key.Ordering != "" {
		extras = append(extras, []any{"ordering", key.Ordering})
	}
	var column, direction any
	if key.Column != "" {
		column = key.Column
	}
	if key.direction != "" && key.direction != "asc" {
		direction = key.direction
	}
	return jskit.JSONStringify([]any{column, direction, extras})
}

// Only plain btree indexes over plain columns can be compared by their key lists: a partial index
// serves only queries implying its predicate, an expression key serves only that expression, and
// other methods answer different operators.
func isComparable(index comparableIndex) bool {
	if index.unreadable || index.predicate != "" || (index.method != "" && jskit.ToLowerCase(index.method) != "btree") {
		return false
	}
	for _, key := range index.keys {
		if key.Column == "" || key.Expression != "" {
			return false
		}
	}
	return len(index.keys) != 0
}

// Preserve a SQL constraint over a standalone unique index on the same keys.
// Model decorators use declaration order instead.
func keepRank(index comparableIndex) int {
	if index.primary {
		return 3
	}
	if index.unique && index.constraint && index.source == "" {
		return 2
	}
	if index.unique {
		return 1
	}
	return 0
}

func startsWithKeys(longer, shorter comparableIndex) bool {
	for position, key := range shorter.keys {
		if position >= len(longer.keys) || keySignature(key) != keySignature(longer.keys[position]) {
			return false
		}
	}
	return true
}

// A unique prefix enforces a constraint the longer index does not, so only an identical key list
// on an index that is unique too replaces it; of two identical ones the later goes.
func isCoveredBy(index comparableIndex, indexPosition int, covering comparableIndex, coveringPosition int) bool {
	if !isComparable(covering) || len(covering.keys) < len(index.keys) || !startsWithKeys(covering, index) {
		return false
	}
	if len(covering.keys) > len(index.keys) {
		return !index.unique
	}
	rankDifference := keepRank(covering) - keepRank(index)
	return rankDifference > 0 || (rankDifference == 0 && coveringPosition < indexPosition)
}

// The highest-ranked replacement is named, so a primary key wins over a unique index with the same keys. One that is
// known to be on the same table wins over any other.
func redundantIndexes(indexes []comparableIndex) []redundantIndex {
	return redundantIndexesForDialect(indexes, func(index comparableIndex) string { return index.dialect })
}

func redundantIndexesForDialect(indexes []comparableIndex, dialectOf func(comparableIndex) string) []redundantIndex {
	var found []redundantIndex
	for position, index := range indexes {
		if index.primary || !isComparable(index) {
			continue
		}
		var covering *comparableIndex
		for candidatePosition, candidate := range indexes {
			if candidatePosition != position && mayCoexist(index, candidate) && isCoveredBy(index, position, candidate, candidatePosition) &&
				(covering == nil || isBetterReplacement(index, candidate, *covering, dialectOf(index))) {
				covering = &indexes[candidatePosition]
			}
		}
		if covering != nil {
			found = append(found, redundantIndex{index, *covering})
		}
	}
	return found
}

func isBetterReplacement(index, candidate, current comparableIndex, dialect string) bool {
	doubted, currentDoubted := doubtSameTable(index, candidate, dialect) != "", doubtSameTable(index, current, dialect) != ""
	if doubted != currentDoubted {
		return currentDoubted
	}
	return keepRank(candidate) > keepRank(current)
}

func keyLabel(key comparableKey) string {
	column := key.Spelling
	if column == "" {
		column = key.Column
	}
	if key.direction != "" && key.direction != "asc" {
		return column + " " + key.direction
	}
	return column
}

func keyList(index comparableIndex) string {
	labels := make([]string, 0, len(index.keys))
	for _, key := range index.keys {
		labels = append(labels, keyLabel(key))
	}
	return "(" + strings.Join(labels, ", ") + ")"
}

// A unique constraint and a unique index on the same keys are separate objects, removed differently.
func kindLabel(index comparableIndex) string {
	if index.primary {
		return "the primary key"
	}
	if index.constraint {
		return "unique constraint"
	}
	if index.unique {
		return "unique index"
	}
	return "index"
}

// Include the decorator or option that declares it, since one column can carry several.
func indexLabel(index comparableIndex) string {
	name, source := "", ""
	if index.name != "" {
		name = " `" + index.name + "`"
	}
	if index.source != "" && index.source != "indexes" {
		source = " (`" + index.source + "`)"
	}
	return kindLabel(index) + name + " " + keyList(index) + source
}

func capitalized(text string) string {
	return jskit.ToUpperCase(jskit.CharAt(text, 0)) + jskit.SliceFrom(text, 1)
}

// PostgreSQL drops a plain index CONCURRENTLY so writes to the table keep going; a constraint's
// index goes with its constraint. MySQL drops either kind through ALTER TABLE.
func dropSuggestion(index comparableIndex, tableName, dialect string) string {
	if index.name == "" {
		return ""
	}
	switch dialect {
	case "mongo", "sqlserver", "h2", "hsqldb", "oracle", "db2", "derby", "cockroach":
		return ""
	}
	quote := "\""
	if dialect == "mysql" {
		quote = "`"
	}
	name := system.QuoteIdentifier(index.name, quote)
	if dialect == "mysql" {
		return "ALTER TABLE " + system.QuoteTable(tableName, quote) + " DROP INDEX " + name + ";"
	}
	if index.constraint {
		return "ALTER TABLE " + system.QuoteTable(tableName, quote) + " DROP CONSTRAINT " + name + ";"
	}
	if dialect == "sqlite" {
		return "DROP INDEX " + name + ";"
	}
	return "DROP INDEX CONCURRENTLY " + name + ";"
}

// sequelize.sync({ alter: true }) adds every index the model declares, so dropping only the
// database index would not last.
func sequelizeAdvice(index comparableIndex) string {
	var removal string
	switch index.source {
	case "indexes":
		removal = "Remove its entry from the model's `indexes`"
	case "unique: true":
		removal = "Remove `unique: true` from the column"
	case "unique":
		removal = "Remove the named `unique` option from the participating columns"
	case "":
		removal = "Remove it from the model"
	default:
		removal = "Remove the `" + index.source + "` decorator"
	}
	return removal + " and drop it in a migration; `sequelize.sync({ alter: true })` recreates every index the model declares."
}

// SQLite can share an index and PostgreSQL can discard a redundant UNIQUE in
// CREATE TABLE. The migration reader records both constraints at the statement's offset.
func mayShareConstraintIndex(found redundantIndex, dialect string) bool {
	if dialect != "" && dialect != "sqlite" && dialect != "postgres" {
		return false
	}
	index, covering := found.index, found.covering
	return index.constraint && covering.constraint && len(index.keys) == len(covering.keys) &&
		index.file != "" && index.file == covering.file && index.at == covering.at
}

func findingParts(found redundantIndex, table tableLabel, dialect string) (string, *rule.Object) {
	index, covering := found.index, found.covering
	relation := "is a leading prefix of"
	cost := "so it serves no lookup the longer index cannot and only adds write cost and memory."
	advice := "Drop the shorter index."
	contextualReason := ""
	if len(index.keys) == len(covering.keys) {
		relation = "duplicates"
		cost = "so this one only adds write cost and memory."
		advice = "Drop the duplicate."
	}
	if table.orm == model.SchemaOrmSequelize {
		advice = sequelizeAdvice(index)
	}
	subject := capitalized(indexLabel(index))
	comparison := subject + " on `" + table.name + "` " + relation + " " + indexLabel(covering)
	message := comparison + ", " + cost + " " + advice
	tableName := table.dbName
	if tableName == "" {
		tableName = table.name
	}
	suggestion := dropSuggestion(index, tableName, dialect)
	if table.orm == model.SchemaOrmDrizzle && (table.unresolved || index.constraint || table.dbName != table.name) {
		message = comparison + ". Compare query plans and check dependent constraints before changing the schema."
		suggestion = "Review the Drizzle declaration and follow the project's database change process."
	} else if index.testDump {
		message = comparison + ". Check the source schema before regenerating this test dump."
		suggestion = ""
	} else if table.orm == model.SchemaOrmSequelize && dialect == "postgres" && index.source == "unique: true" &&
		covering.primary && covering.line != nil && index.line != nil && *covering.line == *index.line {
		message = comparison + ". Remove the redundant `unique: true` option from the model. PostgreSQL may use one index for both constraints, so check for a separate index before writing a migration."
		suggestion = ""
		contextualReason = "PostgreSQL builds one index for a column that is both primary key and unique, so the option may cost nothing."
	} else if index.possibleRename || covering.possibleRename || index.conditionalRebuild || covering.conditionalRebuild {
		message = "In the migration history, " + indexLabel(index) + " on `" + table.name + "` " + relation + " " + indexLabel(covering) + "."
		if index.possibleRename || covering.possibleRename {
			message += " A later dynamic rename may have changed the index names."
		} else {
			message += " A later concurrent build uses IF NOT EXISTS, so deployed indexes may differ."
		}
		suggestion = "Verify both index names and definitions in the deployed database. If either is absent, keep the existing index. Otherwise compare query plans and check dependent constraints before writing a new migration."
	} else if table.orm == model.SchemaOrmSQL && mayShareConstraintIndex(found, dialect) {
		message = comparison + ". The database may use one index for both constraints. Check for a separate index before changing the constraint."
		suggestion = ""
	} else if table.orm == model.SchemaOrmSQL && dialect == "" {
		message = comparison + ". Compare query plans and write cost before removing an index."
		suggestion = "Confirm the database dialect and check for dependent constraints before writing a migration."
	}
	// The fix's comment names the removed index and the one that replaces it.
	if index.testDump {
		contextualReason = "This generated test schema may differ from the deployed database."
	} else if isRollbackScript(index.file) {
		contextualReason = "A rollback script restores an earlier schema, so it is not where the current indexes are decided."
	} else if table.orm == model.SchemaOrmSQL {
		contextualReason = doubtSameTable(index, covering, dialect)
	}
	details := rule.NewObject().SetIf(suggestion != "", "suggestion", suggestion).
		SetIf(contextualReason != "", "contextualReason", contextualReason).
		Set("redundantIndex", indexLabel(index)).Set("coveringIndex", indexLabel(covering))
	return message, details
}

// Migration tools that pair files name the undoing half `down.sql` or `*.down.sql`.
func isRollbackScript(file string) bool {
	name := jskit.ToLowerCase(tspath.GetBaseFileName(file))
	return name == "down.sql" || strings.HasSuffix(name, ".down.sql")
}

// The first node that starts on line inside container: the outermost one, so a decorator or a
// builder call rather than one of its arguments.
func nodeOnLine(container *ast.Node, line int) *ast.Node {
	sourceFile := ast.GetSourceFileOfNode(container)
	lineOf := func(position int) int {
		lineIndex, _ := tsx.ECMALineAndCharacter(sourceFile, position)
		return lineIndex + 1
	}
	var found *ast.Node
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		startLine := lineOf(tsx.Start(sourceFile, node))
		if startLine == line {
			found = node
			return true
		}
		if startLine > line || lineOf(node.End()) < line {
			return false
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	tsx.ForEachChildUntil(container, visit)
	return found
}

// The table and the node that spans its declaration, for a call or class decorator that declares one.
func declaredTable(node *ast.Node, typeChecker *checker.Checker, declarations *schemadrizzle.IndexDeclarations) (*model.SchemaTable, *ast.Node) {
	name, _ := perfanalysis.CalleeName(node)
	parent := tsx.Parent(node)
	if ast.IsDecorator(parent) {
		declaration := tsx.Parent(parent)
		if !ast.IsClassDeclaration(declaration) || (name != "Entity" && name != "ChildEntity" && name != "Table") {
			return nil, nil
		}
		table := schemadrizzle.TypeormTable(declaration, typeChecker)
		if table == nil && declaration.Name() != nil {
			table = schemadrizzle.SequelizeTableOf(declaration.Name(), typeChecker)
		}
		return table, declaration
	}
	switch name {
	case "pgTable", "mysqlTable", "sqliteTable", "singlestoreTable", "table":
		return declarations.IndexTableFromCall(node, typeChecker), node
	case "init":
		if expression := tsx.Unreparse(node.Expression()); ast.IsPropertyAccessExpression(expression) {
			return schemadrizzle.SequelizeTableOf(tsx.Unreparse(expression.Expression()), typeChecker), node
		}
	case "define":
		if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
			return schemadrizzle.SequelizeTableOf(parent.Name(), typeChecker), node
		}
	}
	return nil, nil
}

func sameFile(currentDirectory, left, right string) bool {
	return tspath.GetNormalizedAbsolutePath(left, currentDirectory) == tspath.GetNormalizedAbsolutePath(right, currentDirectory)
}

// The class a decorator call sits on, directly or through one of its members.
func decoratedClass(node *ast.Node) *ast.Node {
	parent := tsx.Parent(node)
	if !ast.IsDecorator(parent) {
		return nil
	}
	target := tsx.Parent(parent)
	if ast.IsClassDeclaration(target) {
		return target
	}
	if declaration := tsx.Parent(target); declaration != nil && ast.IsClassDeclaration(declaration) {
		return declaration
	}
	return nil
}

const entityMarker = "@Entity"

var entityDecorator = jsre.MustCompile(entityMarker+`\b`, "")

func entityClasses(sourceFile *ast.SourceFile) []*ast.Node {
	normalized := system.NormalizeSlashes(sourceFile.FileName())
	if sourceFile.IsDeclarationFile || strings.Contains(normalized, "/node_modules/") {
		return nil
	}
	// Avoid decoding every source file into runes just to check the word boundary.
	text := sourceFile.Text()
	if !strings.Contains(text, entityMarker) || !entityDecorator.Test(text) {
		return nil
	}
	var declarations []*ast.Node
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsClassDeclaration(statement) {
			declarations = append(declarations, statement)
		}
	}
	return declarations
}

func isInherited(index comparableIndex, entityFile, currentDirectory string) bool {
	return index.file != "" && index.line != nil && !sameFile(currentDirectory, index.file, entityFile)
}

// Files the table's inherited indexes, and those another index makes redundant, under their declaring group.
func collectInheritedIndexes(table *model.SchemaTable, entityFile, currentDirectory string, groupOf func(comparableIndex) *inheritedGroup) {
	indexes := schemaIndexes(table.Indexes)
	for _, index := range indexes {
		if isInherited(index, entityFile, currentDirectory) {
			group := groupOf(index)
			group.inheritors = append(group.inheritors, table.Name)
		}
	}
	for _, found := range redundantIndexes(indexes) {
		if isInherited(found.index, entityFile, currentDirectory) {
			group := groupOf(found.index)
			group.found = append(group.found, inheritedRedundancy{found, table})
		}
	}
}

// collectEntityIndexes collects the inherited indexes of the TypeORM entities that the file declares.
func collectEntityIndexes(sourceFile *ast.SourceFile, typeChecker *checker.Checker, currentDirectory string, groupOf func(comparableIndex) *inheritedGroup) {
	for _, declaration := range entityClasses(sourceFile) {
		table := schemadrizzle.TypeormTable(declaration, typeChecker)
		if table == nil {
			continue
		}
		collectInheritedIndexes(table, sourceFile.FileName(), currentDirectory, groupOf)
	}
}

// A base class's index is copied into every entity that extends it. Groups the copies by the
// declaration they come from, with the entities that inherit it and those where another index
// replaces it; only replaced ones are kept.
func inheritedIndexes(program *rule.Program, typeChecker *checker.Checker) []*inheritedGroup {
	return inheritedByProgram.InProgram(program, func() []*inheritedGroup {
		groups := jskit.NewMap[string, *inheritedGroup]()
		currentDirectory := program.Scan.CurrentDirectory
		groupOf := func(index comparableIndex) *inheritedGroup {
			keys := make([]any, 0, len(index.keys))
			for _, key := range index.keys {
				keys = append(keys, rule.NewObject().SetIf(key.Column != "", "column", key.Column).
					SetIf(key.Expression != "", "expression", key.Expression).SetIf(key.Opclass != "", "opclass", key.Opclass).
					SetIf(key.direction != "", "direction", key.direction))
			}
			key := strings.Join([]string{tspath.GetNormalizedAbsolutePath(index.file, currentDirectory), jskit.NumberToString(float64(*index.line)), index.name, jskit.JSONStringify(keys)}, "\n")
			group, ok := groups.Get(key)
			if !ok {
				group = &inheritedGroup{file: index.file, line: *index.line}
				groups.Set(key, group)
			}
			return group
		}
		if program.TS != nil {
			for _, sourceFile := range program.TS.SourceFiles() {
				collectEntityIndexes(sourceFile, typeChecker, currentDirectory, groupOf)
			}
		}
		var redundant []*inheritedGroup
		for _, group := range groups.Values() {
			if len(group.found) != 0 {
				redundant = append(redundant, group)
			}
		}
		return redundant
	})
}

func entityList(names []string) string {
	quoted := make([]string, 0, namedEntityLimit)
	for _, name := range names[:min(len(names), namedEntityLimit)] {
		quoted = append(quoted, "`"+name+"`")
	}
	list := strings.Join(quoted, ", ")
	if rest := len(names) - len(quoted); rest > 0 {
		return list + " and " + jskit.NumberToString(float64(rest)) + " more"
	}
	return list
}

func inheritedMessage(group *inheritedGroup) string {
	label := capitalized(indexLabel(group.found[0].index))
	scope := "every entity that inherits it"
	advice := "Drop it from the base class."
	if len(group.found) != len(group.inheritors) {
		scope = jskit.NumberToString(float64(len(group.found))) + " of the " + jskit.NumberToString(float64(len(group.inheritors))) + " entities that inherit it"
		advice = "Declare it only on the entities that still need it."
	}
	names := make([]string, 0, len(group.found))
	for _, found := range group.found {
		names = append(names, found.table.Name)
	}
	return label + " declared in this base class is redundant on " + scope + " (" + entityList(names) + "): each has another index that starts " +
		"with the same columns, so there it only adds write cost and memory. " + advice
}

func evaluatedIn(context *rule.Context) *evaluatedIndexes {
	return evaluatedByContext.InFile(context, func() *evaluatedIndexes {
		return &evaluatedIndexes{tables: make(map[*model.SchemaTable]bool), baseClasses: make(map[*ast.Node]bool)}
	})
}

// Inherited indexes are reported once, at the base class that declares them, rather than in every entity.
func reportInheritedIndexes(declaration *ast.Node, context *rule.Context) {
	baseClasses := evaluatedIn(context).baseClasses
	if baseClasses[declaration] {
		return
	}
	baseClasses[declaration] = true
	if context.Program == nil {
		return
	}
	fileName := ast.GetSourceFileOfNode(declaration).FileName()
	for _, group := range inheritedIndexes(context.Program, context.Checker) {
		if !sameFile(context.Scan.CurrentDirectory, group.file, fileName) {
			continue
		}
		if target := nodeOnLine(declaration, group.line); target != nil {
			context.Report(target, redundantIndexRuleID, inheritedMessage(group), "", nil)
		}
	}
}

// Only Drizzle and Prisma tables carry a dialect; otherwise the project's SQL driver decides.
func tableDialect(fileSystem vfs.FS, table *model.SchemaTable, fileName string) string {
	if table.Dialect != "" {
		return table.Dialect
	}
	root := schema.ProjectRootOf(fileSystem, fileName)
	if root == "" {
		return ""
	}
	return schema.ProjectDialect(fileSystem, root)
}

// Drizzle pgTable, TypeORM @Entity, Sequelize Model.init / define / @Table: reports each
// replaced index at its declaration in the file being scanned.
func checkRedundantIndexes(node *ast.Node, context *rule.Context) {
	if decorated := decoratedClass(node); decorated != nil {
		reportInheritedIndexes(decorated, context)
	}
	var declarations schemadrizzle.IndexDeclarations
	table, container := declaredTable(node, context.Checker, &declarations)
	tables := evaluatedIn(context).tables
	if table == nil || tables[table] {
		return
	}
	tables[table] = true
	fileName := ast.GetSourceFileOfNode(node).FileName()
	indexes := schemaIndexes(table.Indexes)
	for _, found := range redundantIndexes(indexes) {
		index := found.index
		if index.line == nil || (index.file != "" && !sameFile(context.Scan.CurrentDirectory, index.file, fileName)) {
			continue
		}
		target := declarations.Builders[index.line]
		if target == nil {
			target = nodeOnLine(container, *index.line)
		}
		if target == nil {
			continue
		}
		dialect := tableDialect(prismaFileSystem(context), table, fileName)
		message, details := findingParts(found, tableLabel{table.Name, table.DbName, table.Orm, declarations.Unresolved}, dialect)
		if table.Orm == model.SchemaOrmDrizzle && repeatsPrimaryKey(indexes, index) {
			details.Set("suggestion", primaryKeyDuplicateAdvice(index))
		}
		before := len(context.Findings())
		context.Report(target, redundantIndexRuleID, message, "", details)
		if table.Orm != model.SchemaOrmDrizzle || len(context.Findings()) == before {
			continue
		}
		finding := context.Findings()[before]
		if !index.constraint && index.unique && found.covering.constraint && found.covering.unique &&
			len(index.keys) == len(found.covering.keys) && index.name != "" &&
			drizzleV7OnlyUniqueIndex(prismaFileSystem(context), fileName, table, index, dialect) {
			finding.Set("contextualReason", "The latest Drizzle migration snapshot lists only this unique index on these columns, with no second unique constraint or index in the database.")
		}
		if index.constraint {
			finding.SetPlan(schemadrizzle.IndexFixPlan, schemadrizzle.PreserveConstraint)
		} else if declarations.Unresolved || table.DbName != table.Name {
			finding.SetPlan(schemadrizzle.IndexFixPlan, schemadrizzle.ReviewIndex)
		}
		if !declarations.UncertainNames && *table.Complete && exportedDrizzleTable(container) {
			recordDrizzleSource(finding, table, indexes, index)
			if plan := inlineConstraintPlan(table, indexes, index, dialect); plan != nil {
				finding.SetPlan(DrizzleInlineConstraintPlan, plan)
			}
		}
	}
}

func prismaFindings(scan *rule.Scan, schema *model.PrismaSchema) []*rule.Finding {
	var findings []*rule.Finding
	if schema == nil {
		return findings
	}
	for _, table := range schema.Models.Values() {
		for _, found := range redundantIndexes(schemaIndexes(table.Indexes)) {
			if found.index.file == "" || found.index.line == nil {
				continue
			}
			// Prisma 8 omits unnamed plain indexes identical to a unique key
			// when emitting a PSL contract. The JSON form is already physical.
			if schema.Prisma8 && strings.HasSuffix(found.index.file, ".prisma") && found.index.name == "" &&
				!found.index.unique && found.covering.unique && len(found.index.keys) == len(found.covering.keys) {
				continue
			}
			message, details := findingParts(found, tableLabel{name: table.Name, dbName: table.DbName, orm: table.Orm}, table.Dialect)
			finding := rule.NewFinding(scan.RelativeToWorkingDirectory(found.index.file), *found.index.line, 1, redundantIndexRuleID, message)
			finding.Assign(details)
			if schema.Prisma8 {
				finding.Set("prismaVersion", 8).Set("suggestion", "Check the indexes in the emitted contract before removing the redundant declaration from its source and regenerating the contract.")
			}
			if schema.KeystoneFiles[found.index.file] {
				finding.Set("message", capitalized(indexLabel(found.index))+" on `"+table.Name+"` is covered by "+indexLabel(found.covering)+" in the generated schema.")
				keystoneIndexAdvice(finding)
			}
			findings = append(findings, finding)
		}
	}
	return findings
}

// A migration index as the comparison reads it, named as the database stores it. Indexes from
// helpers whose key order is not read are left out.
func migrationIndex(declaration model.LiveIndex) comparableIndex {
	keys := make([]comparableKey, 0, len(declaration.Keys))
	for _, key := range declaration.Keys {
		keys = append(keys, comparableKey{ParsedKey: key})
	}
	method := declaration.Method
	if method == "" {
		method = "btree"
	}
	predicate := ""
	if declaration.Partial {
		predicate = "partial"
	}
	dialect, history := "", ""
	if declaration.Directory != nil {
		history = *declaration.Directory
		dialect = schema.MigrationDialect(*declaration.Directory)
		if dialect == "" {
			// Some packages keep each history under <dialect>/migrations.
			dialect = schema.MigrationDialect(tspath.GetDirectoryPath(*declaration.Directory))
		}
	}
	return comparableIndex{
		name: declaration.Spelling, keys: keys, unique: declaration.Unique, primary: declaration.Primary,
		method: method, predicate: predicate, unreadable: !declaration.PlainKeys, file: declaration.File,
		constraint: declaration.Constraint, table: declaration.Table, at: declaration.At, dialect: dialect, history: history,
		fromCreateTable: declaration.FromCreateTable,
		possibleRename:  declaration.PossibleRename, conditionalRebuild: declaration.ConditionalRebuild,
	}
}

func lineAndColumn(text string, offset int) (int, int) {
	before := jskit.Slice(text, 0, offset)
	line := strings.Count(before, "\n") + 1
	return line, offset - tsx.UTF16Len(before[:strings.LastIndex(before, "\n")+1]) + 1
}

func groupByTable(declarations []model.LiveIndex, skippedTables *jskit.Set[string]) [][]comparableIndex {
	groups := jskit.NewMap[string, []comparableIndex]()
	for _, declaration := range declarations {
		table := schema.TableKey(declaration.Table)
		if skippedTables.Has(table) {
			continue
		}
		index := migrationIndex(declaration)
		key := index.history + "\n" + table
		group, _ := groups.Get(key)
		groups.Set(key, append(group, index))
	}
	return groups.Values()
}

// migrationText reads a migration file once for all the findings in it.
func migrationText(context *rule.Context, texts map[string]string, file string) (string, bool) {
	if text, read := texts[file]; read {
		return text, true
	}
	text, code := rule.ReadFileOrFailure(context.FS(), file)
	if code != "" {
		program := context.Program
		if program == nil {
			program = rule.ProgramOfFS(context.FS())
		}
		if program != nil {
			coveragenotes.NoteUnreadable(program, coveragenotes.UnreadableNote{
				Code:        code,
				Location:    filepath.FromSlash(file),
				Consequence: "its migration index checks were skipped",
			})
		}
		return "", false
	}
	texts[file] = text
	return text, true
}

// A workspace package can use a different driver from the scan root. An ambiguous
// package manifest must not inherit an unrelated driver's DROP syntax.
func migrationFileDialect(fileSystem vfs.FS, filename, root, rootDialect string) string {
	owner := schema.ProjectRootOf(fileSystem, filename)
	if system.IsPathInside(root, owner) && fileSystem.FileExists(tspath.CombinePaths(owner, "package.json")) {
		return schema.MigrationPackageDialect(fileSystem, owner)
	}
	return rootDialect
}

// MyDumper-style test snapshots describe one table. Keep any subsequent DDL actionable.
func generatedTestDump(found redundantIndex, text string) bool {
	index, covering := found.index, found.covering
	if index.file != covering.file || index.at != covering.at || !strings.HasSuffix(index.file, "-schema.sql") ||
		!strings.Contains(system.NormalizeSlashes(index.file), "/__tests__/") {
		return false
	}
	rest, header := strings.CutPrefix(text, "/*!40101 SET NAMES binary*/;")
	table := strings.TrimLeft(rest, " \r\n\t")
	return header && index.at == len(text)-len(table) && strings.HasPrefix(table, "CREATE TABLE ")
}

// schemaTables are reported at their schema.prisma declaration, so the migrations generated from it are skipped.
func migrationFindings(context *rule.Context, root, dialect string, schemaTables []string) []*rule.Finding {
	declarations := schema.MigrationDeclarations(context, root)
	// Direct calls can omit the root driver. Resolve it once, before applying package overrides.
	if dialect == "" && len(declarations.Indexes) > 1 {
		dialect = schema.MigrationPackageDialect(context.FS(), root)
	}
	skippedTables := jskit.NewSet(declarations.OpaqueTables.Values()...)
	for _, table := range schemaTables {
		skippedTables.Add(table)
	}
	texts := make(map[string]string)
	layouts := make(map[string]*scriptLayout)
	layoutOf := func(file string) *scriptLayout {
		if layout, read := layouts[file]; read {
			return layout
		}
		text, ok := migrationText(context, texts, file)
		if !ok {
			layout := readScriptLayout(file, "")
			layouts[file] = layout
			return layout
		}
		layout := readScriptLayout(file, text)
		layouts[file] = layout
		return layout
	}
	dialects := make(map[string]string)
	adviceDialect := func(index comparableIndex) string {
		// A single file can export separate statements for different databases.
		if index.dialect != "" {
			return index.dialect
		}
		if _, known := dialects[index.file]; !known {
			dialects[index.file] = migrationFileDialect(context.FS(), index.file, root, dialect)
		}
		return dialects[index.file]
	}
	pathChanges := make(map[string][]pathChange)
	selectsSchemas := func(group []comparableIndex) bool {
		selected := false
		for position := range group {
			index := &group[position]
			changes, read := pathChanges[index.file]
			if !read {
				text, ok := migrationText(context, texts, index.file)
				if !ok {
					pathChanges[index.file] = nil
					continue
				}
				changes = searchPathChanges(text)
				pathChanges[index.file] = changes
			}
			index.searchPath = searchPathAt(changes, index.at)
			selected = selected || index.searchPath != ""
		}
		return selected
	}
	var findings []*rule.Finding
	shared := histories(declarations.Indexes)
	drizzle := drizzleSnapshots{}
	unprovenEngines := schema.UnprovenEngineScripts(context, root)
	for _, group := range groupByTable(declarations.Indexes, skippedTables) {
		for position := range group {
			group[position].unprovenEngine = unprovenEngines[group[position].file]
		}
		redundant := redundantIndexesForDialect(group, adviceDialect)
		// The search path and the engines that run each index decide which replacement is sure, so they are read
		// before the final choice.
		if len(redundant) > 0 {
			selected := selectsSchemas(group)
			if markCoexistence(group, layoutOf) || selected {
				redundant = redundantIndexesForDialect(group, adviceDialect)
			}
		}
		for _, found := range redundant {
			site := siteOf(found.index)
			if addHistory(shared.found, found.index) {
				continue
			}
			severalHistories := len(shared.live[site]) > 1
			if severalHistories {
				found.index.dialect = ""
			}
			index := found.index
			text, ok := migrationText(context, texts, index.file)
			if !ok {
				continue
			}
			found.index.testDump = generatedTestDump(found, text)
			table := tableLabel{name: schema.TableSpelling(index.table), orm: model.SchemaOrmSQL}
			message, details := findingParts(found, table, adviceDialect(index))
			if _, explained := details.Get("contextualReason"); !explained && !severalHistories && postgresSharesIndex(found, adviceDialect(index), text) {
				details.Set("contextualReason", postgresSharedIndexReason)
			}
			line, column := lineAndColumn(text, index.at)
			finding := rule.NewFinding(context.Scan.RelativeToWorkingDirectory(index.file), line, column, redundantIndexRuleID, message)
			finding.Assign(details)
			explainDjangoIndex(finding, index, text)
			drizzle.record(context.FS(), finding, found, text)
			findings = append(findings, finding)
			shared.findings[site] = finding
		}
	}
	shared.explainPartialCoverage()
	return findings
}

// Schema-file findings that the source scan never visits: schema.prisma and SQL or code migrations.
// isChangedFile narrows them to changed files; dialect ('postgres' or 'mysql') shapes the DROP INDEX text.
func checkRedundantSchemaIndexes(context *rule.Context, root string, options schemaIndexOptions) []*rule.Finding {
	prismaSchema := LoadPrismaSchema(prismaFileSystem(context), root)
	var schemaTables []string
	if prismaSchema != nil {
		for _, table := range prismaSchema.Models.Values() {
			schemaTables = append(schemaTables, schema.TableKey(table.DbName))
		}
	}
	findings := append(prismaFindings(context.Scan, prismaSchema), migrationFindings(context, root, options.dialect, schemaTables)...)
	if options.isChangedFile == nil {
		return findings
	}
	changed := findings[:0]
	for _, finding := range findings {
		if options.isChangedFile(tspath.GetNormalizedAbsolutePath(finding.File(), context.Scan.CurrentDirectory)) {
			changed = append(changed, finding)
		}
	}
	return changed
}
