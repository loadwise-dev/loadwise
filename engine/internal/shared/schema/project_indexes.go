package schema

import (
	"fmt"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// MigrationScan is the MigrationScan interface of the TypeScript.
type MigrationScan struct {
	Tables       *jskit.Map[string, *model.MigrationTableEntry]
	Live         []model.LiveIndex
	OpaqueTables *jskit.Set[string]
	unreadable   []string
}

// ReportSchemaSkip forwards a known input failure to the schema scan's coverage report.
func ReportSchemaSkip(files vfs.FS, file, reason string) {
	if reporter, ok := files.(interface{ ReportSchemaSkip(string, string) }); ok {
		reporter.ReportSchemaSkip(file, reason)
	}
}

// Dirent is the part of node's fs.Dirent the migration scan reads. ParentPath and Path are nil when the Node version
// does not declare them.
type Dirent struct {
	Name       string
	ParentPath *string
	Path       *string
	IsFile     bool
	IsDir      bool
}

var skippedDirectories = jskit.NewSet("node_modules", "dist", "build", "coverage", "out")

var (
	migrationDirectory = jsre.MustCompile(`^migrations?$`, "i")
	migrationFile      = jsre.MustCompile(`\.(?:sql|[cm]?[jt]s)$`, "")
	baselineSeparators = jsre.MustCompile(`[\\/]`, "")
)

const (
	// Migration folders sit near the project root; deeper trees are vendored code or build output.
	maxSearchDepth = 6
	// A generated dump this large is not a hand-written migration and would slow every scan.
	maxMigrationBytes = 2 * 1024 * 1024
)

// TODO(F-scan-program): the MySQL and PostgreSQL driver package lists stay in Node too; their values are copied here so
// the dialect can be read.
var postgresPackages = []string{
	"pg",
	"postgres",
	"pg-promise",
	"pg-native",
	"@neondatabase/serverless",
	"@vercel/postgres",
	"@mikro-orm/postgresql",
	"@medusajs/framework",
}

var mysqlPackages = []string{
	"mysql2",
	"mysql",
	"mariadb",
	"@planetscale/database",
	"@mikro-orm/mysql",
	"@mikro-orm/mariadb",
}

// ProjectRootOf is projectRootOf: the project that owns a file; generated clients inside node_modules belong to the
// project around them.
func ProjectRootOf(fileSystem vfs.FS, filename string) string {
	normalized := system.NormalizeSlashes(filename)
	marker := strings.Index(normalized, "/node_modules/")
	var start string
	if marker < 0 {
		start = dirname(filename)
	} else {
		start = normalized[:marker]
	}
	return FindProjectRoot(fileSystem, start)
}

// readManifest returns the manifest's dependency names (the PackageManifest of the TypeScript), or nil where the
// TypeScript returns undefined (unreadable or invalid JSON).
func readManifest(fileSystem vfs.FS, root string, fields ...string) map[string]bool {
	parsed, err := system.ParseJsonFile(fileSystem, joinPath(root, "package.json"))
	if err != nil {
		return nil
	}
	manifest, isObject := parsed.(map[string]any)
	if !isObject {
		return nil
	}
	dependencies := map[string]bool{}
	for _, field := range fields {
		declared, _ := manifest[field].(map[string]any)
		for name := range declared {
			dependencies[name] = true
		}
	}
	return dependencies
}

func dependsOnAny(dependencies map[string]bool, names []string) bool {
	for _, name := range names {
		if dependencies[name] {
			return true
		}
	}
	return false
}

// ProjectDialect is projectDialect: a project with exactly one family of SQL drivers; anything else is ambiguous.
// The result is "" where TypeScript returns undefined.
func ProjectDialect(fileSystem vfs.FS, root string) string {
	return driverDialect(readManifest(fileSystem, root, "dependencies", "devDependencies"))
}

// Workspace migrations can rely on a peer driver supplied by the consumer.
func MigrationPackageDialect(fileSystem vfs.FS, root string) string {
	return driverDialect(readManifest(fileSystem, root, "dependencies", "devDependencies", "peerDependencies"))
}

func driverDialect(dependencies map[string]bool) string {
	postgres := dependsOnAny(dependencies, postgresPackages)
	mysql := dependsOnAny(dependencies, mysqlPackages)
	if postgres != mysql {
		if postgres {
			return "postgres"
		}
		return "mysql"
	}
	return ""
}

func entryFor(tables *jskit.Map[string, *model.MigrationTableEntry], name string) *model.MigrationTableEntry {
	key := TableKey(name)
	if existing, found := tables.Get(key); found {
		return existing
	}
	created := &model.MigrationTableEntry{
		Opaque:            false,
		Indexes:           []model.SchemaIndex{},
		Others:            []model.OtherIndex{},
		Mentioned:         jskit.NewSet[string](),
		ExpressionColumns: jskit.NewSet[string](),
		PatternColumns:    jskit.NewSet[string](),
	}
	tables.Set(key, created)
	return created
}

// A plain btree over columns counts as coverage; partial and other methods only silence rules,
// through
// `mentioned` (any plain column they touch) and `others` (their key lists). Columns inside
// expression keys go to
// `expressionColumns` instead, because a plain filter on the column cannot use such an index.
func recordIndex(tables *jskit.Map[string, *model.MigrationTableEntry], created model.IndexCreation) {
	entry := entryFor(tables, created.Table)
	method := created.Method
	if method == "" {
		method = "btree"
	}
	// Leading wildcards need trigram support. The migration summary cannot prove
	// that a query implies the predicate of a partial index.
	accessMethod := jskit.ToLowerCase(method)
	if !created.Partial && (accessMethod == "gin" || accessMethod == "gist") {
		for _, key := range created.Keys {
			if key.Column != "" && key.Opclass == accessMethod+"_trgm_ops" {
				entry.PatternColumns.Add(key.Column)
			}
		}
	}
	plain := true
	for _, key := range created.Keys {
		if key.Column == "" || key.Opclass != "" {
			plain = false
			break
		}
	}
	if accessMethod == "btree" && !created.Partial && plain {
		keys := make([]model.SchemaIndexKey, 0, len(created.Keys))
		for _, key := range created.Keys {
			keys = append(keys, model.SchemaIndexKey{Column: key.Column})
		}
		entry.Indexes = append(entry.Indexes, model.SchemaIndex{Keys: keys, Unique: created.Unique, Primary: false, Method: "btree"})
		return
	}
	otherKeys := make([]model.OtherIndexKey, 0, len(created.Keys))
	for _, key := range created.Keys {
		otherKeys = append(otherKeys, model.OtherIndexKey{Column: key.Column, Columns: key.Columns})
	}
	entry.Others = append(entry.Others, model.OtherIndex{Unique: created.Unique, Keys: otherKeys, Method: method, Partial: created.Partial})
	for _, key := range created.Keys {
		if key.Column != "" {
			entry.Mentioned.Add(key.Column)
		}
		for _, column := range key.Columns {
			entry.ExpressionColumns.Add(column)
		}
	}
}

// directEntries lists a folder as the Dirents of node's readdirSync(directory, { withFileTypes: true }): a symbolic
// link is neither a file nor a directory there. An unreadable folder has no entries.
func directEntries(fileSystem vfs.FS, directory string) []Dirent {
	entries := fileSystem.GetAccessibleEntries(directory)
	isLink := func(name string) bool {
		_, linked := entries.Symlinks[name]
		return linked
	}
	parent := directory
	listed := []Dirent{}
	for _, name := range entries.Directories {
		listed = append(listed, Dirent{Name: name, ParentPath: &parent, IsDir: !isLink(name)})
	}
	for _, name := range entries.Files {
		listed = append(listed, Dirent{Name: name, ParentPath: &parent, IsFile: !isLink(name)})
	}
	jskit.SortStable(listed, func(left, right Dirent) int { return jskit.CompareStrings(left.Name, right.Name) })
	return listed
}

func migrationDirectories(fileSystem vfs.FS, root string) []string {
	found := []string{}
	var visit func(directory string, depth int)
	visit = func(directory string, depth int) {
		for _, entry := range directEntries(fileSystem, directory) {
			if !entry.IsDir || strings.HasPrefix(entry.Name, ".") || skippedDirectories.Has(entry.Name) {
				continue
			}
			child := joinPath(directory, entry.Name)
			if migrationDirectory.Test(entry.Name) {
				found = append(found, child)
			} else if depth < maxSearchDepth {
				visit(child, depth+1)
			}
		}
	}
	visit(root, 0)
	return found
}

// entriesOf lists a folder and everything below it (readdirSync with `recursive: true`); a symbolic link is not followed.
// A folder can disappear between discovery and reading (another process cleaning up); it then has
// no files.
func entriesOf(fileSystem vfs.FS, directory string) []Dirent {
	listed := []Dirent{}
	for _, entry := range directEntries(fileSystem, directory) {
		listed = append(listed, entry)
		if entry.IsDir {
			listed = append(listed, entriesOf(fileSystem, joinPath(directory, entry.Name))...)
		}
	}
	return listed
}

// DirentFolder is direntFolder: a `baseline` folder holds the schema the dated migrations start from, so it replays
// first. Node before 20.12 names a directory entry's folder `path`, which the current typings no longer declare.
func DirentFolder(entry Dirent) string {
	if entry.ParentPath != nil {
		return *entry.ParentPath
	}
	if entry.Path != nil {
		return *entry.Path
	}
	return ""
}

func isBaseline(filename string) bool {
	parts := baselineSeparators.Split(filename)
	if slices.Contains(parts, "baseline") {
		return true
	}
	// A pre-migration schema dump seeds the numbered scripts in its own folder.
	base := strings.ReplaceAll(parts[len(parts)-1], "_", "-")
	return base == "pre-migrations-schema.sql" || base == "pre-migration-schema.sql"
}

func boolNumber(value bool) int {
	if value {
		return 1
	}
	return 0
}

func compareReplayOrder(left string, right string) int {
	baselineOrder := boolNumber(isBaseline(right)) - boolNumber(isBaseline(left))
	if baselineOrder != 0 {
		return baselineOrder
	}
	// Numeric, as migration discovery orders them, so unpadded numbering (`V2__`, `V10__`) replays in order.
	return jskit.LocaleCompareNumeric(left, right)
}

// MigrationDialect identifies a database-specific migration directory.
func MigrationDialect(directory string) string {
	switch strings.ToLower(path.Base(directory)) {
	case "postgres", "postgresql", "pg":
		return "postgres"
	case "mysql", "mariadb":
		return "mysql"
	case "sqlite", "sqlite3":
		return "sqlite"
	case "sqlserver", "mssql":
		return "sqlserver"
	case "h2":
		return "h2"
	}
	return ""
}

// A pair like init_pg.sql and init_mysql.sql defines alternative histories.
// A lone suffix is not enough to split a normal sequence of migrations.
func siblingDumpDialects(files []string) map[string]string {
	type dump struct {
		file, dialect string
	}
	groups := make(map[string][]dump)
	for _, file := range files {
		if !strings.HasSuffix(file, ".sql") {
			continue
		}
		stem := strings.TrimSuffix(path.Base(file), ".sql")
		separator := strings.LastIndexAny(stem, "_.-")
		if separator <= 0 {
			continue
		}
		if dialect := MigrationDialect(stem[separator+1:]); dialect != "" {
			prefix := path.Join(path.Dir(file), stem[:separator])
			groups[prefix] = append(groups[prefix], dump{file, dialect})
		}
	}
	dialects := make(map[string]string)
	for _, group := range groups {
		if slices.ContainsFunc(group, func(item dump) bool { return item.dialect != group[0].dialect }) {
			for _, item := range group {
				dialects[item.file] = item.dialect
			}
		}
	}
	return dialects
}

func migrationFiles(fileSystem vfs.FS, directories []string) (files, owners, changelogs []string) {
	owners = directories
	for _, directory := range directories {
		inDirectory := []string{}
		var databases []string
		for _, entry := range entriesOf(fileSystem, directory) {
			if entry.IsDir && DirentFolder(entry) == directory && MigrationDialect(entry.Name) != "" {
				databases = append(databases, joinPath(directory, entry.Name))
			}
			if entry.IsFile && migrationFile.Test(entry.Name) && !strings.HasSuffix(entry.Name, ".d.ts") {
				inDirectory = append(inDirectory, joinPath(DirentFolder(entry), entry.Name))
			} else if entry.IsFile && (strings.HasSuffix(entry.Name, ".yaml") || strings.HasSuffix(entry.Name, ".yml")) {
				changelogs = append(changelogs, joinPath(DirentFolder(entry), entry.Name))
			}
		}
		// Sibling database folders define alternative histories. Ordinary version
		// folders and projects with a single database keep one replay order.
		if len(databases) > 1 {
			owners = append(owners, databases...)
		}
		jskit.SortStable(inDirectory, compareReplayOrder)
		files = append(files, inDirectory...)
	}
	return files, owners, changelogs
}

// The innermost migrations folder holding a file; tables with the same name in different folders
// are unrelated. The result is nil where TypeScript returns undefined.
func owningDirectory(directories []string, filename string) *string {
	inside := []string{}
	for _, directory := range directories {
		if system.IsPathInside(directory, filename) {
			inside = append(inside, directory)
		}
	}
	jskit.SortStable(inside, func(left, right string) int { return jskit.Length(right) - jskit.Length(left) })
	if len(inside) == 0 {
		return nil
	}
	return &inside[0]
}

func indexIncludesColumn(index model.LiveIndex, columns []string) bool {
	includes := func(column string) bool {
		for _, candidate := range columns {
			if candidate == column {
				return true
			}
		}
		return false
	}
	for _, key := range index.Keys {
		if key.Column != "" && includes(key.Column) {
			return true
		}
		for _, column := range key.Columns {
			if includes(column) {
				return true
			}
		}
	}
	return false
}

func renameMigrationIndex(index *model.LiveIndex, rename *migrationRename) {
	if rename.table != "" && TableKey(index.Table) != rename.table {
		return
	}
	switch {
	case rename.possibleNames != nil:
		if rename.possibleNames[index.Spelling] {
			index.PossibleRename = true
		}
	case rename.index:
		// RENAME CONSTRAINT renames its backing index, but not an unrelated regular index.
		if indexSpelling(*index) == rename.from && (rename.table == "" || index.Constraint) {
			index.Name = projectIndexesEventsIndexName(rename.to)
			index.Spelling = identifierSpelling(rename.to)
		}
	case rename.table != "":
		// Parsed keys can be shared by concurrent replays of a cached migration.
		index.Keys = slices.Clone(index.Keys)
		for position, key := range index.Keys {
			if key.Column != "" && key.Spelling == rename.from {
				index.Keys[position].Column = TableKey(rename.to)
				index.Keys[position].Spelling = identifierSpelling(rename.to)
			}
		}
	case TableKey(index.Table) == rename.from:
		index.Table = rename.to
	}
}

// applyMigrationEvent updates live indexes for one migration step, keeping creation order.
// When create replaces an existing index of the same name on the same table and directory,
// it removes the earlier entry before appending the new one.
func applyMigrationEvent(
	live []model.LiveIndex,
	event migrationEvent,
	filename string,
	directory *string,
	opaqueTables *jskit.Set[string],
) []model.LiveIndex {
	sameDirectory := func(index model.LiveIndex) bool {
		if index.Directory == nil || directory == nil {
			return index.Directory == nil && directory == nil
		}
		return *index.Directory == *directory
	}
	// A dropped or renamed table is the one created in the same migrations folder.
	onTable := func(index model.LiveIndex, table string) bool {
		return sameDirectory(index) && TableKey(index.Table) == table
	}
	create := event.create
	if event.dropPrimary != "" {
		return dropPrimaryKey(live, event.dropPrimary, sameDirectory)
	}
	if event.postgres && event.change != nil {
		return applyConstraintChange(live, *event.change, sameDirectory)
	}
	if event.opaque != "" {
		opaqueTables.Add(TableKey(event.opaque))
		return live
	}
	if create != nil {
		created := model.LiveIndex{IndexCreation: *create, File: filename, At: event.at, Directory: directory}
		// An index of the same name on the table is replaced, not added next to itself.
		if create.Name != "" {
			if found := lastSameName(live, create, sameDirectory); found >= 0 {
				created.ConditionalRebuild = event.concurrentIfMissing && live[found].File != filename
				copy(live[found:], live[found+1:])
				live = live[:len(live)-1]
			}
		}
		if event.postgres && create.Name == "" && create.Unique && create.Constraint {
			return addImplicitUnique(live, created, event.guardedReplacement, sameDirectory)
		}
		return append(live, created)
	}
	if event.dropTables != nil {
		n := 0
		for _, index := range live {
			if !sameDirectory(index) || !slices.Contains(event.dropTables, TableKey(index.Table)) {
				live[n] = index
				n++
			}
		}
		clear(live[n:])
		return live[:n]
	}
	if event.dropColumns != nil {
		table, columns := event.dropColumns.table, event.dropColumns.columns
		n := 0
		for _, index := range live {
			if !onTable(index, table) || !indexIncludesColumn(index, columns) {
				live[n] = index
				n++
			}
		}
		clear(live[n:])
		return live[:n]
	}
	if event.rename != nil {
		for position := range live {
			if sameDirectory(live[position]) {
				renameMigrationIndex(&live[position], event.rename)
			}
		}
		return live
	}
	if len(event.drop) == 0 {
		return live
	}
	n := 0
	for _, index := range live {
		protected := index.Constraint && (event.postgres || index.Spelling == "")
		if index.Name == "" || protected || !sameDirectory(index) || (event.dropOnTable != "" && TableKey(index.Table) != event.dropOnTable) {
			live[n] = index
			n++
			continue
		}
		dropped := false
		for _, name := range event.drop {
			if name == index.Name {
				dropped = true
				break
			}
		}
		if !dropped {
			live[n] = index
			n++
		}
	}
	clear(live[n:])
	return live[:n]
}

func dropPrimaryKey(live []model.LiveIndex, table string, sameDirectory func(model.LiveIndex) bool) []model.LiveIndex {
	candidate := -1
	for position, index := range live {
		if !index.Primary || !sameDirectory(index) || !samePostgresTable(index.Table, table) {
			continue
		}
		if candidate >= 0 {
			return live
		}
		candidate = position
	}
	if candidate >= 0 {
		return slices.Delete(live, candidate, candidate+1)
	}
	return live
}

// lastSameName is the position of the latest index of the same name on the same table and directory, or -1.
func lastSameName(live []model.LiveIndex, create *model.IndexCreation, sameDirectory func(model.LiveIndex) bool) int {
	tableKey := TableKey(create.Table)
	for i := len(live) - 1; i >= 0; i-- {
		index := live[i]
		if index.Name == create.Name && sameDirectory(index) && TableKey(index.Table) == tableKey {
			if strings.Contains(index.Table, ".") && strings.Contains(create.Table, ".") && !samePostgresTable(index.Table, create.Table) {
				continue
			}
			return i
		}
	}
	return -1
}

// decodeUTF8 is buffer.toString('utf8'): each byte that is not valid UTF-8 becomes U+FFFD.
func decodeUTF8(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	return string([]rune(string(raw)))
}

// migrationRead is one migration's events, or why it has none.
type migrationRead struct {
	events     []migrationEvent
	isolated   bool
	skipped    bool
	unreadable bool
	// failure is what reading or analyzing the file panicked with; the scan stops at that file.
	failure any
}

// MigrationCache caches migration file parses and directory scans across concurrent programs
// and schema checks within one session. Zero value is ready to use.
type MigrationCache struct {
	scans sync.Map // root -> *migrationScanEntry
	reads sync.Map // filename -> *migrationReadEntry
}

// NewMigrationCache returns an empty session-scoped migration cache.
func NewMigrationCache() *MigrationCache { return &MigrationCache{} }

type migrationScanEntry struct {
	once sync.Once
	scan *MigrationScan
}

type migrationReadEntry struct {
	once sync.Once
	read migrationRead
}

// MigrationCacheProvider lets a session-scoped file system share a MigrationCache.
type MigrationCacheProvider interface {
	LoadwiseMigrationCache() *MigrationCache
}

func migrationCacheOf(fileSystem vfs.FS) *MigrationCache {
	if provider, ok := fileSystem.(MigrationCacheProvider); ok {
		return provider.LoadwiseMigrationCache()
	}
	return nil
}

// readMigrations reads and analyzes files concurrently; the results keep the files' order.
func readMigrations(fileSystem vfs.FS, files []string) []migrationRead {
	cache := migrationCacheOf(fileSystem)
	readOne := func(filename string) migrationRead {
		if cache == nil {
			return readMigration(fileSystem, filename)
		}
		loaded, found := cache.reads.Load(filename)
		if !found {
			loaded, _ = cache.reads.LoadOrStore(filename, &migrationReadEntry{})
		}
		entry := loaded.(*migrationReadEntry)
		entry.once.Do(func() {
			entry.read = readMigration(fileSystem, filename)
		})
		return entry.read
	}
	results := make([]migrationRead, len(files))
	next := make(chan int)
	var group sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(files)) {
		group.Go(func() {
			for index := range next {
				results[index] = readOne(files[index])
			}
		})
	}
	for index := range files {
		next <- index
	}
	close(next)
	group.Wait()
	return results
}

