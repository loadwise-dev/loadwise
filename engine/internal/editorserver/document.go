package editorserver

// The text of a source file as the language server sees it: the editor's open buffer when there is one, otherwise the
// file on disk. Positions count UTF-16 code units, as the protocol does.

import (
	"io"

	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
)

const byteOrderMark = "\uFEFF"

const maxEditorDocumentBytes = 4 * 1024 * 1024

// byteAt is the byte offset of the UTF-16 offset, clamped to the text; an offset inside a surrogate pair gives the
// character's start.
func byteAt(text string, offset int) int {
	units := 0
	for index, character := range text {
		units += utf16.RuneLen(character)
		if units > offset {
			return index
		}
	}
	return len(text)
}

// sliceUnits is text.slice(start, end) with both counted in UTF-16 units and neither negative.
func sliceUnits(text string, start, end int) string {
	from, to := byteAt(text, start), byteAt(text, end)
	if to < from {
		return ""
	}
	return text[from:to]
}

// runeAt is the character starting at the UTF-16 offset.
func runeAt(text string, offset int) (rune, bool) {
	at := byteAt(text, offset)
	if offset < 0 || at >= len(text) {
		return 0, false
	}
	character, _ := utf8.DecodeRuneInString(text[at:])
	return character, true
}

// splitDocumentLines splits where the protocol and JavaScript end lines: a lone CR ends one too.
func splitDocumentLines(text string) []string {
	var lines []string
	start := 0
	for index := 0; index < len(text); index++ {
		switch text[index] {
		case '\r':
			lines = append(lines, text[start:index])
			if index+1 < len(text) && text[index+1] == '\n' {
				index++
			}
			start = index + 1
		case '\n':
			lines = append(lines, text[start:index])
			start = index + 1
		}
	}
	return append(lines, text[start:])
}

type editorDocument struct {
	filename   string
	languageID string
	// version is nil for text read from disk.
	version *int
	isDirty bool
	eol     string
	text    string
	lines   []string

	hash string
	// lineMap is how a dirty document's lines line up with the saved text it was last compared with.
	lineMap *lineAlignment
}

func (d *editorDocument) lineCount() int { return len(d.lines) }

func (d *editorDocument) line(index int) string {
	if index < 0 || index >= len(d.lines) {
		return ""
	}
	return d.lines[index]
}

var languageBySuffix = map[string]string{
	"ts": "typescript", "mts": "typescript", "cts": "typescript", "tsx": "typescriptreact", "js": "javascript",
	"mjs": "javascript", "cjs": "javascript", "jsx": "javascriptreact", "py": "python", "go": "go", "java": "java",
	"cs": "csharp", "rs": "rust", "rb": "ruby", "php": "php", "kt": "kotlin", "kts": "kotlin", "c": "c", "h": "c",
	"cc": "cpp", "cpp": "cpp", "cxx": "cpp", "hpp": "cpp", "hh": "cpp", "hxx": "cpp", "sql": "sql", "json": "json",
	"prisma": "prisma", "html": "html", "htm": "html", "astro": "astro", "yaml": "yaml", "yml": "yaml",
	"dockerfile": "dockerfile", "vue": "vue", "svelte": "svelte",
}

// extensionOf is path.extname without its dot, lower-cased.
func extensionOf(filename string) string {
	base := filepath.Base(filename)
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 {
		return ""
	}
	return jskit.ToLowerCase(base[dot+1:])
}

func languageIDOf(filename string) string {
	base := strings.ToLower(filepath.Base(filename))
	if base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") {
		return "dockerfile"
	}
	if language, known := languageBySuffix[extensionOf(filename)]; known {
		return language
	}
	return "plaintext"
}

