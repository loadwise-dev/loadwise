// Port of lib/performance/sql/sqlserver-control.ts and the batch-separated (T-SQL) split of local-statements.ts.
package sql

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

const (
	sqlServerRegularIdentifier = `[\p{L}_][\p{L}\p{Nd}_@$#]*`
	// SQLServerIdentifier is sqlServerIdentifier: a bracketed, double-quoted or regular identifier.
	SQLServerIdentifier      = `(?:\[(?:[^\]]|\]\])+\]|"(?:""|[^"])+"|` + sqlServerRegularIdentifier + `)`
	sqlServerTransactionName = `(?:` + SQLServerIdentifier + `|@` + sqlServerRegularIdentifier + `)`
)

var (
	sqlServerIdentifierTokens = jsre.MustCompile(SQLServerIdentifier, "giu")
	sqlServerBranchBegin      = jsre.MustCompile(`^BEGIN\s+(?:TRY|CATCH)$`, "i")
	sqlServerBranchEnd        = jsre.MustCompile(`^END\s+(?:TRY|CATCH)$`, "i")
	sqlServerUseDatabase      = jsre.MustCompile(`^USE\s+(`+SQLServerIdentifier+`)$`, "iu")
	sqlServerBeginTransaction = jsre.MustCompile(
		`^BEGIN\s+(?:DISTRIBUTED\s+)?TRAN(?:SACTION)?(?:\s+(`+sqlServerTransactionName+`)(?:\s+WITH\s+MARK(?:\s+'(?:[^']|'')*')?)?)?$`, "iu")
	sqlServerSaveTransaction     = jsre.MustCompile(`^SAVE\s+TRAN(?:SACTION)?\s+(`+sqlServerTransactionName+`)$`, "iu")
	sqlServerRollbackTransaction = jsre.MustCompile(`^ROLLBACK(?:\s+TRAN(?:SACTION)?(?:\s+(`+sqlServerTransactionName+`))?)?$`, "iu")
	sqlServerCommitTransaction   = jsre.MustCompile(
		`^COMMIT(?:\s+TRAN(?:SACTION)?(?:\s+`+sqlServerTransactionName+`)?)?(?:\s+WITH\s*\(\s*DELAYED_DURABILITY\s*=\s*(?:ON|OFF)\s*\))?$`, "iu")

	sqlServerHeader         = jsre.MustCompile(`^(?:BEGIN|COMMIT|END|ROLLBACK|SAVE|USE)$`, "i")
	sqlServerDDLOrSetting   = jsre.MustCompile(`^(?:CREATE|DROP|SET)$`, "i")
	sqlServerStatementStart = jsre.MustCompile(
		`^(?:ALTER|BEGIN|COMMIT|CREATE|DECLARE|DELETE|DROP|END|EXEC(?:UTE)?|INSERT|ROLLBACK|SAVE|SELECT|SET|THROW|UPDATE|USE)$`, "i")
	sqlServerBlockHeader = jsre.MustCompile(`^(?:BEGIN|END)$`, "i")
	sqlServerGo          = jsre.MustCompile(`^go$`, "i")
	sqlServerGoRest      = jsre.MustCompile(`^[\t ]*(?:[1-9]\d*[\t ]*)?(?:--[^\r\n]*)?(?:\r?\n|$)`, "")
)

// SQLServerControl is SqlServerControl: a statement that changes what later statements refer to. An empty name is
// undefined; an identifier is never empty.
type SQLServerControl struct {
	Action string `json:"action"`
	Name   string `json:"name"`
}

// SQLServerNames is sqlServerNames: the identifiers of a possibly qualified name, unquoted.
func SQLServerNames(text string) []string {
	names := []string{}
	for _, match := range sqlServerIdentifierTokens.All(text) {
		name := match.Groups[0]
		switch name[0] {
		case '[':
			name = strings.ReplaceAll(name[1:len(name)-1], "]]", "]")
		case '"':
			name = strings.ReplaceAll(name[1:len(name)-1], `""`, `"`)
		}
		names = append(names, name)
	}
	return names
}

