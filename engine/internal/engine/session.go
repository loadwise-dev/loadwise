package engine

import (
	"sync"
	"unicode/utf8"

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

// LookupTree returns the shared syntax tree for fileName if a scan already parsed it, without parsing.
func (s *Session) LookupTree(fileName string) *ast.SourceFile {
	normalized := tspath.NormalizePath(fileName)
	scriptKind := core.GetScriptKindFromFileName(normalized)
	if scriptKind == core.ScriptKindUnknown {
		return nil
	}
	path := tspath.ToPath(normalized, "", s.fs.UseCaseSensitiveFileNames())
	return s.parses.lookup(ast.SourceFileParseOptions{FileName: normalized, Path: path}, scriptKind)
}

// ReadRawUTF8 returns the stored bytes decoded as UTF-8 with invalid sequences replaced by U+FFFD,
// matching fs.readFileSync(path, 'utf8') while reusing the session's cached disk read.
func (s *Session) ReadRawUTF8(path string) (string, bool) {
	content := s.fs.sibling().content(tspath.NormalizePath(path))
	if !content.ok {
		return "", false
	}
	raw := content.raw
	if raw == nil {
		return content.text, true
	}
	if utf8.Valid(raw) {
		return string(raw), true
	}
	runes := make([]rune, 0, len(raw))
	for len(raw) > 0 {
		character, size := utf8.DecodeRune(raw)
		runes = append(runes, character)
		raw = raw[size:]
	}
	return string(runes), true
}

// Realpath resolves path through the session's cached parent directory listings when path is a
// rooted non-symlink disk entry. It returns ("", false) when the parent directory does not exist,
// and ("", false) with handled=false when callers should fall back to os.Lstat + filepath.EvalSymlinks
// (for symlinks, roots, or unlisted entries).
func (s *Session) Realpath(path string) (resolved string, exists bool, handled bool) {
	fs := s.fs.sibling()
	if !fs.onDisk {
		return "", false, false
	}
	normalized := tspath.NormalizePath(path)
	if !tspath.IsRootedDiskPath(normalized) {
		return "", false, false
	}
	trimmed := tspath.RemoveTrailingDirectorySeparator(normalized)
	directory, name, ok := splitEntry(trimmed)
	if !ok {
		return "", false, false
	}
	listing := fs.listingOf(directory)
	if !listing.exists {
		return "", false, true
	}
	if _, nonLink := listing.nonSymlinkNames[fs.entryName(name)]; nonLink {
		return fs.Realpath(trimmed), true, true
	}
	return "", false, false
}
