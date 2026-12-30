// Package finish is the Go counterpart of the JavaScript finisher: the stages that turn a checker's raw findings into
// the report `loadwise check` prints (ids, configured selection, impact, baselines, examples). Findings travel as
// ordered jsv objects, so a stage changes exactly the fields its JavaScript counterpart changes and the printed JSON
// keeps the same key order.
//
// The scan session supplies source text and parsed trees through Sources.
package finish

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Sources is what the scan session already holds about the project's files.
type Sources interface {
	// Read is fs.readFileSync(absolute, 'utf8'); false where that throws.
	Read(absolute string) (string, bool)
	// Tree is the file's parse as ts.createSourceFile(name, text, ScriptTarget.Latest) makes it, or nil when the session
	// has none, which makes the finisher parse the text itself.
	Tree(absolute string) *ast.SourceFile
}

// Env is the process context a JavaScript stage reads from globals.
type Env struct {
	// Cwd is process.cwd().
	Cwd string
	// Path is node:path of the platform the report is for.
	Path       nodepath.Flavor
	Sources    Sources
	Dismissals *Dismissals
	// Realpath is fs.realpathSync.native; false where it throws. Nil treats every path as its own real path, which
	// only matters for config files and findings reached through symbolic links.
	Realpath func(path string) (string, bool)
	// Remembered is remembered-verdicts rememberedVerdicts: for the findings of fileBase, the reason an agent's saved
	// verdict hides one, "" for none. Nil when the project has no readable review history.
	Remembered func(fileBase string, findings ...*jsv.Object) func(finding *jsv.Object) string
	// FS answers existence probes (project root markers) and the engine's test path classification.
	FS vfs.FS
	// TempDir is os.tmpdir() as Node returns it, possibly an 8.3 short path on Windows.
	TempDir string
	// TempRoot is the real path of os.tmpdir(), where upward project walks stop; "" to never stop.
	TempRoot string
	// HomeRoot is the real path of os.homedir(), where the project root walk stops; "" to never stop.
	HomeRoot string
}

// SourceBuilderOptions are the site-fix builder options this environment supplies: the file system and the folders
// a page path is read below.
func (e *Env) SourceBuilderOptions() source.Options {
	return source.Options{FS: e.FS, Cwd: e.Cwd, TempDirs: []string{e.TempDir, e.TempRoot}, Path: e.Path}
}

// FindProjectRoot is performance/schema/context findProjectRoot: the nearest folder at or above start with a
// package.json, else the Git work-tree root, else start's folder. The walk stops at the home and temp folders.
func (e *Env) FindProjectRoot(start string) string {
	directory := e.Resolve(start)
	if e.FS != nil && e.FS.FileExists(e.Path.ToPosix(directory)) {
		directory = e.Path.Dirname(directory)
	}
	for candidate := directory; ; candidate = e.Path.Dirname(candidate) {
		real := e.realDirectory(candidate)
		if e.atRoot(real, e.HomeRoot) {
			break
		}
		if e.exists(e.Path.Join(candidate, "package.json")) || e.exists(e.Path.Join(candidate, ".git")) {
			return candidate
		}
		if e.atRoot(real, e.TempRoot) || e.Path.Dirname(candidate) == candidate {
			break
		}
	}
	return directory
}

// exists is fs.existsSync.
func (e *Env) exists(path string) bool {
	if e.FS == nil {
		return false
	}
	normalized := e.Path.ToPosix(path)
	return e.FS.FileExists(normalized) || e.FS.DirectoryExists(normalized)
}

// Compare the resolved paths using the report's platform, even for cross-platform recordings.
func (e *Env) atRoot(real, root string) bool {
	return root != "" && (real == root || e.Path.IsWindows() && strings.EqualFold(real, root))
}

// isTempRoot is project-root isTempRoot.
func (e *Env) isTempRoot(directory string) bool {
	return e.TempRoot != "" && e.atRoot(e.realDirectory(directory), e.TempRoot)
}

// Resolve is path.resolve(segments...) in the environment's working directory.
func (e *Env) Resolve(segments ...string) string { return e.Path.Resolve(e.Cwd, segments...) }

// RelativePosix is relativePosix(from, to).
func (e *Env) RelativePosix(from, to string) string { return e.Path.RelativePosix(e.Cwd, from, to) }
