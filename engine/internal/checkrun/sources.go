package checkrun

import (
	"os"
	"path/filepath"
	"runtime"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/nativepath"
)

// sessionSources hands the finisher the texts and syntax trees the scans already read.
type sessionSources struct{ session *engine.Session }

// Read is fs.readFileSync(absolute, 'utf8'): the bytes as stored, invalid UTF-8 decoded to replacement characters.
func (sources sessionSources) Read(absolute string) (string, bool) {
	if sources.session != nil {
		return sources.session.ReadRawUTF8(absolute)
	}
	raw, err := os.ReadFile(absolute)
	if err != nil {
		return "", false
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

func (sources sessionSources) Tree(absolute string) *ast.SourceFile {
	if sources.session == nil {
		return nil
	}
	return sources.session.LookupTree(absolute)
}

func sessionRealpath(session *engine.Session) func(string) (string, bool) {
	if session == nil {
		return realpath
	}
	isWindows := runtime.GOOS == "windows"
	return func(path string) (string, bool) {
		if resolved, exists, handled := session.Realpath(path); handled {
			if !exists {
				return "", false
			}
			if isWindows {
				return filepath.FromSlash(resolved), true
			}
			return resolved, true
		}
		return realpath(path)
	}
}

// nativeRealpath is fs.realpathSync.native. filepath.EvalSymlinks does not follow a Windows junction.
var nativeRealpath = nativepath.Realpath

func realpath(path string) (string, bool) {
	real, err := nativeRealpath(path)
	if err != nil {
		return "", false
	}
	return real, true
}
