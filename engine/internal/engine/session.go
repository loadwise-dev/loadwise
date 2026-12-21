package engine

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Session answers the requests of one `loadwise check` in this process. Its requests read through one set of file
// caches and share parsed trees, so the checkers read and parse each file once; they may run concurrently.
//
// The git permission of the maint scan kind is process-wide (scanservice.EnableGit): while a maint request runs beside
// a program request, a program rule that reaches git runs it instead of failing. No ported program rule does.
type Session struct {
	fs     *scanFS
	parses *sharedParses
}

// NewSession starts a session over the disk.
func NewSession() *Session {
	return &Session{fs: newDiskScanFS(), parses: &sharedParses{}}
}

// SetOmitInputs disables SHA-256 input digest calculation for session-level file reads
// when the caller runs a single-shot check that does not cache job outcomes.
func (s *Session) SetOmitInputs(omit bool) {
	s.fs.omitInputs = omit
}

// Run answers request as Run does and returns its replies in the order the engine produced them.
func (s *Session) Run(request *protocol.Request) ([]*protocol.Reply, error) {
	var mutex sync.Mutex
	var replies []*protocol.Reply
	err := runRequest(request, s.fs.sibling(), s.parses, func(reply *protocol.Reply) {
		mutex.Lock()
		defer mutex.Unlock()
		replies = append(replies, reply)
	})
	return replies, err
}

// ReadFile is the text of a file a request of the session read, read now when none has; false when it cannot be read.
func (s *Session) ReadFile(path string) (string, bool) {
	return s.fs.sibling().ReadFile(path)
}

// FS returns a sibling file system sharing the session's file, directory, realpath, and migration caches.
func (s *Session) FS() vfs.FS {
	return s.fs.sibling()
}

// ParseFile returns the shared syntax tree for fileName and text when fileName has a known script kind.
func (s *Session) ParseFile(fileName string, text string) *ast.SourceFile {
	normalized := tspath.NormalizePath(fileName)
	scriptKind := core.GetScriptKindFromFileName(normalized)
	if scriptKind == core.ScriptKindUnknown {
		return nil
	}
	path := tspath.ToPath(normalized, "", s.fs.UseCaseSensitiveFileNames())
	return s.parses.get(ast.SourceFileParseOptions{FileName: normalized, Path: path}, text, scriptKind)
}