// literalName is the name of a transaction or savepoint unless it is a variable, whose value is unknown.
func literalName(name string) string {
	if name == "" || strings.HasPrefix(name, "@") {
		return ""
	}
	return SQLServerNames(name)[0]
}

// SQLServerStatementControl is sqlServerControl; false when the statement is not a control statement.
func SQLServerStatementControl(code string) (SQLServerControl, bool) {
	if sqlServerBranchBegin.Test(code) {
		return SQLServerControl{Action: "branch-begin"}, true
	}
	if sqlServerBranchEnd.Test(code) {
		return SQLServerControl{Action: "branch-end"}, true
	}
	if match := sqlServerUseDatabase.Exec(code); match != nil {
		return SQLServerControl{Action: "use", Name: SQLServerNames(match.Groups[1])[0]}, true
	}
	if match := sqlServerBeginTransaction.Exec(code); match != nil {
		return SQLServerControl{Action: "begin", Name: literalName(match.Groups[1])}, true
	}
	if match := sqlServerSaveTransaction.Exec(code); match != nil {
		return SQLServerControl{Action: "save", Name: literalName(match.Groups[1])}, true
	}
	if match := sqlServerRollbackTransaction.Exec(code); match != nil {
		if strings.HasPrefix(match.Groups[1], "@") {
			return SQLServerControl{Action: "unknown-rollback"}, true
		}
		return SQLServerControl{Action: "rollback", Name: literalName(match.Groups[1])}, true
	}
	if sqlServerCommitTransaction.Test(code) {
		return SQLServerControl{Action: "commit"}, true
	}
	return SQLServerControl{}, false
}

// SQLServerStatement is one statement of a T-SQL script. Code is the text with its comments blanked; Offset is a
// UTF-8 byte offset.
type SQLServerStatement struct {
	Text   string
	Code   string
	Offset int
	Batch  int
}

// nestedCommentEnd is commentEnd with nesting, which T-SQL block comments have.
func nestedCommentEnd(text string, start int) int {
	depth := 1
	for index := start + 2; index < len(text); index++ {
		if strings.HasPrefix(text[index:], "/*") {
			depth++
			index++
		} else if strings.HasPrefix(text[index:], "*/") {
			depth--
			if depth == 0 {
				return index + 2
			}
			index++
		}
	}
	return len(text)
}

// quotedEnd ends a string, quoted identifier or bracketed identifier; a doubled closing character is an escape and an
// unclosed one runs to the end of the text.
func quotedEnd(text string, start int, closing byte) int {
	for index := start + 1; index < len(text); index++ {
		if text[index] != closing {
			continue
		}
		if index+1 < len(text) && text[index+1] == closing {
			index++
			continue
		}
		return index + 1
	}
	return len(text)
}

// statementTokenEnd matches the `parts` expression of local-statements.ts at `start`, which is not whitespace. It is
// scanned by hand because a regular expression run from every offset would copy the text each time.
func statementTokenEnd(text string, start int) int {
	rest := text[start:]
	switch {
	case strings.HasPrefix(rest, "--"):
		if end := strings.IndexAny(rest, "\r\n"); end != -1 {
			return start + end
		}
		return len(text)
	case strings.HasPrefix(rest, "/*"):
		return start + 2
	}
	switch rest[0] {
	case '\'', '"', '`':
		return quotedEnd(text, start, rest[0])
	case '[':
		return quotedEnd(text, start, ']')
	case ';':
		return start + 1
	}
	end := start
	for end < len(text) {
		character, width := utf8.DecodeRuneInString(text[end:])
		if jskit.IsWhitespace(character) || strings.ContainsRune("\"'[`;/-", character) {
			break
		}
		end += width
	}
	if end == start {
		// A lone `-` or `/`.
		return start + 1
	}
	return end
}

// longestControlStatement is more tokens than any pattern of SQLServerStatementControl can match, so a header that
// grew past it stays none, and building it again at every later word would be quadratic.
const longestControlStatement = 16

