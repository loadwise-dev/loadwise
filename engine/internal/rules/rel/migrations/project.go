package migrations

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// checkProjectMigrations of lib/performance/migrations/cli.ts with enforce.ts: the enforced findings of the SQL
// migrations under a root, judged by the baseline only.

const (
	defaultBaselineName = "loadwise.migrations-baseline.json"
	baselineVersion     = 1
)

var (
	sqlReviewDirective  = jsre.MustCompile(`^[\t ]*--[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S(?:[^\r\n]*[^\r\n\t ])?)[\t ]*$`, "")
	codeReviewDirective = jsre.MustCompile(`^[\t ]*(?:\/\/|--)[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S(?:[^\r\n]*[^\r\n\t ])?)[\t ]*$`, "")
)

type loadedMigration struct {
	migrationFile
	text        string
	displayPath string
}

func isInside(root string, target string) bool {
	relative, ok := relativePath(root, target)
	return ok && relative != ".." && !strings.HasPrefix(relative, "../")
}

// relativePath is path.relative for two absolute paths on the same root; ok is false across roots.
func relativePath(from string, to string) (string, bool) {
	from, to = path.Clean(from), path.Clean(to)
	if from == to {
		return "", true
	}
	fromParts, toParts := strings.Split(strings.TrimPrefix(from, "/"), "/"), strings.Split(strings.TrimPrefix(to, "/"), "/")
	if from == "/" {
		fromParts = nil
	}
	common := 0
	for common < len(fromParts) && common < len(toParts) && strings.EqualFold(fromParts[common], toParts[common]) {
		common++
	}
	if common == 0 && len(fromParts) > 0 && len(toParts) > 0 {
		return "", false
	}
	parts := []string{}
	for range fromParts[common:] {
		parts = append(parts, "..")
	}
	return strings.Join(append(parts, toParts[common:]...), "/"), true
}

func migrationDisplayPath(file string, root string) string {
	if relative, ok := relativePath(root, file); ok && relative != "" && !strings.HasPrefix(relative, "..") {
		return relative
	}
	return system.ToPosixPath(file)
}

func requiresContainedRead(file migrationFile) bool {
	return file.requireContainedRead || file.dialect == "sqlite" || file.dialect == "sqlserver"
}

func readMigrations(fileSystem vfs.FS, files []migrationFile, root string) ([]loadedMigration, error) {
	allowedRoot := fileSystem.Realpath(root)
	migrations := []loadedMigration{}
	for _, file := range files {
		readPath := file.path
		if requiresContainedRead(file) {
			readPath = fileSystem.Realpath(file.path)
			if !pathExists(fileSystem, readPath) || !isInside(allowedRoot, readPath) {
				continue
			}
		}
		text, ok := fileSystem.ReadFile(readPath)
		if !ok {
			return nil, rule.Unsupported("migration %s cannot be read", file.path)
		}
		if !utf8.ValidString(text) {
			return nil, rule.Unsupported("migration %s is not valid UTF-8", file.path)
		}
		if file.framework == "code" && !definesUpFunction(text, file.path) {
			continue
		}
		migrations = append(migrations, loadedMigration{migrationFile: file, text: text, displayPath: migrationDisplayPath(file.path, root)})
	}
	return migrations, nil
}

// hashMigration ignores line endings and a byte order mark, so a Windows checkout matches CI.
func hashMigration(text string) string {
	normalized := strings.ReplaceAll(strings.TrimPrefix(text, "\uFEFF"), "\r\n", "\n")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// readBaseline returns the accepted hashes by baseline key, or nil without a baseline file.
func readBaseline(fileSystem vfs.FS, baselineFile string) (map[string]string, error) {
	raw, ok := fileSystem.ReadFile(baselineFile)
	if !ok {
		if fileSystem.DirectoryExists(baselineFile) {
			return nil, rule.Unsupported("the migration baseline %s is a directory", baselineFile)
		}
		return nil, nil
	}
	parsed, err := jskit.JSONParse(strings.TrimPrefix(raw, "\uFEFF"))
	if err != nil {
		return nil, rule.Unsupported("Migration baseline file contains invalid JSON: %s", baselineFile)
	}
	invalid := rule.Unsupported(`Migration baseline must be { "version": %d, "files": { path: sha256 } }: %s`, baselineVersion, baselineFile)
	document, isObject := parsed.(*jskit.Map[string, any])
	if !isObject {
		return nil, invalid
	}
	if version, _ := document.Get("version"); version != float64(baselineVersion) {
		return nil, invalid
	}
	value, _ := document.Get("files")
	entries, isObject := value.(*jskit.Map[string, any])
	if !isObject {
		return nil, invalid
	}
	files := map[string]string{}
	for _, key := range entries.Keys() {
		hash, _ := entries.Get(key)
		text, isString := hash.(string)
		if !isString {
			return nil, invalid
		}
		files[key] = text
	}
	return files, nil
}

// splitLines is text.split(/\r?\n/).
func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	for index := range len(lines) - 1 {
		lines[index] = strings.TrimSuffix(lines[index], "\r")
	}
	return lines
}