func testCallback(statement *ast.Node, name string, position int) *ast.Node {
	if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
		return nil
	}
	call := statement.Expression()
	if !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != name || len(tsx.Arguments(call)) <= position {
		return nil
	}
	callback := tsx.Arguments(call)[position]
	if (ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) && ast.IsBlock(callback.Body()) {
		return callback.Body()
	}
	return nil
}

func databaseArgument(step *ast.Node, action string) string {
	if !ast.IsExpressionStatement(step) || !ast.IsAwaitExpression(step.Expression()) {
		return ""
	}
	call := step.Expression().Expression()
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || len(tsx.Arguments(call)) != 1 {
		return ""
	}
	name, database := call.Expression().Text(), tsx.Arguments(call)[0]
	if strings.HasPrefix(name, action) && strings.HasSuffix(name, "Database") && ast.IsIdentifier(database) {
		return database.Text()
	}
	return ""
}

func fixtureDatabase(suite *ast.Node, hook, action string) string {
	for _, statement := range tsx.Statements(suite) {
		body := testCallback(statement, hook, 0)
		if body == nil {
			continue
		}
		for _, step := range tsx.Statements(body) {
			if database := databaseArgument(step, action); database != "" {
				return database
			}
		}
	}
	return ""
}

func createsMemoryDatabase(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if !ast.IsNewExpression(node) || !ast.IsIdentifier(node.Expression()) || node.Expression().Text() != "Sequelize" {
		return tsx.ForEachChildUntil(node, createsMemoryDatabase)
	}
	args := tsx.Arguments(node)
	if len(args) != 1 || !ast.IsObjectLiteralExpression(args[0]) {
		return false
	}
	var sqlite, memory bool
	for _, option := range args[0].Properties() {
		if ast.IsSpreadAssignment(option) || option.Name() == nil || ast.IsComputedPropertyName(option.Name()) {
			return false
		}
		if ast.IsPropertyAssignment(option) && ast.IsStringLiteralLike(option.Initializer()) {
			switch option.Name().Text() {
			case "dialect":
				sqlite = option.Initializer().Text() == "sqlite"
			case "storage":
				memory = option.Initializer().Text() == ":memory:"
			}
		}
	}
	return sqlite && memory
}

