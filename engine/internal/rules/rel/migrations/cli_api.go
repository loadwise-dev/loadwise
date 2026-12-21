package migrations

import (
	"fmt"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// DefaultBaselineName is DEFAULT_BASELINE_NAME of enforce.ts.
const DefaultBaselineName = defaultBaselineName

// MaxHelperWork is MAX_HELPER_WORK of extract-code.ts.
const MaxHelperWork = maxHelperWork

// migrationRules is MIGRATION_RULES of lib/performance/migrations/operations.ts.
var migrationRules = []string{
	"migration-index-not-concurrent",
	"migration-concurrent-in-transaction",
	"migration-not-null-without-default",
	"migration-volatile-default",
	"migration-column-type-rewrite",
	"migration-set-not-null-scan",
	"migration-constraint-not-valid",
	"migration-constraint-without-index",
	"migration-breaking-drop",
	"migration-breaking-rename",
	"migration-missing-lock-timeout",
	"migration-table-access-exclusive-lock",
	"migration-table-rewrite-command",
	"migration-unparsed",
	"migration-mysql-table-copy",
	"migration-mysql-lock-unspecified",
	"migration-sqlserver-offline-index",
}

var knownRuleSet = func() map[string]bool {
	set := make(map[string]bool, len(migrationRules))
	for _, id := range migrationRules {
		set[id] = true
	}
	return set
}()

// KnownRules returns a copy of MIGRATION_RULES.
func KnownRules() []string {
	return append([]string(nil), migrationRules...)
}

// IsKnownRule reports whether id is a known migration rule id.
func IsKnownRule(id string) bool {
	return knownRuleSet[id]
}

// MigrationFile is the exported counterpart of migrationFile.
type MigrationFile struct {
	Path                 string
	Framework            string
	Dialect              string
	RequireContainedRead bool
}

// Discovery is MigrationDiscovery of lib/performance/types/migration-files.ts.
type Discovery struct {
	Files   []MigrationFile
	Skipped []string
	Notes   []string
}

// LoadedMigration is the exported counterpart of loadedMigration.
type LoadedMigration struct {
	MigrationFile
	Text        string
	DisplayPath string
}

// SkippedExternal counts external migration files skipped for a dialect in map insertion order.
type SkippedExternal struct {
	Dialect string
	Count   int
}

// CLIError is a user-facing configuration or input error that exits with code 2.
type CLIError struct {
	Message string
}

func (e *CLIError) Error() string { return e.Message }

func resolveProjectDialectCLI(fileSystem vfs.FS, root string, groups []migrationGroup, notes *[]string) (dialectSelection, error) {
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
		dialect := candidates[0]
		if usePackageHints && hints.setAsideSqlite {
			*notes = append(*notes, fmt.Sprintf(
				"Checked migrations as %s: package.json lists a %s driver and a SQLite driver. Pass --dialect sqlite to check them as SQLite.",
				dialect, dialect,
			))
		}
		return dialectSelection{dialect: dialect, requireContainedRead: !usePackageHints && hints.replacesDevSqlite}, nil
	case len(candidates) > 1:
		return dialectSelection{}, &CLIError{Message: "This project uses multiple migration dialects. Pass --dialect postgres, mysql, sqlite, or sqlserver."}
	}
	return dialectSelection{}, &CLIError{Message: "Cannot tell the database dialect of these migrations. Pass --dialect postgres, mysql, sqlite, or sqlserver."}
}