// isReviewed is reviewedReason of enforce.ts: the comment is on its own line immediately before the finding line and
// names the exact rule.
func isReviewed(lines []string, finding *rule.Finding, isSQLFile bool) bool {
	line, _ := finding.Get("line")
	index := -1
	switch value := line.(type) {
	case int:
		index = value - 2
	case float64:
		index = int(value) - 2
	}
	if index < 0 || index >= len(lines) {
		return false
	}
	directive := codeReviewDirective
	if isSQLFile {
		directive = sqlReviewDirective
	}
	match := directive.Exec(lines[index])
	return match != nil && match.Groups[1] == finding.RuleID()
}

func checkMigrationUnit(unit *unit, registry *postgresRegistry) ([]*rule.Finding, error) {
	switch unit.dialect {
	case "sqlite":
		return checkSqliteUnit(unit), nil
	case "sqlserver":
		return nil, rule.Unsupported("checkSqlServerUnit is not ported")
	case "mysql":
		return checkMysqlUnit(unit), nil
	}
	return checkPostgresUnit(unit, registry), nil
}

func sqlFileFindings(migration loadedMigration, registry *postgresRegistry) ([]*rule.Finding, error) {
	extraction, err := extractSQLText(migration.text, migration.dialect, migration.displayPath)
	if err != nil {
		return nil, err
	}
	for position, operation := range extraction.operations {
		operation.position = position
	}
	inTransaction := migration.dialect != "sqlite" && sqlFileInTransaction(migration.framework, extraction.statementCount)
	annotateUnit(extraction.operations, inTransaction, migration.dialect)
	return checkMigrationUnit(&unit{framework: migration.framework, dialect: migration.dialect, operations: extraction.operations}, registry)
}

func codeFileFindings(migration loadedMigration, registry *postgresRegistry) ([]*rule.Finding, error) {
	extraction, err := extractCodeFile(migration.text, migration.displayPath, migration.dialect)
	if err != nil {
		return nil, err
	}
	framework := extraction.framework
	if framework == "unknown" {
		framework = "sql"
	}
	findings := []*rule.Finding{}
	for _, extracted := range extraction.units {
		for position, operation := range extracted.operations {
			operation.position = position
		}
		annotateUnit(extracted.operations, extracted.inTransaction, migration.dialect)
		found, err := checkMigrationUnit(&unit{framework: framework, dialect: migration.dialect, operations: extracted.operations}, registry)
		if err != nil {
			return nil, err
		}
		findings = append(findings, found...)
	}
	return findings, nil
}

// checkProjectMigrations checks files in migration order so the Postgres registry knows earlier column types and
// checks. A finding marked reviewed in source, or in a migration the baseline accepts, is contextual and left out.
func checkProjectMigrations(fileSystem vfs.FS, root string) ([]*rule.Finding, error) {
	files, err := discoverMigrations(fileSystem, root)
	if err != nil {
		return nil, err
	}
	migrations, err := readMigrations(fileSystem, files, root)
	if err != nil {
		return nil, err
	}
	baselineFile := path.Join(root, defaultBaselineName)
	baseline, err := readBaseline(fileSystem, baselineFile)
	if err != nil {
		return nil, err
	}
	registry := newPostgresRegistry()
	findings := []*rule.Finding{}
	for _, migration := range migrations {
		isSQLFile := migration.framework != "code"
		findingsOf := codeFileFindings
		if isSQLFile {
			findingsOf = sqlFileFindings
		}
		fileFindings, err := findingsOf(migration, registry)
		if err != nil {
			return nil, err
		}
		if baseline != nil {
			key, _ := relativePath(path.Dir(baselineFile), migration.path)
			if baseline[key] == hashMigration(migration.text) {
				continue
			}
		}
		lines := splitLines(migration.text)
		for _, finding := range fileFindings {
			if !isReviewed(lines, finding, isSQLFile) {
				findings = append(findings, finding)
			}
		}
	}
	return findings, nil
}

func replayCheckProjectMigrations(call *rule.DirectCall) ([]*rule.Finding, error) {
	return checkProjectMigrations(call.Scan.FS, call.Root)
}
