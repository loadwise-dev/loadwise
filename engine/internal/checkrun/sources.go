package checkrun

import (
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// sessionSources hands the finisher the texts the scans already read.
type sessionSources struct{ session *engine.Session }

// Read is fs.readFileSync(absolute, 'utf8'): the bytes as stored, invalid UTF-8 decoded to replacement characters.
func (sources sessionSources) Read(absolute string) (string, bool) {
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

func (sessionSources) Tree(string) *ast.SourceFile { return nil }

func realpath(path string) (string, bool) {
	if _, err := os.Lstat(path); err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	return real, true
}
