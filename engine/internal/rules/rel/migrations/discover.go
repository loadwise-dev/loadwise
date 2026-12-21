package migrations

import (
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// discoverMigrations of lib/performance/migrations/discover.ts: the migration files of the Prisma and Drizzle
// folders, of the Knex and Sequelize configured folders and of the `migrations` folders under a root.

// Migration folders sit near the project root; deeper trees are vendored code or build output.
const maxMigrationSearchDepth = 6

var (
	skippedMigrationDirectories = map[string]bool{"node_modules": true, "dist": true, "build": true, "coverage": true}
	// Searching for migrations folders also skips build output and sample code.
	skippedSearchDirectories = map[string]bool{"out": true, "fixtures": true, "__fixtures__": true, "examples": true}
	migrationExtension       = jsre.MustCompile(`\.(?:sql|[cm]?[jt]s)$`, "i")
	nonMigrationFile         = jsre.MustCompile(`\.d\.[cm]?ts$|[.-](?:spec|test)\.[cm]?[jt]s$`, "i")
	prismaProviderLine       = jsre.MustCompile(`^[^\S\r\n\u2028\u2029]*provider\s*=\s*"([^"]+)"`, "m")
	dialectNames             = map[string]string{
		"postgresql": "postgres", "postgres": "postgres", "pg": "postgres", "cockroachdb": "postgres",
		"mysql": "mysql", "mariadb": "mysql", "singlestore": "mysql",
		"sqlite": "sqlite", "sqlite3": "sqlite", "better-sqlite3": "sqlite",
		"sqlserver": "sqlserver", "mssql": "sqlserver",
	}
)

// The driver packages of lib/performance/migrations/driver-packages.ts.
var (
	postgresDriverPackages = []string{
		"pg", "postgres", "pg-promise", "pg-native", "@neondatabase/serverless", "@vercel/postgres",
		"@mikro-orm/postgresql", "@medusajs/framework",
	}
	mysqlDriverPackages = []string{
		"mysql2", "mysql", "mariadb", "@planetscale/database", "@mikro-orm/mysql", "@mikro-orm/mariadb",
	}
	sqliteDriverPackages    = []string{"sqlite3", "better-sqlite3", "@mikro-orm/sqlite", "@mikro-orm/better-sqlite"}
	sqlServerDriverPackages = []string{"tedious", "mssql", "@mikro-orm/mssql"}
)

type migrationGroup struct {
	framework string
	directory string
	provider  string // "" where the TypeScript has null
	dialect   string // "" where the TypeScript has null
	files     []string
}

type migrationFile struct {
	path                 string
	framework            string
	dialect              string
	requireContainedRead bool
}

type migrationEntry struct {
	name   string
	isDir  bool
	isFile bool
	linked bool
}

func isOSFS(fileSystem vfs.FS) bool {
	return fileSystem == osvfs.FS()
}

// migrationEntries lists a folder as readdirSync(directory, { withFileTypes: true }) does: a symbolic link is neither
// a file nor a directory. An unreadable folder has no entries.
func migrationEntries(fileSystem vfs.FS, directory string) []migrationEntry {
	if isOSFS(fileSystem) {
		dirEntries, err := os.ReadDir(directory)
		if err != nil {
			return []migrationEntry{}
		}
		listed := make([]migrationEntry, 0, len(dirEntries))
		for _, entry := range dirEntries {
			mode := entry.Type()
			linked := mode&os.ModeSymlink != 0
			listed = append(listed, migrationEntry{
				name:   entry.Name(),
				isDir:  !linked && mode.IsDir(),
				isFile: !linked && mode.IsRegular(),
				linked: linked,
			})
		}
		slices.SortStableFunc(listed, func(left, right migrationEntry) int { return jskit.CompareStrings(left.name, right.name) })
		return listed
	}
	entries := fileSystem.GetAccessibleEntries(directory)
	listed := []migrationEntry{}
	for _, name := range entries.Directories {
		_, linked := entries.Symlinks[name]
		listed = append(listed, migrationEntry{name: name, isDir: !linked, linked: linked})
	}
	for _, name := range entries.Files {
		_, linked := entries.Symlinks[name]
		listed = append(listed, migrationEntry{name: name, isFile: !linked, linked: linked})
	}
	slices.SortStableFunc(listed, func(left, right migrationEntry) int { return jskit.CompareStrings(left.name, right.name) })
	return listed
}

func isSkippedMigrationDirectory(name string) bool {
	return strings.HasPrefix(name, ".") || skippedMigrationDirectories[name]
}

func isMigrationFile(name string) bool {
	return migrationExtension.Test(name) && !nonMigrationFile.Test(name)
}

// Linked files are read; linked directories are not followed, to avoid cycles.
func listMigrationFiles(fileSystem vfs.FS, directory string) []string {
	files := []string{}
	for _, entry := range migrationEntries(fileSystem, directory) {
		target := path.Join(directory, entry.name)
		if entry.isDir {
			if !isSkippedMigrationDirectory(entry.name) {
				files = append(files, listMigrationFiles(fileSystem, target)...)
			}
		} else if isMigrationFile(entry.name) && (entry.isFile || entry.linked && fileSystem.FileExists(target)) {
			files = append(files, target)
		}
	}
	return files
}

func findMigrationDirectories(fileSystem vfs.FS, root string) []string {
	if !isOSFS(fileSystem) {
		found := []string{}
		var walk func(directory string, depth int)
		walk = func(directory string, depth int) {
			for _, entry := range migrationEntries(fileSystem, directory) {
				if !entry.isDir || isSkippedMigrationDirectory(entry.name) || skippedSearchDirectories[entry.name] {
					continue
				}
				target := path.Join(directory, entry.name)
				if strings.ToLower(entry.name) == "migrations" {
					found = append(found, target)
				} else if depth < maxMigrationSearchDepth {
					walk(target, depth+1)
				}
			}
		}
		walk(root, 0)
		return found
	}
	type dirItem struct {
		directory string
		depth     int
	}
	workers := min(max(runtime.GOMAXPROCS(0), 1), 8)
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		found []string
		sem   = make(chan struct{}, workers)
		walk  func(item dirItem)
	)
	walk = func(item dirItem) {
		defer wg.Done()
		var subdirs []dirItem
		dirEntries, err := os.ReadDir(item.directory)
		if err != nil {
			return
		}
		for _, entry := range dirEntries {
			mode := entry.Type()
			if mode&os.ModeSymlink != 0 || !mode.IsDir() {
				continue
			}
			name := entry.Name()
			if isSkippedMigrationDirectory(name) || skippedSearchDirectories[name] {
				continue
			}
			target := path.Join(item.directory, name)
			if strings.ToLower(name) == "migrations" {
				mu.Lock()
				found = append(found, target)
				mu.Unlock()
			} else if item.depth < maxMigrationSearchDepth {
				subdirs = append(subdirs, dirItem{directory: target, depth: item.depth + 1})
			}
		}
		for _, sub := range subdirs {
			select {
			case sem <- struct{}{}:
				wg.Add(1)
				go func(next dirItem) {
					defer func() { <-sem }()
					walk(next)
				}(sub)
			default:
				wg.Add(1)
				walk(sub)
			}
		}
	}
	wg.Add(1)
	walk(dirItem{directory: root, depth: 0})
	wg.Wait()
	slices.Sort(found)
	return found
}

