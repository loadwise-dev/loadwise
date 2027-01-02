package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// A source is read as far as the parser needs to refuse it: one of several gigabytes would be held in memory whole.
func TestAnOversizedSourceIsReadOnlyUntilTheParserRefusesIt(t *testing.T) {
	const size = 64 << 20
	directory := tspath.NormalizeSlashes(t.TempDir())
	for name, test := range map[string]struct {
		start string
		read  int
	}{
		"utf8.js": {"a()\n", maxParsedSourceRead}, "utf16.ts": {"\xff\xfe", maxParsedSourceRead},
		"types.d.ts": {"", size}, "data.json": {"", size},
	} {
		file := directory + "/" + name
		if err := os.WriteFile(filepath.FromSlash(file), []byte(test.start), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(file, size); err != nil {
			t.Fatal(err)
		}
		content := newDiskScanFS().content(file)
		readBytes := len(content.raw)
		if content.raw == nil {
			readBytes = len(content.text)
		}
		if !content.ok || readBytes != test.read || content.info.Size() != size {
			t.Errorf("%s: read %d bytes (%v), want %d", name, readBytes, content.ok, test.read)
		}
		if test.read == size {
			continue
		}
		options := ast.SourceFileParseOptions{FileName: file, Path: tspath.Path(file)}
		parsed := parser.ParseSourceFile(options, content.text, core.GetScriptKindFromFileName(file))
		if problems := parsed.Diagnostics(); len(problems) != 1 || parsed.Text() != "" {
			t.Errorf("%s: the parser did not refuse the file: %d problems", name, len(problems))
		}
		var buffer []byte
		if _, whole := newDiskScanFS().RawText(file, &buffer, size); whole {
			t.Errorf("%s: a part of the file was given as the whole", name)
		}
	}
}