func groupFilesCLI(
	fileSystem vfs.FS,
	root string,
	groups []migrationGroup,
	explicitDialect string,
	notes *[]string,
	hintGroups []migrationGroup,
) ([]MigrationFile, error) {
	drizzleDirectories := map[string]bool{}
	for _, group := range groups {
		if group.framework == "drizzle" {
			drizzleDirectories[group.directory] = true
		}
	}
	var projectDialect *dialectSelection
	files := []MigrationFile{}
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
			knownDialect := explicitDialect
			if knownDialect == "" && framework == "prisma" {
				if dialect := normalizeDialect(prismaProvider(fileSystem, path.Dir(path.Dir(file)))); dialect != "" {
					knownDialect = dialect
				}
			}
			if knownDialect == "" {
				knownDialect = group.dialect
			}
			selection := dialectSelection{dialect: knownDialect}
			if knownDialect == "" {
				if projectDialect == nil {
					resolved, err := resolveProjectDialectCLI(fileSystem, root, hintGroups, notes)
					if err != nil {
						return nil, err
					}
					projectDialect = &resolved
				}
				selection = *projectDialect
			}
			files = append(files, MigrationFile{
				Path:                 file,
				Framework:            framework,
				Dialect:              selection.dialect,
				RequireContainedRead: selection.requireContainedRead,
			})
		}
	}
	slices.SortStableFunc(files, func(left, right MigrationFile) int {
		return jskit.LocaleCompareNumeric(left.Path, right.Path)
	})
	return files, nil
}

// Discover is discoverMigrations of lib/performance/migrations/discover.ts.
func Discover(fileSystem vfs.FS, root string, explicitDialect string) (Discovery, error) {
	allGroups, err := discoverGroups(fileSystem, root)
	if err != nil {
		return Discovery{}, err
	}
	groups := []migrationGroup{}
	for _, group := range allGroups {
		if len(group.files) > 0 {
			groups = append(groups, group)
		}
	}
	skipped := []string{}
	if explicitDialect == "" {
		for _, group := range groups {
			if group.provider != "" && group.dialect == "" {
				skipped = append(skipped, group.framework+" "+group.provider)
			}
		}
	}
	supported := []migrationGroup{}
	for _, group := range groups {
		if explicitDialect != "" || group.provider == "" || group.dialect != "" {
			supported = append(supported, group)
		}
	}
	notes := []string{}
	files, err := groupFilesCLI(fileSystem, root, supported, explicitDialect, &notes, allGroups)
	if err != nil {
		return Discovery{}, err
	}
	return Discovery{Files: files, Skipped: skipped, Notes: notes}, nil
}

// CollectPaths is collectPaths of lib/performance/migrations/discover.ts.
// inputs must be the raw CLI positional arguments (for error messages); resolved maps each input to its normalized absolute path.
func CollectPaths(fileSystem vfs.FS, inputs []string, resolved []string, explicitDialect string) (Discovery, error) {
	files := []MigrationFile{}
	skipped := []string{}
	notes := []string{}
	for index, input := range inputs {
		target := resolved[index]
		if !pathExists(fileSystem, target) {
			return Discovery{}, &CLIError{Message: "Migration path does not exist: " + input}
		}
		if fileSystem.DirectoryExists(target) {
			discovered, err := Discover(fileSystem, target, explicitDialect)
			if err != nil {
				return Discovery{}, err
			}
			skipped = append(skipped, discovered.Skipped...)
			notes = append(notes, discovered.Notes...)
			if len(discovered.Files) > 0 {
				files = append(files, discovered.Files...)
			} else {
				group := migrationGroup{
					framework: "directory",
					directory: target,
					files:     listMigrationFiles(fileSystem, target),
				}
				grouped, err := groupFilesCLI(fileSystem, target, []migrationGroup{group}, explicitDialect, &notes, []migrationGroup{group})
				if err != nil {
					return Discovery{}, err
				}
				files = append(files, grouped...)
			}
		} else {
			dir := path.Dir(target)
			group := migrationGroup{
				framework: "directory",
				directory: dir,
				files:     []string{target},
			}
			grouped, err := groupFilesCLI(fileSystem, dir, []migrationGroup{group}, explicitDialect, &notes, []migrationGroup{group})
			if err != nil {
				return Discovery{}, err
			}
			files = append(files, grouped...)
		}
	}
	unique := make([]MigrationFile, 0, len(files))
	indexByPath := map[string]int{}
	for _, file := range files {
		if existing, found := indexByPath[file.Path]; found {
			unique[existing] = file
			continue
		}
		indexByPath[file.Path] = len(unique)
		unique = append(unique, file)
	}
	seenNotes := map[string]bool{}
	uniqueNotes := []string{}
	for _, note := range notes {
		if !seenNotes[note] {
			seenNotes[note] = true
			uniqueNotes = append(uniqueNotes, note)
		}
	}
	return Discovery{Files: unique, Skipped: skipped, Notes: uniqueNotes}, nil
}

