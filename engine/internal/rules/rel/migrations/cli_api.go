package migrations

import (
	"fmt"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const DefaultBaselineName = defaultBaselineName

const MaxHelperWork = maxHelperWork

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

// IsKnownRule reports whether id is a known migration rule id.
func IsKnownRule(id string) bool {
	return knownRuleSet[id]
}

// MigrationFile is one migration to check, with its framework and dialect.
type MigrationFile struct {
	Path                 string
	Framework            string
	Dialect              string
	RequireContainedRead bool
}

type Discovery struct {
	RecognizedDirectory string
	Files               []MigrationFile
	Skipped             []string
	Notes               []string
}

// LoadedMigration is a migration file with its text.
type LoadedMigration struct {
	MigrationFile
	Text        string
	DisplayPath string
	SourcePath  string // optional Prisma 8 migration.ts accompanying the executable plan
	plan        *prismaPlan
	// utf16Text is the decoded text of a UTF-16 file. Text keeps what a UTF-8 read gives, which baselines hash.
	utf16Text string
}

// checkedText is the text the rules read.
func (migration *LoadedMigration) checkedText() string {
	if migration.utf16Text != "" {
		return migration.utf16Text
	}
	return migration.Text
}

// readUTF16 decodes a script that SQL Server Management Studio or PowerShell saved as UTF-16. Read as UTF-8 it holds
// no statement the MySQL and SQL Server extractors recognize, so it would pass unchecked. The other extractors report
// such a file as unparsed.
func (migration *LoadedMigration) readUTF16(fileSystem vfs.FS, file string) {
	if migration.Framework == "code" || migration.Dialect != "mysql" && migration.Dialect != "sqlserver" ||
		!strings.HasPrefix(migration.Text, "\uFFFD\uFFFD") {
		return
	}
	// Unlike readText, ReadFile follows a UTF-16 byte order mark.
	if decoded, ok := fileSystem.ReadFile(file); ok {
		migration.utf16Text = decoded
	}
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

// projectDialectSource resolves the project's dialect the first time a file needs it.
type projectDialectSource struct {
	fileSystem vfs.FS
	root       string
	hintGroups []migrationGroup
	notes      *[]string
	skipped    *[]string
	resolved   *dialectSelection
}

func (source *projectDialectSource) recordSkippedProvider(owner, provider string) {
	reason := owner + " " + provider
	if !slices.Contains(*source.skipped, reason) {
		*source.skipped = append(*source.skipped, reason)
	}
}

// selection is the known dialect, or the project's when the file has none of its own.
func (source *projectDialectSource) selection(knownDialect string) (dialectSelection, error) {
	if knownDialect != "" {
		return dialectSelection{dialect: knownDialect}, nil
	}
	if source.resolved == nil {
		resolved, err := resolveProjectDialectCLI(source.fileSystem, source.root, source.hintGroups, source.notes)
		if err != nil {
			return dialectSelection{}, err
		}
		source.resolved = &resolved
	}
	return *source.resolved, nil
}

func groupFilesCLI(project projectDialectSource, groups []migrationGroup, explicitDialect string) ([]MigrationFile, error) {
	fileSystem := project.fileSystem
	drizzleDirectories := map[string]bool{}
	for _, group := range groups {
		if group.framework == "drizzle" {
			drizzleDirectories[group.directory] = true
		}
	}
	// The files of one folder share the answers; a Prisma history asks about the same lock file once per migration.
	existing, providers := map[string]bool{}, map[string]string{}
	exists := func(target string) bool {
		found, known := existing[target]
		if !known {
			found = pathExists(fileSystem, target)
			existing[target] = found
		}
		return found
	}
	providerOf := func(directory string) string {
		provider, known := providers[directory]
		if !known {
			provider = prismaProvider(fileSystem, directory)
			providers[directory] = provider
		}
		return provider
	}
	files := []MigrationFile{}
	seen := map[string]bool{}
	for _, group := range groups {
		for _, file := range sortedUniquePaths(group.files) {
			if seen[file] {
				continue
			}
			seen[file] = true
			if isPrismaPlan(file) {
				// The plan itself identifies the database, even without a driver package.
				files = append(files, MigrationFile{Path: file, Framework: "prisma8", Dialect: explicitDialect, RequireContainedRead: true})
				continue
			}
			framework := "code"
			if strings.HasSuffix(strings.ToLower(file), ".sql") {
				framework = frameworkForSQLFile(exists, file, drizzleDirectories)
			}
			knownDialect := explicitDialect
			provider, owner := group.provider, group.framework
			if knownDialect == "" && framework == "prisma" {
				provider, owner = providerOf(path.Dir(path.Dir(file))), framework
				knownDialect = normalizeDialect(provider)
			}
			if knownDialect == "" {
				knownDialect = group.dialect
			}
			// An explicit file or subdirectory can bypass group discovery. A named, unsupported
			// provider must still take precedence over unrelated package.json drivers.
			if knownDialect == "" && provider != "" {
				project.recordSkippedProvider(owner, provider)
				continue
			}
			selection, err := project.selection(knownDialect)
			if err != nil {
				return nil, err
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

func Discover(fileSystem vfs.FS, root string, explicitDialect string) (Discovery, error) {
	allGroups := discoverGroups(fileSystem, root)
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
	project := projectDialectSource{fileSystem: fileSystem, root: root, hintGroups: allGroups, notes: &notes, skipped: &skipped}
	files, err := groupFilesCLI(project, supported, explicitDialect)
	if err != nil {
		return Discovery{}, err
	}
	result := Discovery{Files: files, Skipped: skipped, Notes: notes}
	if len(allGroups) > 0 {
		result.RecognizedDirectory = allGroups[0].directory
	}
	return result, nil
}

// groupLooseFiles treats files that belong to no framework layout as one group.
func groupLooseFiles(project projectDialectSource, files []string, explicitDialect string, drizzle *migrationGroup) ([]MigrationFile, error) {
	groups := []migrationGroup{{framework: "directory", directory: project.root, files: files}}
	project.hintGroups = groups
	// Reuse the project's Drizzle config only for selected files in its output
	// layout. Other files keep their own dialect and transaction semantics.
	if drizzle != nil {
		selected := *drizzle
		for _, file := range files {
			parent := path.Dir(file)
			flat := parent == drizzle.directory && strings.HasSuffix(strings.ToLower(file), ".sql")
			nested := path.Dir(parent) == drizzle.directory && path.Base(file) == "migration.sql"
			if flat || nested {
				selected.files = append(selected.files, file)
			}
		}
		if len(selected.files) > 0 {
			groups = append([]migrationGroup{selected}, groups...)
		}
	}
	return groupFilesCLI(project, groups, explicitDialect)
}

// discoverDirectory discovers the migrations under a named directory, falling back to the files in it.
func discoverDirectory(fileSystem vfs.FS, directory string, explicitDialect string, drizzle *migrationGroup) (Discovery, error) {
	discovered, err := Discover(fileSystem, directory, explicitDialect)
	if err != nil || len(discovered.Files) > 0 || len(discovered.Skipped) > 0 {
		return discovered, err
	}
	files := listMigrationFiles(fileSystem, directory)
	if discovered.RecognizedDirectory == "" && path.Base(directory) == "migrations" {
		discovered.RecognizedDirectory = directory
	}
	project := projectDialectSource{fileSystem: fileSystem, root: directory, notes: &discovered.Notes, skipped: &discovered.Skipped}
	discovered.Files, err = groupLooseFiles(project, files, explicitDialect, drizzle)
	return discovered, err
}

// inputs must be the raw CLI positional arguments (for error messages); resolved maps each input to its normalized absolute path.
func CollectPaths(fileSystem vfs.FS, root string, inputs []string, resolved []string, explicitDialect string) (Discovery, error) {
	drizzle := drizzleConfig(fileSystem, root)
	files := []MigrationFile{}
	skipped := []string{}
	notes := []string{}
	recognizedDirectory := ""
	for index, input := range inputs {
		target := resolved[index]
		if !pathExists(fileSystem, target) {
			return Discovery{}, &CLIError{Message: "Migration path does not exist: " + input}
		}
		if !fileSystem.DirectoryExists(target) {
			target = selectedMigrationPath(fileSystem, target)
			project := projectDialectSource{fileSystem: fileSystem, root: path.Dir(target), notes: &notes, skipped: &skipped}
			grouped, err := groupLooseFiles(project, []string{target}, explicitDialect, drizzle)
			if err != nil {
				return Discovery{}, err
			}
			files = append(files, grouped...)
			continue
		}
		discovered, err := discoverDirectory(fileSystem, target, explicitDialect, drizzle)
		if err != nil {
			return Discovery{}, err
		}
		skipped = append(skipped, discovered.Skipped...)
		if recognizedDirectory == "" {
			recognizedDirectory = discovered.RecognizedDirectory
		}
		notes = append(notes, discovered.Notes...)
		files = append(files, discovered.Files...)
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
	return Discovery{Files: unique, Skipped: skipped, Notes: uniqueNotes, RecognizedDirectory: recognizedDirectory}, nil
}

func requiresContainedRead(file MigrationFile) bool {
	return file.RequireContainedRead || file.Dialect == "sqlite" || file.Dialect == "sqlserver"
}

// loadMigration reads one file. It returns nil without an error for a module that defines no `up`; external says the
// file resolves outside every allowed root and was not read.
func loadMigration(fileSystem vfs.FS, file MigrationFile, root string, allowedRoots []string) (migration *LoadedMigration, external bool, err error) {
	readPath := file.Path
	if requiresContainedRead(file) {
		readPath = fileSystem.Realpath(file.Path)
		if !pathExists(fileSystem, readPath) ||
			!slices.ContainsFunc(allowedRoots, func(allowedRoot string) bool { return isInside(allowedRoot, readPath) }) {
			return nil, true, nil
		}
	}
	text, ok := readText(fileSystem, readPath)
	if !ok {
		return nil, false, readFailure(fileSystem, readPath)
	}
	if file.Framework == "code" && !definesUpFunction(text, file.Path) {
		return nil, false, nil
	}
	migration = &LoadedMigration{MigrationFile: file, Text: text, DisplayPath: migrationDisplayPath(file.Path, root)}
	migration.readUTF16(fileSystem, readPath)
	if file.Framework == "prisma8" {
		err = migration.loadPrismaPlan(fileSystem, readPath, root)
	}
	return migration, false, err
}

func LoadMigrations(fileSystem vfs.FS, files []MigrationFile, root string, selectedPaths []string) ([]LoadedMigration, []SkippedExternal, error) {
	allowedRoots := []string{}
	if slices.ContainsFunc(files, requiresContainedRead) {
		if len(selectedPaths) == 0 {
			selectedPaths = []string{root}
		}
		for _, selected := range selectedPaths {
			allowedRoots = append(allowedRoots, fileSystem.Realpath(selectedMigrationPath(fileSystem, selected)))
		}
	}
	type loadResult struct {
		migration *LoadedMigration
		external  bool
		err       error
	}
	results := make([]loadResult, len(files))
	load := func(index int) {
		result := &results[index]
		result.migration, result.external, result.err = loadMigration(fileSystem, files[index], root, allowedRoots)
	}
	if isOSFS(fileSystem) && len(files) > 16 {
		inParallel(len(files), load)
	} else {
		for index := range files {
			load(index)
		}
	}
	migrations := []LoadedMigration{}
	skipped := []SkippedExternal{}
	for index, result := range results {
		switch {
		case result.err != nil:
			return nil, nil, result.err
		case result.external:
			dialect := files[index].Dialect
			position := slices.IndexFunc(skipped, func(entry SkippedExternal) bool { return entry.Dialect == dialect })
			if position < 0 {
				position = len(skipped)
				skipped = append(skipped, SkippedExternal{Dialect: dialect})
			}
			skipped[position].Count++
		case result.migration != nil:
			migrations = append(migrations, *result.migration)
		}
	}
	orderPrismaPlans(fileSystem, migrations)
	return migrations, skipped, nil
}

// inParallel calls work for every index below count on at most eight goroutines.
func inParallel(count int, work func(index int)) {
	var next atomic.Int64
	var group parallel.Group
	for range min(max(runtime.GOMAXPROCS(0), 1), 8, count) {
		group.Go(func() {
			for index := int(next.Add(1) - 1); index < count; index = int(next.Add(1) - 1) {
				work(index)
			}
		})
	}
	group.Wait()
}

func HashMigration(text string) string {
	return hashMigration(text)
}

// ReadBaseline returns nil when the file does not exist.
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

// isContextual says whether a finding already carries a contextualReason.
func isContextual(finding *rule.Finding) bool {
	reason, _ := finding.Get("contextualReason")
	return reason != nil && reason != ""
}

// reviewedReason returns the contextual reason when a valid loadwise-reviewed directive sits immediately above the finding.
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
func CheckMigrations(
	migrations []LoadedMigration,
	contextualReason func(LoadedMigration) (string, bool),
) ([]*rule.Finding, []string, error) {
	type extractedFile struct {
		isSQLFile      bool
		sqlExtraction  sqlExtraction
		codeExtraction *codeExtraction
		err            error
	}
	extracted := make([]extractedFile, len(migrations))
	extract := func(index int) {
		migration, result := migrations[index], &extracted[index]
		result.isSQLFile = migration.Framework != "code"
		if migration.plan != nil {
			result.sqlExtraction, result.err = migration.plan.extract(migration.Dialect)
		} else if result.isSQLFile {
			result.sqlExtraction, result.err = extractSQLText(appliedSQL(migration), migration.Dialect, migration.DisplayPath)
		} else {
			result.codeExtraction, result.err = extractCodeFile(migration.Text, migration.DisplayPath, migration.Dialect)
		}
	}
	if len(migrations) > 8 {
		inParallel(len(migrations), extract)
	} else {
		for index := range migrations {
			extract(index)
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
		isSQLFile := ex.isSQLFile
		var fileFindings []*rule.Finding
		var err error
		if isSQLFile {
			for position, operation := range ex.sqlExtraction.operations {
				operation.position = position
			}
			inTransaction := migration.Dialect != "sqlite" && (migration.Framework == "prisma8" || sqlFileInTransaction(migration.Framework, ex.sqlExtraction.statementCount))
			annotateUnit(ex.sqlExtraction.operations, inTransaction, migration.Dialect)
			fileFindings, err = checkMigrationUnit(&unit{
				framework:  migration.Framework,
				dialect:    migration.Dialect,
				operations: ex.sqlExtraction.operations,
			}, registry)
		} else {
			fileFindings, err = checkExtractedCode(migration, ex.codeExtraction, registry, &notes)
		}
		if err != nil {
			return nil, nil, err
		}
		lines := splitLines(migration.checkedText())
		reviewPath := migration.DisplayPath
		if migration.plan != nil {
			isSQLFile = false
			reviewPath = migration.plan.sourceDisplayPath
			lines = splitLines(migration.plan.sourceText)
		}
		for _, finding := range fileFindings {
			if isContextual(finding) || migration.plan != nil && finding.File() != reviewPath {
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
					reviewPath, index+1, ruleID,
				))
			}
		}
		if contextualReason != nil {
			if reason, applies := contextualReason(migration); applies && reason != "" {
				addContextualReason(fileFindings, reason)
			}
		}
		findings = append(findings, fileFindings...)
	}
	return findings, notes, nil
}

// checkExtractedCode checks every unit of a code migration, noting helper calls that were left out.
func checkExtractedCode(migration LoadedMigration, extraction *codeExtraction, registry *postgresRegistry, notes *[]string) ([]*rule.Finding, error) {
	if extraction.helpersTruncated {
		*notes = append(*notes, fmt.Sprintf(
			"Skipped some helper calls in %s: its helpers expand to more than %d migration operations, so operations in the remaining helper calls were not checked.",
			migration.DisplayPath, maxHelperWork,
		))
	}
	framework := extraction.framework
	if framework == "unknown" {
		framework = "sql"
	}
	fileFindings := []*rule.Finding{}
	for _, extractedUnit := range extraction.units {
		for position, operation := range extractedUnit.operations {
			operation.position = position
		}
		annotateUnit(extractedUnit.operations, extractedUnit.inTransaction, migration.Dialect)
		found, err := checkMigrationUnit(&unit{
			framework:  framework,
			dialect:    migration.Dialect,
			operations: extractedUnit.operations,
		}, registry)
		if err != nil {
			return nil, err
		}
		fileFindings = append(fileFindings, found...)
	}
	return fileFindings, nil
}

// addContextualReason gives the migration's reason to the findings that have none of their own.
func addContextualReason(findings []*rule.Finding, reason string) {
	for _, finding := range findings {
		if !isContextual(finding) {
			finding.Set("contextualReason", reason)
		}
	}
}
