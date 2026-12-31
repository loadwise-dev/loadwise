package migrations

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The enforced findings of the SQL migrations under a root, judged by the baseline only.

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
	if relative, ok := relativePath(root, file); ok && relative != "" && !system.IsParentRelative(relative) {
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
	raw, ok := readText(fileSystem, baselineFile)
	if !ok {
		if fileSystem.DirectoryExists(baselineFile) {
			return nil, &CLIError{Message: "The migration baseline path is a folder: " + filepath.FromSlash(baselineFile) +
				". Pass --baseline with the path of a JSON file."}
		}
		failure := readFailure(fileSystem, baselineFile)
		if system.ErrorCode(failure) == "ENOENT" {
			return nil, nil
		}
		return nil, failure
	}
	parsed, err := jskit.JSONParse(strings.TrimPrefix(raw, "\uFEFF"))
	if errors.Is(err, jskit.ErrJSONTooDeep) {
		return nil, &CLIError{Message: "Migration baseline file " + err.Error() + ": " + filepath.FromSlash(baselineFile)}
	}
	if err != nil {
		return nil, &CLIError{Message: "Migration baseline file contains invalid JSON: " + filepath.FromSlash(baselineFile)}
	}
	invalid := &CLIError{Message: fmt.Sprintf(
		`Migration baseline must be { "version": %d, "files": { path: sha256 } }: %s`, baselineVersion, filepath.FromSlash(baselineFile))}
	document, isObject := parsed.(*jskit.Map[string, any])
	if !isObject {
		return nil, invalid
	}
	if version, _ := document.Get("version"); version != float64(baselineVersion) {
		return nil, invalid
	}
	value, _ := document.Get("files")
	files := map[string]string{}
	add := func(key string, hash any) bool {
		text, isString := hash.(string)
		files[key] = text
		return isString
	}
	switch entries := value.(type) {
	case *jskit.Map[string, any]:
		for _, key := range entries.Keys() {
			if hash, _ := entries.Get(key); !add(key, hash) {
				return nil, invalid
			}
		}
	case []any:
		// An array is an object to isBaselineDocument too.
		for index, hash := range entries {
			if !add(strconv.Itoa(index), hash) {
				return nil, invalid
			}
		}
	default:
		return nil, invalid
	}
	return files, nil
}

// readFailure is the error fs.readFileSync throws for a file that could not be read, which the command prints.
func readFailure(fileSystem vfs.FS, file string) error {
	if fileSystem.DirectoryExists(file) {
		return &fileError{code: "EISDIR", message: "EISDIR: illegal operation on a directory, read"}
	}
	native := filepath.FromSlash(file)
	_, err := observed.ReadFile(native)
	code := system.ErrorCode(err)
	description, known := readFailureDescriptions[code]
	if !known {
		return rule.Unsupported("%s cannot be read: %v", file, err)
	}
	return &fileError{code: code, message: code + ": " + description + ", open '" + native + "'"}
}

// readFailureDescriptions are libuv's words for the codes opening a file gives.
var readFailureDescriptions = map[string]string{
	"ENOENT": "no such file or directory", "ENOTDIR": "not a directory", "EACCES": "permission denied",
	"EPERM": "operation not permitted", "EBUSY": "resource busy or locked", "ELOOP": "too many symbolic links encountered",
}

// fileError is a Node.js system error: a CLIError that keeps its code.
type fileError struct {
	code    string
	message string
}

func (e *fileError) Error() string { return e.message }

// Code is the Node.js system error code.
func (e *fileError) Code() string { return e.code }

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
		return checkSqlServerUnit(unit), nil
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