func newDocument(filename, text, languageID string, version *int, dirty bool) *editorDocument {
	if languageID == "" {
		languageID = languageIDOf(filename)
	}
	if languageID == "cs" {
		languageID = "csharp"
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	return &editorDocument{filename: filename, languageID: languageID, version: version, isDirty: dirty, eol: eol,
		text: text, lines: splitDocumentLines(text)}
}

// documentHash is shared by every finding of one document snapshot.
func documentHash(document *editorDocument) string {
	if document.hash == "" {
		document.hash = coreresource2.SourceHash([]string{document.text})
	}
	return document.hash
}

func lineText(document *editorDocument, index int) string {
	if index == 0 {
		return strings.TrimPrefix(document.line(index), byteOrderMark)
	}
	return document.line(index)
}

// lineAlignment maps the lines of a saved text to those of the live buffer. Only unchanged lines can receive edits; a
// single replaced line can still show its diagnostic.
type lineAlignment struct {
	source, live *editorDocument
	// replacedLine is 1-based, 0 when more than one line was replaced.
	replacedLine              int
	prefix, savedEnd, liveEnd int
	changed                   map[string]bool
}

func alignEditorLines(saved, live *editorDocument) *lineAlignment {
	prefix, savedEnd, liveEnd := 0, saved.lineCount(), live.lineCount()
	for prefix < savedEnd && prefix < liveEnd && lineText(saved, prefix) == lineText(live, prefix) {
		prefix++
	}
	for savedEnd > 0 && liveEnd > 0 && lineText(saved, savedEnd-1) == lineText(live, liveEnd-1) {
		savedEnd--
		liveEnd--
	}
	// At an insertion or deletion, either alignment could own the overlapping rows.
	overlap := 0
	if saved.lineCount() != live.lineCount() {
		overlap = max(0, prefix-min(savedEnd, liveEnd))
	}
	prefix -= overlap
	savedEnd += overlap
	liveEnd += overlap
	alignment := &lineAlignment{source: saved, live: live, prefix: prefix, savedEnd: savedEnd, liveEnd: liveEnd}
	if savedEnd == prefix+1 && liveEnd == prefix+1 {
		alignment.replacedLine = savedEnd
	}
	return alignment
}

func (a *lineAlignment) unchangedLine(line int) (int, bool) {
	if line < 1 || line > a.source.lineCount() || (line > a.prefix && line <= a.savedEnd) {
		return 0, false
	}
	// A copy added or removed in the changed block can impersonate either unchanged edge.
	if a.changed == nil {
		a.changed = map[string]bool{}
		for i := a.prefix; i < a.liveEnd; i++ {
			a.changed[lineText(a.live, i)] = true
		}
		for i := a.prefix; i < a.savedEnd; i++ {
			a.changed[lineText(a.source, i)] = true
		}
	}
	if a.changed[lineText(a.source, line-1)] {
		return 0, false
	}
	if line <= a.prefix {
		return line, true
	}
	return line + a.liveEnd - a.savedEnd, true
}

// readBoundedText is a regular file's text when it is valid UTF-8 and no larger than maximumBytes. tooLarge says the
// size was the reason.
func readBoundedText(filename string, maximumBytes int) (text string, ok, tooLarge bool, err error) {
	file, err := observed.OpenNonBlocking(filename)
	if err != nil {
		return "", false, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", false, false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, false, nil
	}
	if info.Size() > int64(maximumBytes) {
		return "", false, true, nil
	}
	// Leave room to detect growth without reading beyond the observed size.
	contents, err := io.ReadAll(io.LimitReader(file, info.Size()+1))
	if err != nil {
		return "", false, false, err
	}
	if int64(len(contents)) > info.Size() || !utf8.Valid(contents) {
		return "", false, false, nil
	}
	return string(contents), true, false, nil
}

func clampPosition(document *editorDocument, at position) position {
	if at.Line < 0 {
		return position{}
	}
	if at.Line >= document.lineCount() {
		last := document.lineCount() - 1
		return position{last, jskit.Length(document.line(last))}
	}
	return position{at.Line, max(0, min(at.Character, jskit.Length(document.line(at.Line))))}
}

// VS Code's default word definition, so a diagnostic covers the same token in every editor.
const wordSeparators = "`~!@#$%^&*()-=+[{]}\\|;:'\",.<>/?"

func isWordUnit(unit uint16) bool {
	character := rune(unit)
	if character < utf8.RuneSelf && strings.ContainsRune(wordSeparators, character) {
		return false
	}
	return !(unicode.IsSpace(character) && character != 0x85 || character == 0xFEFF)
}

func isASCIIDigit(unit uint16) bool { return unit >= '0' && unit <= '9' }

func isASCIIWord(unit uint16) bool {
	return isASCIIDigit(unit) || unit >= 'A' && unit <= 'Z' || unit >= 'a' && unit <= 'z' || unit == '_'
}

func matchNumberToken(units []uint16, start int) (int, bool) {
	at := func(index int) uint16 {
		if index < len(units) {
			return units[index]
		}
		return 0
	}
	cursor := start
	if at(cursor) == '-' {
		cursor++
	}
	for isASCIIDigit(at(cursor)) {
		cursor++
	}
	if at(cursor) != '.' {
		return 0, false
	}
	cursor++
	fraction := cursor
	for isASCIIDigit(at(cursor)) {
		cursor++
	}
	if cursor == fraction {
		return 0, false
	}
	for isASCIIWord(at(cursor)) {
		cursor++
	}
	return cursor, true
}

func wordRangeAt(document *editorDocument, at position) (textRange, bool) {
	if at.Line < 0 || at.Line >= document.lineCount() {
		return textRange{}, false
	}
	units := utf16.Encode([]rune(document.line(at.Line)))
	if at.Character < 0 || at.Character > len(units) {
		return textRange{}, false
	}
	// A decimal can span a dot or start with a minus. Other separators let us skip earlier tokens.
	index := at.Character
	for index > 0 && (units[index-1] == '-' || units[index-1] == '.' || isWordUnit(units[index-1])) {
		index--
	}
	for index < len(units) && index <= at.Character {
		end, found := matchNumberToken(units, index)
		if !found && isWordUnit(units[index]) {
			end, found = index+1, true
			for end < len(units) && isWordUnit(units[end]) {
				end++
			}
		}
		if !found {
			index++
			continue
		}
		if index <= at.Character && at.Character <= end {
			return textRange{position{at.Line, index}, position{at.Line, end}}, true
		}
		index = end
	}
	return textRange{}, false
}

func comparePositions(left, right position) int {
	if left.Line != right.Line {
		return left.Line - right.Line
	}
	return left.Character - right.Character
}

func rangeContains(around textRange, at position) bool {
	return comparePositions(around.Start, at) <= 0 && comparePositions(at, around.End) <= 0
}