func normalizeDialect(name string) string {
	return dialectNames[strings.ToLower(name)]
}

func pathExists(fileSystem vfs.FS, target string) bool {
	if isOSFS(fileSystem) {
		_, err := os.Stat(target)
		return err == nil
	}
	return fileSystem.FileExists(target) || fileSystem.DirectoryExists(target)
}

func resolvePath(root string, target string) string {
	target = system.NormalizeSlashes(target)
	if path.IsAbs(target) || len(target) > 1 && target[1] == ':' {
		return path.Clean(target)
	}
	return path.Join(root, target)
}

func prismaProvider(fileSystem vfs.FS, migrationsDirectory string) string {
	lock, ok := fileSystem.ReadFile(path.Join(migrationsDirectory, "migration_lock.toml"))
	if !ok {
		return ""
	}
	if match := prismaProviderLine.Exec(lock); match != nil {
		return match.Groups[1]
	}
	return ""
}

type packageManifest struct {
	prismaSchema    string
	dependencies    map[string]any
	devDependencies map[string]any
}

// readManifest keeps only the fields discovery reads, each when it has the documented type.
func readManifest(fileSystem vfs.FS, file string) *packageManifest {
	parsed, err := system.ParseJsonFile(fileSystem, file)
	if err != nil {
		return nil
	}
	object, isObject := parsed.(map[string]any)
	if !isObject {
		return nil
	}
	manifest := &packageManifest{}
	if prisma, ok := object["prisma"].(map[string]any); ok {
		manifest.prismaSchema, _ = prisma["schema"].(string)
	}
	manifest.dependencies, _ = object["dependencies"].(map[string]any)
	manifest.devDependencies, _ = object["devDependencies"].(map[string]any)
	return manifest
}