// Tables created by setup hooks still compete with indexes in the test.
// Only a table created inside an individual case gets a private history.
func isolateTestTables(file *ast.SourceFile, suite *ast.Node, events []migrationEvent) {
	positions := file.GetPositionMap()
	tsx.ForEachDescendant(suite, func(statement *ast.Node) {
		body := testCallback(statement, "it", 1)
		if body == nil {
			body = testCallback(statement, "test", 1)
		}
		if body == nil {
			return
		}
		start, end := positions.UTF8ToUTF16(body.Pos()), positions.UTF8ToUTF16(body.End())
		first, _ := slices.BinarySearchFunc(events, start, func(event migrationEvent, at int) int { return event.at - at })
		owner := fmt.Sprintf("%s:%d", file.FileName(), start)
		local := make(map[string]bool)
		for i := first; i < len(events) && events[i].at < end; i++ {
			event := &events[i]
			if event.create == nil {
				continue
			}
			table := TableKey(event.create.Table)
			if event.createTable {
				local[table] = true
			}
			if local[table] {
				event.historyOwner = &owner
			}
		}
	})
}

// Keep a test's DDL separate from deployed migrations. Indexes inside the fixture still compete.
func isolatedMigrationFixture(source, filename string, events []migrationEvent) bool {
	if len(events) == 0 || strings.HasSuffix(filename, ".sql") {
		return false
	}
	stem := strings.TrimSuffix(filename, path.Ext(filename))
	suiteFile := (strings.HasSuffix(stem, ".spec") || strings.HasSuffix(stem, ".test")) &&
		strings.Contains(source, "beforeEach") && strings.Contains(source, "afterEach")
	testFile := strings.Contains(system.NormalizeSlashes(filename), "/__tests__/") &&
		strings.Contains(source, "beforeAll") && strings.Contains(source, "afterAll")
	if !suiteFile && !testFile {
		return false
	}
	parserPath := tspath.GetNormalizedAbsolutePath(filename, "/")
	options := ast.SourceFileParseOptions{FileName: parserPath, Path: tspath.Path(parserPath)}
	file := parser.ParseSourceFile(options, source, core.GetScriptKindFromFileName(filename))
	if len(file.Diagnostics()) != 0 {
		return false
	}
	first := tsx.ByteOffset(source, events[0].at)
	last := tsx.ByteOffset(source, events[len(events)-1].at)
	for _, statement := range file.Statements.Nodes {
		if testFile {
			body := testCallback(statement, "test", 1)
			if body == nil {
				body = testCallback(statement, "it", 1)
			}
			if body != nil && first >= body.Pos() && last < body.End() {
				return true
			}
		}
		suite := testCallback(statement, "describe", 1)
		if suite == nil || first < suite.Pos() || last >= suite.End() {
			continue
		}
		if slices.ContainsFunc(tsx.Statements(suite), setsUpMemoryDatabase) {
			// Destructive steps may depend on a shared setup index or table.
			if !slices.ContainsFunc(events, func(event migrationEvent) bool { return event.create == nil }) {
				isolateTestTables(file, suite, events)
			}
			return true
		}
		database := fixtureDatabase(suite, "beforeEach", "create")
		return database != "" && database == fixtureDatabase(suite, "afterEach", "drop")
	}
	return false
}

