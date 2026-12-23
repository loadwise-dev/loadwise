// Port of lib/performance/sql/pg-parser.ts.
package sql

import (
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// The TypeScript parses each statement with libpg-query (WASM); package pgquery runs the same WASM, loaded on the
// first parse instead of by an awaited ensureLoaded. Offsets are UTF-8 byte offsets.

type blockTracker struct {
	word        func(word string)
	insideBlock func() bool
}

// chunkParse is `{ result?, failure? }`: result is the parse result as JSON.parse gives it, nil when it failed.
type chunkParse struct {
	result  map[string]any
	failure error
}

type statementParts struct {
	statementRange model.StatementRange
	fileIndex      *positionIndex
	chunk          string
	node           model.PgStatementNode
	failure        error
}

// cursorPositionError is the `sqlDetails.cursorPosition` of a libpg-query failure.
type cursorPositionError interface {
	error
	CursorPosition() (int, bool)
}

func ensureLoaded() error {
	return pgquery.Load()
}

// requireLoaded loads the parser on first use; a module that cannot load fails like an unloaded one in the TypeScript.
func requireLoaded() {
	if ensureLoaded() != nil {
		panicNotLoaded()
	}
}

func panicNotLoaded() {
	panic(errors.New("pg-parser is not loaded: await ensureLoaded() before calling parse functions."))
}

const dollarTagMaxLength = 80

// dollarTag is `DOLLAR_TAG.exec(text.slice(index, index + DOLLAR_TAG_MAX_LENGTH))` with
// DOLLAR_TAG = /^\$(?:[A-Za-z_\u0080-\uFFFF][A-Za-z0-9_\u0080-\uFFFF]*)?\$/: the tag text, or "" without a match.
func dollarTag(text string, index int) string {
	units := 1
	cursor := index + 1
	for cursor < len(text) {
		character, width := utf8.DecodeRuneInString(text[cursor:])
		if character == '$' {
			// The closing `$` must still lie inside the 80-unit slice.
			if units+1 > dollarTagMaxLength {
				return ""
			}
			return text[index : cursor+1]
		}
		unitCount := utf16Width(character)
		isLetterStart := (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z') || character == '_' || character >= 0x80
		isRest := isLetterStart || (character >= '0' && character <= '9')
		allowed := isRest
		if cursor == index+1 {
			allowed = isLetterStart
		}
		if !allowed || units+unitCount > dollarTagMaxLength {
			return ""
		}
		units += unitCount
		cursor += width
	}
	return ""
}

// skipBlockComment of pg-parser.ts.
func pgParserSkipBlockComment(text string, index int) int {
	// PostgreSQL block comments nest.
	depth := 0
	cursor := index
	for cursor < len(text) {
		if strings.HasPrefix(text[cursor:], "/*") {
			depth++
			cursor += 2
		} else if strings.HasPrefix(text[cursor:], "*/") {
			depth--
			cursor += 2
			if depth == 0 {
				return cursor
			}
		} else {
			cursor++
		}
	}
	return len(text)
}

// skipQuoted of pg-parser.ts.
func pgParserSkipQuoted(text string, index int, quote byte, backslashEscapes bool) int {
	cursor := index + 1
	for cursor < len(text) {
		character := text[cursor]
		if backslashEscapes && character == '\\' {
			cursor++
			if cursor < len(text) {
				_, width := utf8.DecodeRuneInString(text[cursor:])
				cursor += width
			} else {
				cursor++
			}
		} else if character == quote {
			if cursor+1 < len(text) && text[cursor+1] == quote {
				cursor += 2
			} else {
				return cursor + 1
			}
		} else {
			cursor++
		}
	}
	return len(text)
}

func skipDollarQuoted(text string, index int) int {
	tag := dollarTag(text, index)
	if tag == "" {
		return -1
	}
	close := strings.Index(text[index+len(tag):], tag)
	if close == -1 {
		return len(text)
	}
	return index + len(tag) + close + len(tag)
}

func isWordOrDollarCharCode(code byte) bool {
	return (code >= 48 && code <= 57) ||
		(code >= 65 && code <= 90) ||
		(code >= 97 && code <= 122) ||
		code == 95 ||
		code == 36
}

func isEscapeStringStart(text string, index int) bool {
	character := text[index]
	if (character != 'e' && character != 'E') || index+1 >= len(text) || text[index+1] != '\'' {
		return false
	}
	// A preceding non-ASCII character (a UTF-16 unit of 0x80 or more in the TypeScript) is not a word character.
	return index == 0 || !isWordOrDollarCharCode(text[index-1])
}

// Returns the index after the lexical unit starting at `index` when it hides semicolons, else -1.
func skipOpaqueUnit(text string, index int) int {
	character := text[index]
	next := byte(0)
	if index+1 < len(text) {
		next = text[index+1]
	}
	if character == '-' && next == '-' {
		return system.SkipLineComment(text, index)
	}
	if character == '/' && next == '*' {
		return pgParserSkipBlockComment(text, index)
	}
	if character == '\'' {
		return pgParserSkipQuoted(text, index, '\'', false)
	}
	if character == '"' {
		return pgParserSkipQuoted(text, index, '"', false)
	}
	if character == '$' {
		return skipDollarQuoted(text, index)
	}
	if isEscapeStringStart(text, index) {
		return pgParserSkipQuoted(text, index+1, '\'', true)
	}
	return -1
}

// skipTrivia of pg-parser.ts.
func pgParserSkipTrivia(text string, start int, end int) int {
	index := start
	for index < end {
		if isWhitespaceAt(text, index) {
			_, width := utf8.DecodeRuneInString(text[index:])
			index += width
		} else if strings.HasPrefix(text[index:], "--") {
			index = system.SkipLineComment(text, index)
		} else if strings.HasPrefix(text[index:], "/*") {
			index = pgParserSkipBlockComment(text, index)
		} else {
			break
		}
	}
	return min(index, end)
}

var routineHeads = []string{
	"create function",
	"create procedure",
	"create or replace function",
	"create or replace procedure",
}

const routineHeadWords = 4

// wordAt is `WORD.exec` (sticky) with WORD = /[A-Za-z_\u0080-\uFFFF][A-Za-z0-9_$\u0080-\uFFFF]*/y at `index`: the
// word and the index after it, or ok false. Every byte of a non-ASCII character counts as one of its units.
func wordAt(text string, index int) (string, int, bool) {
	first := text[index]
	if !((first >= 'A' && first <= 'Z') || (first >= 'a' && first <= 'z') || first == '_' || first >= 0x80) {
		return "", index, false
	}
	end := index + 1
	for end < len(text) {
		character := text[end]
		if (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') ||
			character == '_' || character == '$' || character >= 0x80 {
			end++
		} else {
			break
		}
	}
	return text[index:end], end, true
}

// Like psql, a CREATE FUNCTION/PROCEDURE body written as `BEGIN ATOMIC ... END` keeps its inner semicolons;
// CASE ... END inside the body is counted so its END does not close the body early.
func createBlockTracker() blockTracker {
	leadingWords := []string{}
	depth := 0
	pendingBegin := false
	isRoutine := func() bool {
		head := strings.Join(leadingWords, " ") + " "
		for _, routineHead := range routineHeads {
			if strings.HasPrefix(head, routineHead+" ") {
				return true
			}
		}
		return false
	}
	return blockTracker{
		word: func(word string) {
			lower := jskit.ToLowerCase(word)
			if len(leadingWords) < routineHeadWords {
				leadingWords = append(leadingWords, lower)
			}
			if pendingBegin && lower == "atomic" {
				depth++
			} else if lower == "case" && depth > 0 {
				depth++
			} else if lower == "end" && depth > 0 {
				depth--
			}
			pendingBegin = lower == "begin" && isRoutine()
		},
		insideBlock: func() bool { return depth > 0 },
	}
}

// Splits on top-level semicolons. Drizzle's `--> statement-breakpoint` is an ordinary comment here.
func splitStatements(text string) []model.StatementRange {
	return splitPostgresScript(text, false)
}

func splitPostgresScript(text string, migration bool) []model.StatementRange {
	ranges := []model.StatementRange{}
	chunkStart := 0
	index := 0
	blocks := createBlockTracker()
	closeChunk := func(chunkEnd int) int {
		start := pgParserSkipTrivia(text, chunkStart, chunkEnd)
		if start < chunkEnd {
			ranges = append(ranges, model.StatementRange{Start: start, End: chunkEnd})
		}
		return start
	}
	for index < len(text) {
		skipped := skipOpaqueUnit(text, index)
		word, wordEnd, isWord := "", index, false
		if skipped == -1 {
			word, wordEnd, isWord = wordAt(text, index)
		}
		if skipped != -1 {
			index = skipped
		} else if isWord {
			blocks.word(word)
			index = wordEnd
		} else if migration && text[index] == '\\' && pgParserSkipTrivia(text, chunkStart, index) == index {
			// psql commands such as \set and \connect have no SQL terminator.
			index = system.SkipLineComment(text, index)
			chunkStart = index
		} else if text[index] == ';' && !blocks.insideBlock() {
			start := closeChunk(index)
			index++
			if migration && copyFromStdin(text[start:index-1]) {
				index = skipCopyRows(text, index)
			}
			chunkStart = index
			blocks = createBlockTracker()
		} else {
			index++
		}
	}
	closeChunk(len(text))
	return ranges
}

func stripLeadingByteOrderMark(text string) string {
	return strings.TrimPrefix(text, "\uFEFF")
}

// parseChunk is the cached `parser.parseSync(chunk)` of the TypeScript. The parse cache is a per-process speed-up
// without observable effect, so it is not ported.
func parseChunk(chunk string) chunkParse {
	requireLoaded()
	result, err := pgquery.Parse(chunk)
	if err != nil {
		return chunkParse{failure: err}
	}
	return chunkParse{result: result}
}

func readCursorPosition(failure error) (int, bool) {
	var withCursor cursorPositionError
	if !errors.As(failure, &withCursor) {
		return 0, false
	}
	return withCursor.CursorPosition()
}

func errorOffsetInChunk(failure error, chunkLength int) int {
	cursor, ok := readCursorPosition(failure)
	// libpg-query reports a 0-based character offset into the parsed text.
	if ok {
		return max(0, min(cursor, chunkLength))
	}
	return 0
}

func describeFailure(failure error) string {
	return system.ErrorMessage(failure)
}

func buildStatement(parts statementParts) model.PgStatement {
	statementRange := parts.statementRange
	begin := parts.fileIndex.fromByteOffset(statementRange.Start)
	var kind *string
	if parts.node != nil {
		keys := make([]string, 0, len(parts.node))
		for key := range parts.node {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			kind = &keys[0]
		}
	}
	statement := model.PgStatement{
		Node:   parts.node,
		Kind:   kind,
		Start:  statementRange.Start,
		End:    statementRange.End,
		Line:   begin.Line,
		Column: begin.Column,
		Text:   parts.chunk,
		// Converts a node `location` (UTF-8 byte offset inside this statement) to a file position. The offset is
		// clamped to the statement like the TypeScript's byteToCharOffset.
		Locate: func(nodeLocation int) model.SourcePosition {
			return parts.fileIndex.fromByteOffset(statementRange.Start + max(0, min(nodeLocation, len(parts.chunk))))
		},
	}
	if parts.failure != nil {
		// libpg-query's cursor position is a character offset: convert from the character offset of the statement start.
		startChar := parts.fileIndex.byteToCharOffset(statementRange.Start)
		position := parts.fileIndex.fromCharOffset(startChar + errorOffsetInChunk(parts.failure, jskit.Length(parts.chunk)))
		statement.Error = &model.ParseErrorInfo{Message: describeFailure(parts.failure), Line: position.Line, Column: position.Column}
	}
	return statement
}

// ParseStatementsFor is parseStatements in a scan whose Node side did (sqlParser true) or did not load the parser:
// without it the TypeScript throws before parsing.
func ParseStatementsFor(sqlParser bool, rawText string) []model.PgStatement {
	if !sqlParser {
		panicNotLoaded()
	}
	return ParseStatements(rawText)
}

// ParseStatements is parseStatements.
func ParseStatements(rawText string) []model.PgStatement {
	requireLoaded()
	text := stripLeadingByteOrderMark(rawText)
	fileIndex := createPositionIndex(text)
	statements := []model.PgStatement{}
	for _, statementRange := range splitStatements(text) {
		chunk := text[statementRange.Start:statementRange.End]
		parsed := parseChunk(chunk)
		stmts, _ := parsed.result["stmts"].([]any)
		// A splitter disagreement must never authorize the whole chunk based on its first statement.
		if parsed.result != nil && len(stmts) != 1 {
			statements = append(statements, buildStatement(statementParts{
				statementRange: statementRange,
				fileIndex:      fileIndex,
				chunk:          chunk,
				node:           nil,
				failure:        errors.New("Expected one statement, found " + jskit.NumberToString(float64(len(stmts))) + "."),
			}))
			continue
		}
		var node model.PgStatementNode
		if len(stmts) > 0 {
			if first, ok := stmts[0].(map[string]any); ok {
				node, _ = first["stmt"].(map[string]any)
			}
		}
		statements = append(statements, buildStatement(statementParts{
			statementRange: statementRange, fileIndex: fileIndex, chunk: chunk, node: node, failure: parsed.failure,
		}))
	}
	return statements
}