func prismaGroups(fileSystem vfs.FS, root string) []migrationGroup {
	candidates := []string{}
	if manifest := readManifest(fileSystem, path.Join(root, "package.json")); manifest != nil && manifest.prismaSchema != "" {
		candidates = append(candidates, resolvePath(root, path.Dir(system.NormalizeSlashes(manifest.prismaSchema))))
	}
	candidates = append(candidates, path.Join(root, "prisma"), root)
	for _, directory := range candidates {
		migrations := path.Join(directory, "migrations")
		if !fileSystem.DirectoryExists(migrations) || !pathExists(fileSystem, path.Join(migrations, "migration_lock.toml")) {
			continue
		}
		provider := prismaProvider(fileSystem, migrations)
		entries := migrationEntries(fileSystem, migrations)
		files := []string{}
		if isOSFS(fileSystem) && len(entries) > 16 {
			present := make([]string, len(entries))
			workers := min(max(runtime.GOMAXPROCS(0), 1), 8)
			var wg sync.WaitGroup
			chunk := (len(entries) + workers - 1) / workers
			for start := 0; start < len(entries); start += chunk {
				end := min(start+chunk, len(entries))
				wg.Add(1)
				go func(lo, hi int) {
					defer wg.Done()
					for i := lo; i < hi; i++ {
						entry := entries[i]
						if !entry.isDir {
							continue
						}
						file := path.Join(migrations, entry.name, "migration.sql")
						if _, err := os.Stat(file); err == nil {
							present[i] = file
						}
					}
				}(start, end)
			}
			wg.Wait()
			for _, file := range present {
				if file != "" {
					files = append(files, file)
				}
			}
		} else {
			for _, entry := range entries {
				file := path.Join(migrations, entry.name, "migration.sql")
				if entry.isDir && pathExists(fileSystem, file) {
					files = append(files, file)
				}
			}
		}
		return []migrationGroup{{framework: "prisma", directory: migrations, provider: provider, dialect: normalizeDialect(provider), files: files}}
	}
	return nil
}

func hasAnyPackage(dependencies map[string]any, names []string) bool {
	for _, name := range names {
		if _, found := dependencies[name]; found {
			return true
		}
	}
	return false
}

type packageDialectHints struct {
	dialects          []string
	replacesDevSqlite bool
	setAsideSqlite    bool
}

// packageHints are the dialects declared by the nearest package.json that names a database driver.
func packageHints(fileSystem vfs.FS, startDirectory string, allowDevSqlServer bool) packageDialectHints {
	devSqlServer := false
	for directory := path.Clean(startDirectory); ; directory = path.Dir(directory) {
		if manifest := readManifest(fileSystem, path.Join(directory, "package.json")); manifest != nil {
			dependencies := map[string]any{}
			for name, value := range manifest.dependencies {
				dependencies[name] = value
			}
			for name, value := range manifest.devDependencies {
				dependencies[name] = value
			}
			dialects := []string{}
			if hasAnyPackage(dependencies, postgresDriverPackages) {
				dialects = append(dialects, "postgres")
			}
			if hasAnyPackage(dependencies, mysqlDriverPackages) {
				dialects = append(dialects, "mysql")
			}
			production := manifest.dependencies
			hasProductionPgOrMysql := hasAnyPackage(production, postgresDriverPackages) || hasAnyPackage(production, mysqlDriverPackages)
			hasProductionSqlServer := hasAnyPackage(production, sqlServerDriverPackages)
			sqliteDrivers := dependencies
			if hasProductionPgOrMysql || hasProductionSqlServer {
				sqliteDrivers = production
			}
			listsSqlite := hasAnyPackage(sqliteDrivers, sqliteDriverPackages)
			setAsideSqlite := listsSqlite && len(dialects) > 0
			if listsSqlite && !setAsideSqlite {
				dialects = append(dialects, "sqlite")
			}
			if hasProductionSqlServer {
				dialects = append(dialects, "sqlserver")
			}
			if len(dialects) > 0 {
				replacesDevSqlite := hasProductionSqlServer && !hasProductionPgOrMysql && !slices.Contains(dialects, "sqlite") &&
					hasAnyPackage(dependencies, sqliteDriverPackages)
				return packageDialectHints{dialects: dialects, replacesDevSqlite: replacesDevSqlite, setAsideSqlite: setAsideSqlite}
			}
			devSqlServer = devSqlServer || allowDevSqlServer && hasAnyPackage(dependencies, sqlServerDriverPackages)
		}
		if parent := path.Dir(directory); parent == directory || parent == "." || (len(directory) == 3 && directory[1] == ':' && directory[2] == '/') {
			break
		}
	}
	if devSqlServer {
		return packageDialectHints{dialects: []string{"sqlserver"}}
	}
	return packageDialectHints{}
}

type dialectSelection struct {
	dialect              string
	requireContainedRead bool
}