func setsUpMemoryDatabase(step *ast.Node) bool {
	setup := testCallback(step, "beforeEach", 0)
	return setup != nil && createsMemoryDatabase(setup)
}

func readMigration(fileSystem vfs.FS, filename string) (file migrationRead) {
	defer func() {
		if recovered := recover(); recovered != nil {
			file = migrationRead{failure: recovered}
		}
	}()
	size := int64(0)
	if info := fileSystem.Stat(filename); info != nil {
		size = info.Size()
	}
	if size > maxMigrationBytes {
		return migrationRead{skipped: true}
	}
	// readFileSync(filename, 'utf8') keeps a byte order mark as U+FEFF, which the file system's ReadFile drops, and
	// every offset of an event counts it.
	raw, readable := rule.ReadFileBytes(fileSystem, filename)
	if !readable {
		return migrationRead{unreadable: true}
	}
	source := decodeUTF8(raw)
	events := migrationEvents(source, filename)
	return migrationRead{events: events, isolated: isolatedMigrationFixture(source, filename, events)}
}

func scanMigrations(fileSystem vfs.FS, root string) *MigrationScan {
	files, directories, changelogs := migrationFiles(fileSystem, migrationDirectories(fileSystem, root))
	dumpDialects := siblingDumpDialects(files)
	postgres := postgresHistories{}
	// Indexes in creation order; a later drop removes those with its name.
	live := []model.LiveIndex{}
	var unreadable []string
	opaqueTables := jskit.NewSet[string]()
	for index, file := range readMigrations(fileSystem, files) {
		if file.failure != nil {
			panic(file.failure)
		}
		if file.unreadable {
			unreadable = append(unreadable, files[index])
			continue
		}
		if file.skipped {
			continue
		}
		filename := files[index]
		directory := owningDirectory(directories, filename)
		if dialect := dumpDialects[filename]; dialect != "" && directory != nil {
			owner := joinPath(*directory, dialect)
			directory = &owner
		}
		if file.isolated {
			directory = &filename
		}
		for _, event := range file.events {
			owner := directory
			if event.historyOwner != nil {
				owner = event.historyOwner
			}
			event.postgres = postgres.applies(fileSystem, root, filename, owner, event)
			live = applyMigrationEvent(live, event, filename, owner, opaqueTables)
		}
	}
	if len(dumpDialects) > 0 && len(changelogs) > 0 && len(live) > 0 {
		live = filterLiquibaseDrops(fileSystem, changelogs, live)
	}
	tables := jskit.NewMap[string, *model.MigrationTableEntry]()
	for _, index := range live {
		recordIndex(tables, index.IndexCreation)
	}
	for _, table := range opaqueTables.Values() {
		entryFor(tables, table).Opaque = true
	}
	return &MigrationScan{Tables: tables, Live: live, OpaqueTables: opaqueTables, unreadable: unreadable}
}

