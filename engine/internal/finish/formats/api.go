// Package formats renders the --format outputs that are built from checker reports (sarif, github, gitlab, junit,
// checkstyle, markdown, html and editor), byte for byte as the JavaScript lib/shared/formats does. Text and json are
// printed by each checker and are not rendered here.
//
// The formats resolve findings to repository-relative paths, which needs a few file system answers (the repository's
// .git, real paths, fallback manifest files and, for SARIF fixes, the source bytes). They come through FileSystem;
// paths are computed as Node's `path` module does, on strings, against Host.Cwd.
package formats

import (
	"errors"
	"fmt"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

// Entry is one checker's report (the JavaScript ReportEntry).
type Entry struct {
	// Pillar is the checker's JSON key: performance, reliability, maintainability, security or accessibility.
	Pillar string
	// Root is the directory the report's finding paths are relative to.
	Root string
	// RepositoryDirectory is the scanned directory; "" when the caller gives none (Root is used).
	RepositoryDirectory string
	// Report is the report --json prints; nil for a checker that did not run.
	Report *jsv.Object
	// Coverage is the ReportCoverage object ({status, reason} or {status, exitCode}); nil when coverage is complete.
	Coverage *jsv.Object
}

// FileSystem answers the questions the formats ask of the disk. Implementations must follow symbolic links the way
// Node does on the platform.
type FileSystem interface {
	// Exists is fs.existsSync.
	Exists(path string) bool
	// IsFile is fs.statSync(path).isFile(), following links; false on any error.
	IsFile(path string) bool
	// Realpath is fs.realpathSync.native. A missing path must return an error matching fs.ErrNotExist.
	Realpath(path string) (string, error)
	// Readlink reports whether path itself is a symbolic link (lstat) and its target. A missing path is no link and
	// no error.
	Readlink(path string) (target string, isLink bool, err error)
	// ReadSource reads a file SARIF may publish a fix for: ok is false, without an error, unless path is a regular
	// file (not a link) with exactly one hard link, at most maxSize bytes, whose real path is path itself.
	ReadSource(path string, maxSize int64) (data []byte, ok bool, err error)
}

// Host is the process the formats run in.
type Host struct {
	FS FileSystem
	// Cwd is process.cwd(), which relative roots resolve against.
	Cwd string
	// Windows selects path.win32 (backslashes, drive letters, case-insensitive comparisons) over path.posix.
	Windows bool
}

// NativeHost is a Host for the running platform.
func NativeHost(fileSystem FileSystem, cwd string) Host {
	return Host{FS: fileSystem, Cwd: cwd, Windows: runtime.GOOS == "windows"}
}

var renderedFormats = []string{"sarif", "github", "gitlab", "junit", "checkstyle", "markdown", "html", "compact", "grouped", "editor"}

// RenderedFormats lists the formats Render accepts.
func RenderedFormats() []string { return append([]string(nil), renderedFormats...) }

var (
	formatNames         = []string{"text", "json", "sarif", "github"}
	combinedFormatNames = append(append([]string(nil), formatNames...), "gitlab", "junit", "checkstyle", "markdown", "html", "compact", "grouped", "editor")
)

// ResolveFormat is resolveFormat: the output format of --format and --json (format is "" when --format is absent).
// combined allows the formats only `loadwise check` offers.
func ResolveFormat(format string, json bool, combined bool) (string, error) {
	allowed := formatNames
	if combined {
		allowed = combinedFormatNames
	}
	if format != "" {
		known := false
		for _, name := range allowed {
			known = known || name == format
		}
		if !known {
			return "", errors.New("--format must be " + strings.Join(allowed, ", ") + ".")
		}
		if json && format != "json" {
			return "", errors.New("--json cannot be combined with --format " + format + ".")
		}
		return format, nil
	}
	if json {
		return "json", nil
	}
	return "text", nil
}

// Render is renderReports(format, entries). An error stands for an exception the JavaScript would throw: an unknown
// format, or a file system error while resolving the repository.
func Render(format string, entries []Entry, host Host) (output string, err error) {
	render, ok := map[string]func(*renderer, []Entry) string{
		"sarif":      (*renderer).formatSarif,
		"github":     (*renderer).formatGithub,
		"gitlab":     (*renderer).formatGitlab,
		"junit":      (*renderer).formatJunit,
		"checkstyle": (*renderer).formatCheckstyle,
		"markdown":   (*renderer).formatMarkdown,
		"html":       (*renderer).formatHTML,
		"compact":    (*renderer).formatCompact,
		"grouped":    (*renderer).formatGrouped,
		"editor":     (*renderer).formatEditor,
	}[format]
	if !ok {
		return "", fmt.Errorf("No renderer for the %s format.", format)
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			failure, isThrown := recovered.(thrown)
			if !isThrown {
				panic(recovered)
			}
			output, err = "", failure.err
		}
	}()
	return render(newRenderer(host), entries), nil
}

// thrown carries a JavaScript exception through the renderer to Render or to the try/catch that handles it.
type thrown struct{ err error }

func throw(err error) { panic(thrown{err}) }

// try runs body and reports whether it threw, as a JavaScript try/catch does.
func try(body func()) (failed bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if _, isThrown := recovered.(thrown); !isThrown {
				panic(recovered)
			}
			failed = true
		}
	}()
	body()
	return false
}

// renderer is one Render call. The JavaScript builds a repository path lookup per report row set and per format;
// answers only depend on the file system, so this one keeps each lookup for the whole call.
type renderer struct {
	host         Host
	fs           FileSystem
	path         nodepath.Flavor
	tables       *formatTables
	repositories map[[2]string]*repositoryPath
	findingFiles map[findingFileKey]*findingFileLookup
	roots        map[string]string
}

func newRenderer(host Host) *renderer {
	path := nodepath.Posix
	if host.Windows {
		path = nodepath.Win32
	}
	return &renderer{
		host:         host,
		fs:           host.FS,
		path:         path,
		tables:       loadTables(),
		repositories: map[[2]string]*repositoryPath{},
		findingFiles: map[findingFileKey]*findingFileLookup{},
		roots:        map[string]string{},
	}
}

// resolve is path.resolve(segments...) in the host's working directory.
func (r *renderer) resolve(segments ...string) string { return r.path.Resolve(r.host.Cwd, segments...) }

// relative is path.relative(from, to) in the host's working directory.
func (r *renderer) relative(from, to string) string { return r.path.Relative(r.host.Cwd, from, to) }

// repositoryDirectory is `entry.repositoryDirectory ?? entry.root`.
func (e Entry) repositoryDirectory() string {
	if e.RepositoryDirectory != "" {
		return e.RepositoryDirectory
	}
	return e.Root
}

// findings is `report?.findings ?? []`, each finding as an object.
func (e Entry) findings() []*jsv.Object {
	if e.Report == nil {
		return nil
	}
	items, _ := e.Report.Array("findings")
	findings := make([]*jsv.Object, len(items))
	for index, item := range items {
		finding, ok := item.(*jsv.Object)
		if !ok {
			finding = jsv.NewObject()
		}
		findings[index] = finding
	}
	return findings
}

// coverageStatus is `coverage?.status`.
func (e Entry) coverageStatus() string {
	if e.Coverage == nil {
		return ""
	}
	return e.Coverage.Str("status")
}