func resolveProjectDialect(fileSystem vfs.FS, root string, groups []migrationGroup) (dialectSelection, error) {
	fromConfigs := []string{}
	for _, group := range groups {
		if group.dialect != "" && !slices.Contains(fromConfigs, group.dialect) {
			fromConfigs = append(fromConfigs, group.dialect)
		}
	}
	hints := packageHints(fileSystem, root, len(fromConfigs) == 0)
	sqlServerOnly := len(hints.dialects) == 1 && hints.dialects[0] == "sqlserver"
	usePackageHints := len(hints.dialects) > 0 && (!sqlServerOnly || len(fromConfigs) == 0)
	candidates := fromConfigs
	if usePackageHints {
		candidates = hints.dialects
	}
	switch {
	case len(candidates) == 1:
		return dialectSelection{dialect: candidates[0], requireContainedRead: !usePackageHints && hints.replacesDevSqlite}, nil
	case len(candidates) > 1:
		return dialectSelection{}, rule.Unsupported("This project uses multiple migration dialects. Pass --dialect postgres, mysql, sqlite, or sqlserver.")
	}
	return dialectSelection{}, rule.Unsupported("Cannot tell the database dialect of these migrations. Pass --dialect postgres, mysql, sqlite, or sqlserver.")
}

func sortedUniquePaths(files []string) []string {
	unique := []string{}
	seen := map[string]bool{}
	for _, file := range files {
		resolved := path.Clean(file)
		if !seen[resolved] {
			seen[resolved] = true
			unique = append(unique, resolved)
		}
	}
	slices.SortStableFunc(unique, jskit.LocaleCompareNumeric)
	return unique
}

// Prisma and Drizzle folders are recognized by their files.
func frameworkForSQLFile(fileSystem vfs.FS, file string, drizzleDirectories map[string]bool) string {
	directory := path.Dir(file)
	if path.Base(file) == "migration.sql" && pathExists(fileSystem, path.Join(directory, "..", "migration_lock.toml")) {
		return "prisma"
	}
	if drizzleDirectories[directory] || pathExists(fileSystem, path.Join(directory, "meta", "_journal.json")) {
		return "drizzle"
	}
	return "sql"
}

func groupMigrationFiles(fileSystem vfs.FS, root string, groups []migrationGroup, hintGroups []migrationGroup) ([]migrationFile, error) {
	drizzleDirectories := map[string]bool{}
	for _, group := range groups {
		if group.framework == "drizzle" {
			drizzleDirectories[group.directory] = true
		}
	}
	var projectDialect *dialectSelection
	files := []migrationFile{}
	seen := map[string]bool{}
	for _, group := range groups {
		for _, file := range sortedUniquePaths(group.files) {
			if seen[file] {
				continue
			}
			seen[file] = true
			framework := "code"
			if strings.HasSuffix(strings.ToLower(file), ".sql") {
				framework = frameworkForSQLFile(fileSystem, file, drizzleDirectories)
			}
			knownDialect := group.dialect
			if framework == "prisma" {
				if dialect := normalizeDialect(prismaProvider(fileSystem, path.Dir(path.Dir(file)))); dialect != "" {
					knownDialect = dialect
				}
			}
			selection := dialectSelection{dialect: knownDialect}
			if knownDialect == "" {
				if projectDialect == nil {
					resolved, err := resolveProjectDialect(fileSystem, root, hintGroups)
					if err != nil {
						return nil, err
					}
					projectDialect = &resolved
				}
				selection = *projectDialect
			}
			files = append(files, migrationFile{path: file, framework: framework, dialect: selection.dialect, requireContainedRead: selection.requireContainedRead})
		}
	}
	slices.SortStableFunc(files, func(left, right migrationFile) int { return jskit.LocaleCompareNumeric(left.path, right.path) })
	return files, nil
}

func discoverGroups(fileSystem vfs.FS, root string) ([]migrationGroup, error) {
	drizzle, err := drizzleGroups(fileSystem, root)
	if err != nil {
		return nil, err
	}
	groups := append(prismaGroups(fileSystem, root), drizzle...)
	claimed := map[string]bool{}
	for _, group := range groups {
		claimed[group.directory] = true
	}
	configured, err := configuredDirectories(fileSystem, root)
	if err != nil {
		return nil, err
	}
	for _, directory := range append(configured, findMigrationDirectories(fileSystem, root)...) {
		if claimed[directory] {
			continue
		}
		claimed[directory] = true
		groups = append(groups, migrationGroup{framework: "directory", directory: directory, files: listMigrationFiles(fileSystem, directory)})
	}
	return groups, nil
}

// discoverMigrations returns the ordered migration files with their framework and dialect. A group of an
// unsupported provider is skipped.
func discoverMigrations(fileSystem vfs.FS, root string) ([]migrationFile, error) {
	allGroups, err := discoverGroups(fileSystem, root)
	if err != nil {
		return nil, err
	}
	supported := []migrationGroup{}
	for _, group := range allGroups {
		if len(group.files) > 0 && (group.provider == "" || group.dialect != "") {
			supported = append(supported, group)
		}
	}
	return groupMigrationFiles(fileSystem, root, supported, allGroups)
}
