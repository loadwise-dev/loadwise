package source

import (
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	htmlFile                        = jsre.MustCompile(`\.html?$`, "i")
	angularComponentTemplatePattern = jsre.MustCompile(`\.component\.html?$`, "i")
)

// maxSiblingScriptCount is template-file.ts maxSiblingScriptCount.
const maxSiblingScriptCount = 50

// maxPreviewCharacters bounds, in UTF-16 units, the lines a markup fix may touch.
const maxPreviewCharacters = 4096

// offsetOf is source-position.ts offsetOf: lines split at \n only, the column in UTF-16 units. A column past the end of
// its line keeps counting into the following text, or past the end of the text.
func offsetOf(text string, line int, column int) (int, bool) {
	offset := 0
	for current := 1; current < line; current++ {
		newline := strings.IndexByte(text[offset:], '\n')
		if newline == -1 {
			return 0, false
		}
		offset += newline + 1
	}
	units := column - 1
	if units <= 0 {
		return offset + units, true
	}
	rest := text[offset:]
	byteOffset := tsx.ByteOffset(rest, units)
	if byteOffset == len(rest) {
		if length := tsx.UTF16Len(rest); units > length {
			return len(text) + units - length, true
		}
	}
	return offset + byteOffset, true
}

// lineOffset is `entry.lineStarts[line - 1] + column - 1`; false where the JavaScript line start is undefined.
func lineOffset(file *sitefix.File, line int, column int) (int, bool) {
	if line < 1 || line > len(file.LineStarts) {
		return 0, false
	}
	return sitefix.OffsetAt(file, line, column), true
}

// textFrom is `text.slice(offset)` for an offset that may lie outside the text; a negative offset counts from the
// end (exact for ASCII text, the only case where a column reaches below its line).
func textFrom(text string, offset int) string {
	if offset >= len(text) {
		return ""
	}
	if offset < 0 {
		offset = max(len(text)+offset, 0)
	}
	return text[offset:]
}

// absolutePath is the forward-slash absolute path that typescript-go path helpers expect.
func absolutePath(fileSystem vfs.FS, file string) string {
	if !tspath.IsRootedDiskPath(file) {
		file = tspath.CombinePaths(system.CurrentDirectory(fileSystem), file)
	}
	return tspath.NormalizePath(file)
}

// isAngularTemplate is template-file.ts isAngularTemplate: a `*.component.html` file or a template a sibling script's
// templateUrl names.
func isAngularTemplate(fileSystem vfs.FS, file string) bool {
	if angularComponentTemplatePattern.Test(file) {
		return true
	}
	resolved := absolutePath(fileSystem, file)
	directory := tspath.GetDirectoryPath(resolved)
	if !fileSystem.DirectoryExists(directory) {
		return false
	}
	entries := fileSystem.GetAccessibleEntries(directory)
	names := append(append([]string{}, entries.Files...), entries.Directories...)
	jskit.SortStrings(names)
	templates := jskit.NewMap[string, bool]()
	count := 0
	for _, name := range names {
		if !strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".d.ts") {
			continue
		}
		if count++; count > maxSiblingScriptCount {
			break
		}
		script := tspath.CombinePaths(directory, name)
		source, err := system.ReadBoundedSource(fileSystem, script, "Angular component")
		if err != nil {
			continue
		}
		template.CollectTemplateUrls(script, source, templates)
	}
	return templates.Has(tspath.GetBaseFileName(resolved))
}

// asciiFold spells a word as a case-insensitive pattern that, like a JavaScript /i pattern without the u flag, matches
// only ASCII letters (Go's (?i) would also match the Kelvin sign and the long s).
func asciiFold(word string) string {
	var pattern strings.Builder
	for index := 0; index < len(word); index++ {
		character := word[index]
		if character >= 'a' && character <= 'z' {
			pattern.WriteString("[" + string(character) + string(character-'a'+'A') + "]")
		} else {
			pattern.WriteByte(character)
		}
	}
	return pattern.String()
}

// fileIndex caches one index per loaded file, the JavaScript WeakMap keyed by LoadedFile.
type fileIndex[T any] struct {
	entries sync.Map
	build   func(*sitefix.File) T
}

func (index *fileIndex[T]) of(file *sitefix.File) T {
	if value, ok := index.entries.Load(file); ok {
		return value.(T)
	}
	value, _ := index.entries.LoadOrStore(file, index.build(file))
	return value.(T)
}
