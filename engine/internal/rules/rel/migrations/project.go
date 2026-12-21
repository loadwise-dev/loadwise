package migrations

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"runtime"
	"strings"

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
	baselineReason      = "Migration predates the baseline."
)

var (
	sqlReviewDirective  = jsre.MustCompile(`^[\t ]*--[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S(?:[^\r\n]*[^\r\n\t ])?)[\t ]*$`, "")
	codeReviewDirective = jsre.MustCompile(`^[\t ]*(?:\/\/|--)[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S(?:[^\r\n]*[^\r\n\t ])?)[\t ]*$`, "")
)

func isInside(root string, target string) bool {
	relative, ok := relativePath(root, target)
	return ok && relative != ".." && !strings.HasPrefix(relative, "../")
}

// relativePath is path.relative for two absolute paths; ok is false across Windows drives, where Node returns the
// target itself.
func relativePath(from string, to string) (string, bool) {
	return relativePathOn(runtime.GOOS == "windows", from, to)
}

// relativePathOn: Node ignores case on Windows only, so elsewhere /repo/App does not contain /repo/app/x.
func relativePathOn(windows bool, from string, to string) (string, bool) {
	from, to = path.Clean(from), path.Clean(to)
	if from == to {
		return "", true
	}
	fromParts, toParts := pathParts(from), pathParts(to)
	common := 0
	for common < len(fromParts) && common < len(toParts) &&
		(fromParts[common] == toParts[common] || windows && strings.EqualFold(fromParts[common], toParts[common])) {
		common++
	}
	if windows && common == 0 && len(fromParts) > 0 && len(toParts) > 0 {
		return "", false
	}
	parts := []string{}
	for range fromParts[common:] {
		parts = append(parts, "..")
	}
	return strings.Join(append(parts, toParts[common:]...), "/"), true
}

// pathParts are the names of a clean absolute path; the root has none.
func pathParts(clean string) []string {
	if clean == "/" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(clean, "/"), "/")
}

func migrationDisplayPath(file string, root string) string {
	if relative, ok := relativePath(root, file); ok && relative != "" && !strings.HasPrefix(relative, "..") {
		return relative
	}
	return system.ToPosixPath(file)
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

// checkProjectMigrations checks files in migration order so the Postgres registry knows earlier column types and
// checks. A contextual finding (by its rule, reviewed in source, or in a migration the baseline accepts) is left out.
func checkProjectMigrations(fileSystem vfs.FS, root string) ([]*rule.Finding, error) {
	files, err := discoverMigrations(fileSystem, root)
	if err != nil {
		return nil, err
	}
	migrations, _, err := LoadMigrations(fileSystem, files, root, nil)
	if err != nil {
		return nil, err
	}
	baselineFile := path.Join(root, defaultBaselineName)
	baseline, err := readBaseline(fileSystem, baselineFile)
	if err != nil {
		return nil, err
	}
	all, _, err := CheckMigrations(migrations, func(migration LoadedMigration) (string, bool) {
		return baselineReason, baseline != nil && baseline[BaselineKey(baselineFile, migration.Path)] == hashMigration(migration.Text)
	})
	if err != nil {
		return nil, err
	}
	findings := []*rule.Finding{}
	for _, finding := range all {
		if !isContextual(finding) {
			findings = append(findings, finding)
		}
	}
	return findings, nil
}

func replayCheckProjectMigrations(call *rule.DirectCall) ([]*rule.Finding, error) {
	return checkProjectMigrations(call.Scan.FS, call.Root)
}