// indentLength counts the spaces and tabs a line starts with.
func indentLength(line string) int {
	return len(line) - len(strings.TrimLeft(line, "\t "))
}

// SQLServerStatements splits T-SQL at semicolons, GO batch separators and unambiguous boundaries in
// semicolonless blocks, transactions and index migrations.
func SQLServerStatements(text string) []SQLServerStatement {
	results := []SQLServerStatement{}
	start, codeStart, batch := -1, -1, 0
	separators := goSeparators{text: text, indentEnd: indentLength(text)}
	headerTokens := 0
	var codeParts strings.Builder
	pendingHeader := false
	pendingDDL := false
	depth := 0
	codeUpTo := func(end int) string { return jskit.TrimEnd(codeParts.String() + text[codeStart:end]) }
	finish := func(end int) {
		if start != -1 {
			results = append(results, SQLServerStatement{Text: jskit.TrimEnd(text[start:end]), Code: codeUpTo(end), Offset: start, Batch: batch})
		}
		start = -1
		codeParts.Reset()
		pendingHeader = false
		pendingDDL = false
		depth = 0
	}
	for cursor := 0; cursor < len(text); {
		character, width := utf8.DecodeRuneInString(text[cursor:])
		if jskit.IsWhitespace(character) {
			cursor += width
			continue
		}
		next := statementTokenEnd(text, cursor)
		token := text[cursor:next]
		if token == "/*" || strings.HasPrefix(token, "--") {
			end := next
			if token == "/*" {
				end = nestedCommentEnd(text, cursor)
			}
			if start != -1 {
				codeParts.WriteString(text[codeStart:cursor])
				codeParts.WriteByte(' ')
				codeStart = end
			}
			cursor = end
			continue
		}
		headerTokens++
		if pendingDDL && depth == 0 && (sqlServerDDLOrSetting.Test(token) || sqlServerHeader.Test(token)) {
			finish(cursor)
		} else if pendingHeader && headerTokens <= longestControlStatement && sqlServerStatementStart.Test(token) {
			header := codeUpTo(cursor)
			_, isControl := SQLServerStatementControl(header)
			if isControl || sqlServerBlockHeader.Test(header) {
				finish(cursor)
			}
		}
		var separator *jsre.Match
		if sqlServerGo.Test(token) {
			separator = separators.at(cursor, next)
		}
		if token == ";" || separator != nil {
			finish(cursor)
		} else if start == -1 {
			start, codeStart = cursor, cursor
			pendingHeader = sqlServerHeader.Test(token)
			pendingDDL = sqlServerDDLOrSetting.Test(token)
			headerTokens = 1
		} else if pendingDDL && !strings.ContainsRune("\"'[`", character) {
			// A computed column can contain CASE ... END. Only split at top level, ignoring quoted parentheses.
			depth += strings.Count(token, "(") - strings.Count(token, ")")
		}
		cursor = next
		if separator != nil {
			batch++
			cursor += len(separator.Groups[0])
		}
	}
	finish(len(text))
	return results
}

// goSeparators finds the `GO` batch separators of a text, asked about in the order they appear.
type goSeparators struct {
	text string
	// indentEnd is just past the indent of the cursor's line, found once per line: a line can hold many GOs.
	indentEnd, scannedLines int
	// input is text prepared for the rest of a GO line, built at the first one.
	input *jsre.Input
}

// at is the rest of the GO line when the `GO` from cursor to next starts its line, else nil.
func (separators *goSeparators) at(cursor int, next int) *jsre.Match {
	if newline := strings.LastIndexByte(separators.text[separators.scannedLines:cursor], '\n'); newline >= 0 {
		lineStart := separators.scannedLines + newline + 1
		separators.indentEnd = lineStart + indentLength(separators.text[lineStart:])
	}
	separators.scannedLines = cursor
	if cursor != separators.indentEnd {
		return nil
	}
	if separators.input == nil {
		separators.input = jsre.NewInput(separators.text)
	}
	return sqlServerGoRest.ExecTail(separators.input, next)
}
