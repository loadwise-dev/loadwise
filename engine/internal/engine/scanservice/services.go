// Package scanservice is what the engine gives a scan beyond its file system: the package root Node passes, the
// documents Node parsed with parsers the engine does not have, the git service of the scan kinds that may run git, and
// an isolated checker for one file (isolated-program.ts). Rule packages read it from the scan they run in; the engine
// installs it when a request starts.
package scanservice

import (
	"encoding/json"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// Services is the per-scan state; build it with New and give it to Install before the first job starts.
type Services struct {
	packageRoot string
	documents   map[string]json.RawMessage
	isolated    sync.Map // *ast.SourceFile -> *isolatedEntry
	libraries   sync.Map // lib path -> *libraryEntry
}

var key = rule.NewKey[*Services]("scanservice.services")

// New returns the services of a request: the package root Node sent and its parsed documents by kind and file.
func New(packageRoot string) *Services {
	return &Services{packageRoot: packageRoot, documents: map[string]json.RawMessage{}}
}

// Install makes the services the scan's. It must run before any rule reads them.
func Install(scan *rule.Scan, services *Services) {
	key.InScan(scan, func() *Services { return services })
}

// Of returns the scan's services, empty when none were installed (fixture replay).
func Of(scan *rule.Scan) *Services {
	return key.InScan(scan, func() *Services { return New("") })
}

// PackageRoot is the folder of the loadwise package that runs the CLI, as Node sent it; empty when it sent none.
func PackageRoot(scan *rule.Scan) string {
	return Of(scan).packageRoot
}

func documentKey(kind string, file string) string {
	return kind + "\x00" + file
}

// AddDocument records a document Node handed over. A null document says the parser threw on the file.
func (s *Services) AddDocument(kind string, file string, document json.RawMessage) {
	s.documents[documentKey(kind, file)] = document
}

// ParsedDocument is the document Node parsed for the file. sent is false for a file Node did not send, which is an
// engine error for a kind that needs it, never a silent skip; a document that is JSON null means the parser threw.
func ParsedDocument(scan *rule.Scan, kind string, file string) (document json.RawMessage, sent bool) {
	document, sent = Of(scan).documents[documentKey(kind, file)]
	return document, sent
}

// gitEnabled is held while a scan kind that runs git is answering. A program job has no git service, and the
// functions the engine shares with it cannot tell which scan they run for, so the switch is process-wide: the engine
// answers the scans of a request after its jobs, never beside them.
// It counts the scans that hold it, so scans that overlap in one process each keep it on until they end.
var gitEnabled atomic.Int64

// EnableGit switches the git service on for the scan kind that runs now and returns the call that restores it.
func EnableGit() (restore func()) {
	gitEnabled.Add(1)
	return sync.OnceFunc(func() { gitEnabled.Add(-1) })
}

// RequireGit is called by the code that runs git. In a program job it fails with a plain error, as the TypeScript
// engine's git service never runs there either.
func RequireGit() {
	if gitEnabled.Load() <= 0 {
		panic("git is not available in a program job; only the maint and files scans run git")
	}
}