// LoadMigrations is readMigrations of lib/performance/migrations/cli.ts.
func LoadMigrations(fileSystem vfs.FS, files []MigrationFile, root string, selectedPaths []string) ([]LoadedMigration, []SkippedExternal, error) {
	needContained := false
	for _, file := range files {
		if file.RequireContainedRead || file.Dialect == "sqlite" || file.Dialect == "sqlserver" {
			needContained = true
			break
		}
	}
	allowedRoots := []string{}
	if needContained {
		if len(selectedPaths) > 0 {
			for _, selected := range selectedPaths {
				allowedRoots = append(allowedRoots, fileSystem.Realpath(selected))
			}
		} else {
			allowedRoots = append(allowedRoots, fileSystem.Realpath(root))
		}
	}
	migrations := []LoadedMigration{}
	skippedOrder := []string{}
	skippedCounts := map[string]int{}
	if isOSFS(fileSystem) && len(files) > 16 {
		type loadResult struct {
			migration LoadedMigration
			loaded    bool
			skipped   bool
			err       error
		}
		results := make([]loadResult, len(files))
		workers := min(max(runtime.GOMAXPROCS(0), 1), 8)
		var wg sync.WaitGroup
		chunk := (len(files) + workers - 1) / workers
		for start := 0; start < len(files); start += chunk {
			end := min(start+chunk, len(files))
			wg.Add(1)
			go func(lo, hi int) {
				defer wg.Done()
				for i := lo; i < hi; i++ {
					file := files[i]
					readPath := file.Path
					if file.RequireContainedRead || file.Dialect == "sqlite" || file.Dialect == "sqlserver" {
						readPath = fileSystem.Realpath(file.Path)
						allowed := false
						if pathExists(fileSystem, readPath) {
							for _, allowedRoot := range allowedRoots {
								if isInside(allowedRoot, readPath) {
									allowed = true
									break
								}
							}
						}
						if !allowed {
							results[i] = loadResult{skipped: true}
							continue
						}
					}
					text, ok := fileSystem.ReadFile(readPath)
					if !ok {
						results[i] = loadResult{err: rule.Unsupported("migration %s cannot be read", file.Path)}
						continue
					}
					if !utf8.ValidString(text) {
						results[i] = loadResult{err: rule.Unsupported("migration %s is not valid UTF-8", file.Path)}
						continue
					}
					if file.Framework == "code" && !definesUpFunction(text, file.Path) {
						continue
					}
					results[i] = loadResult{
						loaded: true,
						migration: LoadedMigration{
							MigrationFile: file,
							Text:          text,
							DisplayPath:   migrationDisplayPath(file.Path, root),
						},
					}
				}
			}(start, end)
		}
		wg.Wait()
		for i, res := range results {
			if res.err != nil {
				return nil, nil, res.err
			}
			if res.skipped {
				dialect := files[i].Dialect
				if _, seen := skippedCounts[dialect]; !seen {
					skippedOrder = append(skippedOrder, dialect)
				}
				skippedCounts[dialect]++
				continue
			}
			if res.loaded {
				migrations = append(migrations, res.migration)
			}
		}
		skipped := make([]SkippedExternal, 0, len(skippedOrder))
		for _, dialect := range skippedOrder {
			skipped = append(skipped, SkippedExternal{Dialect: dialect, Count: skippedCounts[dialect]})
		}
		return migrations, skipped, nil
	}
	for _, file := range files {
		readPath := file.Path
		if file.RequireContainedRead || file.Dialect == "sqlite" || file.Dialect == "sqlserver" {
			readPath = fileSystem.Realpath(file.Path)
			allowed := false
			if pathExists(fileSystem, readPath) {
				for _, allowedRoot := range allowedRoots {
					if isInside(allowedRoot, readPath) {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				if _, seen := skippedCounts[file.Dialect]; !seen {
					skippedOrder = append(skippedOrder, file.Dialect)
				}
				skippedCounts[file.Dialect]++
				continue
			}
		}
		text, ok := fileSystem.ReadFile(readPath)
		if !ok {
			return nil, nil, rule.Unsupported("migration %s cannot be read", file.Path)
		}
		if !utf8.ValidString(text) {
			return nil, nil, rule.Unsupported("migration %s is not valid UTF-8", file.Path)
		}
		if file.Framework == "code" && !definesUpFunction(text, file.Path) {
			continue
		}
		migrations = append(migrations, LoadedMigration{
			MigrationFile: file,
			Text:          text,
			DisplayPath:   migrationDisplayPath(file.Path, root),
		})
	}
	skipped := make([]SkippedExternal, 0, len(skippedOrder))
	for _, dialect := range skippedOrder {
		skipped = append(skipped, SkippedExternal{Dialect: dialect, Count: skippedCounts[dialect]})
	}
	return migrations, skipped, nil
}

// HashMigration is hashMigration of enforce.ts.
func HashMigration(text string) string {
	return hashMigration(text)
}

// ReadBaseline is readBaseline of enforce.ts, returning nil when the file does not exist.
func ReadBaseline(fileSystem vfs.FS, baselineFile string) (map[string]string, error) {
	return readBaseline(fileSystem, baselineFile)
}

// BaselineKey returns the POSIX path of migrationPath relative to the directory containing baselineFile.
func BaselineKey(baselineFile string, migrationPath string) string {
	relative, ok := relativePath(path.Dir(baselineFile), migrationPath)
	if !ok {
		return system.ToPosixPath(migrationPath)
	}
	return system.ToPosixPath(relative)
}

// ReviewedReason returns the contextual reason when a valid loadwise-reviewed directive sits immediately above the finding.
func reviewedReason(lines []string, finding *rule.Finding, isSQLFile bool) (string, bool) {
	line, _ := finding.Get("line")
	index := -1
	switch value := line.(type) {
	case int:
		index = value - 2
	case float64:
		index = int(value) - 2
	}
	if index < 0 || index >= len(lines) {
		return "", false
	}
	directive := codeReviewDirective
	if isSQLFile {
		directive = sqlReviewDirective
	}
	match := directive.Exec(lines[index])
	if match != nil && match.Groups[1] == finding.RuleID() {
		return "Reviewed in source: " + match.Groups[2], true
	}
	return "", false
}

// CheckMigrations runs migration checks in order across all loaded migrations.
// It returns rule.Unsupported for SQL Server migrations so the caller can fall back to Node.
func CheckMigrations(
	migrations []LoadedMigration,
	contextualReason func(LoadedMigration) (string, bool),
) ([]*rule.Finding, []string, error) {
	for _, migration := range migrations {
		if migration.Dialect == "sqlserver" {
			return nil, nil, rule.Unsupported("checkSqlServerUnit is not ported")
		}
	}
	type extractedFile struct {
		isSQLFile      bool
		sqlExtraction  sqlExtraction
		codeExtraction *codeExtraction
		err            error
	}
	extracted := make([]extractedFile, len(migrations))
	extractOne := func(migration LoadedMigration) extractedFile {
		loaded := loadedMigration{
			migrationFile: migrationFile{
				path:                 migration.Path,
				framework:            migration.Framework,
				dialect:              migration.Dialect,
				requireContainedRead: migration.RequireContainedRead,
			},
			text:        migration.Text,
			displayPath: migration.DisplayPath,
		}
		if migration.Framework != "code" {
			ex, err := extractSQLText(loaded.text, loaded.dialect, loaded.displayPath)
			return extractedFile{isSQLFile: true, sqlExtraction: ex, err: err}
		}
		ex, err := extractCodeFile(loaded.text, loaded.displayPath, loaded.dialect)
		return extractedFile{isSQLFile: false, codeExtraction: ex, err: err}
	}
	if len(migrations) > 8 {
		for _, migration := range migrations {
			if migration.Dialect == "postgres" {
				if err := pgquery.Load(); err != nil {
					return nil, nil, rule.Unsupported("the PostgreSQL parser does not load: %v", err)
				}
				break
			}
		}
		workers := min(max(runtime.GOMAXPROCS(0), 1), 8)
		var next atomic.Int64
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					i := int(next.Add(1) - 1)
					if i >= len(migrations) {
						return
					}
					extracted[i] = extractOne(migrations[i])
				}
			}()
		}
		wg.Wait()
	} else {
		for i, migration := range migrations {
			extracted[i] = extractOne(migration)
		}
	}

	registry := newPostgresRegistry()
	findings := []*rule.Finding{}
	notes := []string{}
	for i, migration := range migrations {
		ex := extracted[i]
		if ex.err != nil {
			return nil, nil, ex.err
		}
		loaded := loadedMigration{
			migrationFile: migrationFile{
				path:                 migration.Path,
				framework:            migration.Framework,
				dialect:              migration.Dialect,
				requireContainedRead: migration.RequireContainedRead,
			},
			text:        migration.Text,
			displayPath: migration.DisplayPath,
		}
		isSQLFile := ex.isSQLFile
		var fileFindings []*rule.Finding
		var err error
		if isSQLFile {
			for position, operation := range ex.sqlExtraction.operations {
				operation.position = position
			}
			inTransaction := loaded.dialect != "sqlite" && sqlFileInTransaction(loaded.framework, ex.sqlExtraction.statementCount)
			annotateUnit(ex.sqlExtraction.operations, inTransaction, loaded.dialect)
			fileFindings, err = checkMigrationUnit(&unit{
				framework:  loaded.framework,
				dialect:    loaded.dialect,
				operations: ex.sqlExtraction.operations,
			}, registry)
		} else {
			extraction := ex.codeExtraction
			if extraction.helpersTruncated {
				notes = append(notes, fmt.Sprintf(
					"Skipped some helper calls in %s: its helpers expand to more than %d migration operations, so operations in the remaining helper calls were not checked.",
					loaded.displayPath, maxHelperWork,
				))
			}
			framework := extraction.framework
			if framework == "unknown" {
				framework = "sql"
			}
			fileFindings = []*rule.Finding{}
			for _, extractedUnit := range extraction.units {
				for position, operation := range extractedUnit.operations {
					operation.position = position
				}
				annotateUnit(extractedUnit.operations, extractedUnit.inTransaction, loaded.dialect)
				found, checkErr := checkMigrationUnit(&unit{
					framework:  framework,
					dialect:    loaded.dialect,
					operations: extractedUnit.operations,
				}, registry)
				if checkErr != nil {
					return nil, nil, checkErr
				}
				fileFindings = append(fileFindings, found...)
			}
		}
		if err != nil {
			return nil, nil, err
		}
		lines := splitLines(loaded.text)
		for _, finding := range fileFindings {
			if existing, ok := finding.Get("contextualReason"); ok && existing != nil && existing != "" {
				continue
			}
			if reason, reviewed := reviewedReason(lines, finding, isSQLFile); reviewed {
				finding.Set("contextualReason", reason)
			}
		}
		directive := codeReviewDirective
		if isSQLFile {
			directive = sqlReviewDirective
		}
		for index, line := range lines {
			match := directive.Exec(line)
			if match == nil {
				continue
			}
			ruleID := match.Groups[1]
			if strings.HasPrefix(ruleID, "migration-") && !knownRuleSet[ruleID] {
				notes = append(notes, fmt.Sprintf(
					"%s:%d: `loadwise-reviewed %s` names no migration rule, so it marks nothing as reviewed.",
					loaded.displayPath, index+1, ruleID,
				))
			}
		}
		if contextualReason != nil {
			if reason, isContextual := contextualReason(migration); isContextual && reason != "" {
				for _, finding := range fileFindings {
					if existing, ok := finding.Get("contextualReason"); !ok || existing == nil || existing == "" {
						finding.Set("contextualReason", reason)
					}
				}
			}
		}
		findings = append(findings, fileFindings...)
	}
	return findings, notes, nil
}