func migrationScan(context *rule.Context, root string) *MigrationScan {
	if sessionCache := migrationCacheOf(context.FS()); sessionCache != nil {
		loaded, found := sessionCache.scans.Load(root)
		if !found {
			loaded, _ = sessionCache.scans.LoadOrStore(root, &migrationScanEntry{})
		}
		entry := loaded.(*migrationScanEntry)
		entry.once.Do(func() {
			entry.scan = scanMigrations(context.FS(), root)
		})
		return entry.scan
	}
	var cache *jskit.Map[string, *MigrationScan]
	if inventory := SchemaInventory(context.Program); inventory != nil {
		cache = inventory.Migrations
	}
	if cache != nil {
		if cached, found := cache.Get(root); found && cached != nil {
			return cached
		}
	}
	result := scanMigrations(context.FS(), root)
	if cache != nil {
		cache.Set(root, result)
	}
	return result
}

// MigrationIndexes is migrationIndexes: indexes that migrations create, keyed by lower-case table name. Entities in
// TypeORM-style projects often omit indexes that a hand-written migration adds, so these silence the rules rather than
// being trusted blindly. It takes the context for the scan's inventory and the file system.
func MigrationIndexes(context *rule.Context, root string) *jskit.Map[string, *model.MigrationTableEntry] {
	return migrationScan(context, root).Tables
}

// MigrationDeclarations is migrationDeclarations: the indexes still live after every migration, each with its file and
// character offset, for rules that report at the declaration. `opaqueTables` lists tables whose index set is not fully
// read.
func MigrationDeclarations(context *rule.Context, root string) model.MigrationDeclarations {
	scan := migrationScan(context, root)
	// A concurrent program may have populated the cache before this scan.
	for _, file := range scan.unreadable {
		ReportSchemaSkip(context.FS(), file, "Could not read the migration file. Index coverage is incomplete.")
	}
	return model.MigrationDeclarations{Indexes: scan.Live, OpaqueTables: scan.OpaqueTables}
}
