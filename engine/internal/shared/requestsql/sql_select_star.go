package requestsql

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// InsertValues is the anonymous `{ columns, values }` result of topLevelInsertValues.
type InsertValues struct {
	Columns []string
	Values  []string
}

// SelectStar is the anonymous `{ isSelectStar, fromClause }` result of topLevelSelectStar.
type SelectStar struct {
	IsSelectStar bool
	FromClause   string
}

// All offsets in this file are UTF-8 byte offsets. Every character the scanner compares is ASCII, and every
// non-ASCII code unit is in the identifier class `\u0080-\uffff`, so scanning bytes selects the same text as scanning
// UTF-16 units.

var insertPrefixRe = jsre.MustCompile(`^\s*insert\s+into\s+[\w$".]+\s*\(([\w$",\s]+)\)\s+values\s*(?=\()`, "i")
var withRecursiveRe = jsre.MustCompile(`^with\s+recursive\b`, "i")
var recursiveWordRe = jsre.MustCompile(`\brecursive\b`, "i")
var withAsRe = jsre.MustCompile(`\bas(?:\s+(?:not\s+)?materialized)?\s*\(`, "i")
var withWordRe = jsre.MustCompile(`^with\b`, "i")
var selectDistinctOnRe = jsre.MustCompile(`^select\s+distinct\s+on\s*\(`, "i")
var selectHeadRe = jsre.MustCompile(`^select\s+(?:(?:distinct|all)\s+)?`, "i")
var selectTopRe = jsre.MustCompile(`^top\s*(?:\d+|\(\s*(?:\d+|@\w+)\s*\))\s+(?:percent\s+)?(?:with\s+ties\s+)?`, "i")
var fromTargetRe = jsre.MustCompile(`^(?:\(|information_schema\b|pg_)`, "i")
var starItemRe = jsre.MustCompile(`^(?:(?:[\w$]+|""|\[[^\]]+\])\s*\.\s*)?\*$`, "")

func isWordByte(character byte) bool {
	return character == '_' || (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
		(character >= '0' && character <= '9')
}

// dollarQuoteTag ports DOLLAR_QUOTE_TAG_RE = /^\$(?:[A-Za-z_]\w*)?\$/ and returns "" for no match.
func dollarQuoteTag(text string) string {
	if len(text) == 0 || text[0] != '$' {
		return ""
	}
	end := 1
	if end < len(text) && (text[end] == '_' || (text[end] >= 'a' && text[end] <= 'z') || (text[end] >= 'A' && text[end] <= 'Z')) {
		end++
		for end < len(text) && isWordByte(text[end]) {
			end++
		}
	}
	if end < len(text) && text[end] == '$' {
		return text[:end+1]
	}
	return ""
}

// identifierPrefix ports IDENTIFIER_RE = /^[A-Za-z_\u0080-\uffff][\w$\u0080-\uffff]*/ and returns "" for no match.
func identifierPrefix(text string) string {
	if len(text) == 0 {
		return ""
	}
	first := text[0]
	if !(first == '_' || (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || first >= utf8.RuneSelf) {
		return ""
	}
	end := 1
	for end < len(text) && (isWordByte(text[end]) || text[end] == '$' || text[end] >= utf8.RuneSelf) {
		end++
	}
	return text[:end]
}

// Index just past the quoted run that starts at `start` and ends at an unescaped `quote`.
func endOfQuoted(sql string, start int, quote byte, backslashEscapes bool) int {
	index := start + 1
	for index < len(sql) {
		if backslashEscapes && sql[index] == '\\' {
			index += 2
			continue
		}
		if sql[index] == quote {
			if !(index+1 < len(sql) && sql[index+1] == quote) {
				return index + 1
			}
			index++
		}
		index++
	}
	return len(sql)
}

// PostgreSQL E'...' strings (not preceded by an identifier character) honour backslash escapes.
func isEscapeStringPrefix(sql string, quoteIndex int) bool {
	if quoteIndex < 1 || (sql[quoteIndex-1] != 'e' && sql[quoteIndex-1] != 'E') {
		return false
	}
	if quoteIndex < 2 {
		return true
	}
	before := sql[quoteIndex-2]
	return !(isWordByte(before) || before == '$' || before >= utf8.RuneSelf)
}

func endOfBlockComment(sql string, start int) int {
	depth := 0
	index := start
	for index < len(sql) {
		if strings.HasPrefix(sql[index:], "/*") {
			depth++
			index += 2
		} else if strings.HasPrefix(sql[index:], "*/") {
			depth--
			index += 2
			if depth == 0 {
				return index
			}
		} else {
			index++
		}
	}
	return len(sql)
}

// MySQL treats adjacent minus operators as SQL unless the second dash precedes whitespace or a control character.
func startsLineComment(text string, mysql bool) bool {
	if mysql && strings.HasPrefix(text, "#") {
		return true
	}
	if !strings.HasPrefix(text, "--") {
		return false
	}
	if !mysql || len(text) == 2 {
		return true
	}
	next := text[2]
	return next <= 0x20 || next == 0x7f
}

// quotedInner ports `sql.slice(index + 1, end - 1)`: the quoted run without its opening quote and its last UTF-16 unit
// (the closing quote, or the last character of an unterminated run). An astral last character leaves a lone surrogate,
// which the identifier checks reject, so a marker byte stands in for it.
func quotedInner(sql string, index int, end int) string {
	if end-1 <= index+1 {
		return ""
	}
	run := sql[index+1 : end]
	last, width := utf8.DecodeLastRuneInString(run)
	if last > 0xFFFF {
		return run[:len(run)-width] + "\xff"
	}
	return run[:len(run)-width]
}

// Comments become a space; string literals, dollar-quoted bodies and quoted identifiers become empty
// quotes so their commas, stars and keywords are never read as SQL.

// isSafeSqlIdent ports SAFE_SQL_IDENT_RE = /^[\w$]+$/.
func isSafeSqlIdent(text string) bool {
	if text == "" {
		return false
	}
	for index := 0; index < len(text); index++ {
		if !isWordByte(text[index]) && text[index] != '$' {
			return false
		}
	}
	return true
}

var sqlClauseKeywords = map[string]bool{
	"select": true, "with": true, "from": true, "where": true, "limit": true, "fetch": true, "first": true,
	"next": true, "count": true, "sum": true, "avg": true, "min": true, "max": true, "group": true, "by": true,
	"having": true, "order": true, "distinct": true, "on": true, "or": true, "and": true, "in": true, "as": true,
	"not": true, "materialized": true, "recursive": true,
}

// isSqlClauseKeyword ports SQL_CLAUSE_KEYWORD_RE; callers only pass text that already passed isSafeSqlIdent (ASCII).
func isSqlClauseKeyword(text string) bool {
	return sqlClauseKeywords[strings.ToLower(text)]
}

// StripSqlCommentsAndLiterals ports stripSqlCommentsAndLiterals. The TS defaults are mysql=false,
// preserveIdentifiers=false and backtickIdentifiers=mysql; callers pass all four.
func StripSqlCommentsAndLiterals(sql string, mysql bool, preserveIdentifiers bool, backtickIdentifiers bool) string {
	var output strings.Builder
	index := 0
	for index < len(sql) {
		rest := sql[index:]
		if strings.HasPrefix(rest, "/*") {
			index = endOfBlockComment(sql, index)
			output.WriteString(" ")
		} else if startsLineComment(rest, mysql) {
			lineEnd := strings.IndexAny(rest, "\r\n")
			if lineEnd == -1 {
				index = len(sql)
			} else {
				index += lineEnd
			}
			output.WriteString(" ")
		} else if backtickIdentifiers && rest[0] == '`' {
			end := endOfQuoted(sql, index, rest[0], false)
			inner := quotedInner(sql, index, end)
			if preserveIdentifiers && isSafeSqlIdent(inner) && !isSqlClauseKeyword(inner) {
				output.WriteString(`"` + inner + `"`)
			} else {
				output.WriteString(`""`)
			}
			index = end
		} else if rest[0] == '\'' || rest[0] == '"' {
			end := endOfQuoted(sql, index, rest[0], mysql || (rest[0] == '\'' && isEscapeStringPrefix(sql, index)))
			inner := quotedInner(sql, index, end)
			keepIdent := preserveIdentifiers && !mysql && rest[0] == '"' && isSafeSqlIdent(inner) && !isSqlClauseKeyword(inner)
			if keepIdent {
				output.WriteString(`"` + inner + `"`)
			} else {
				output.WriteByte(rest[0])
				output.WriteByte(rest[0])
			}
			index = end
		} else {
			if ident := identifierPrefix(rest); ident != "" {
				output.WriteString(ident)
				index += len(ident)
				continue
			}
			if dollarTag := dollarQuoteTag(rest); dollarTag != "" {
				index = endOfDollarQuoted(sql, index, dollarTag)
				output.WriteString("''")
			} else {
				output.WriteByte(rest[0])
				index++
			}
		}
	}
	return output.String()
}

// endOfDollarQuoted is just past the closing tag of the literal at index, or the end of the text where it has none.
func endOfDollarQuoted(sql string, index int, dollarTag string) int {
	closeIndex := strings.Index(sql[index+len(dollarTag):], dollarTag)
	if closeIndex == -1 {
		return len(sql)
	}
	return index + len(dollarTag) + closeIndex + len(dollarTag)
}

func skipBalancedParens(sql string, openIndex int) int {
	depth := 0
	for index := openIndex; index < len(sql); index++ {
		if sql[index] == '(' {
			depth++
		} else if sql[index] == ')' {
			depth--
			if depth == 0 {
				return index + 1
			}
		}
	}
	return len(sql)
}

// Index just past the CTE list of a leading WITH clause, or ok=false when a CTE has no body.
func endOfWithClause(sql string) (int, bool) {
	cursor := len("with")
	if withRecursiveRe.Test(sql) {
		recursiveMatch := recursiveWordRe.Exec(sql)
		searchIndex := -1
		if recursiveMatch != nil {
			searchIndex = recursiveMatch.Index
		}
		cursor = searchIndex + len("recursive")
	}
	input := jsre.NewInput(sql)
	for {
		asMatch := withAsRe.ExecTail(input, cursor)
		if asMatch == nil {
			return 0, false
		}
		cursor = skipBalancedParens(sql, cursor+asMatch.Index+len(asMatch.Groups[0])-1)
		for cursor < len(sql) {
			character, width := utf8.DecodeRuneInString(sql[cursor:])
			if !jskit.IsWhitespace(character) {
				break
			}
			cursor += width
		}
		if cursor >= len(sql) || sql[cursor] != ',' {
			return cursor, true
		}
		cursor++
	}
}

func indexOfTopLevelFrom(sql string, start int) int {
	depth := 0
	for index := start; index < len(sql); index++ {
		character := sql[index]
		if character == '(' {
			depth++
		} else if character == ')' {
			depth = max(0, depth-1)
		} else if depth == 0 && startsWithFromWord(sql[index:]) && startsNewToken(sql, index) {
			return index
		}
	}
	return -1
}

// startsWithFromWord ports /^from\b/i.test(text).
func startsWithFromWord(text string) bool {
	if len(text) < 4 || !strings.EqualFold(text[:4], "from") {
		return false
	}
	return len(text) == 4 || !isWordByte(text[4])
}

// startsNewToken holds after whitespace and after `*` or `)`, which end a token themselves: `SELECT *FROM t`.
func startsNewToken(sql string, index int) bool {
	if index < 1 {
		return true
	}
	previous, _ := utf8.DecodeLastRuneInString(sql[:index])
	return previous == '*' || previous == ')' || jskit.IsWhitespace(previous)
}

func splitTopLevelCommas(text string) []string {
	items := []string{}
	depth := 0
	itemStart := 0
	for index := 0; index < len(text); index++ {
		character := text[index]
		if character == '(' {
			depth++
		} else if character == ')' {
			depth = max(0, depth-1)
		}
		if character == ',' && depth == 0 {
			items = append(items, text[itemStart:index])
			itemStart = index + 1
		}
	}
	return append(items, text[itemStart:])
}

// TopLevelInsertValues: a direct INSERT with a column list and one VALUES tuple. The list is intentionally literal.
// Returns nil when undefined.
func TopLevelInsertValues(rawSql string) *InsertValues {
	prefix := insertPrefixRe.Exec(rawSql)
	if prefix == nil {
		return nil
	}
	rest := StripSqlCommentsAndLiterals(rawSql[len(prefix.Groups[0]):], false, false, false)
	closeIndex := skipBalancedParens(rest, 0)
	if closeIndex < 1 || rest[closeIndex-1] != ')' || strings.HasPrefix(jskit.TrimStart(rest[closeIndex:]), ",") {
		return nil
	}
	rawColumns := strings.Split(prefix.Groups[1], ",")
	columns := make([]string, 0, len(rawColumns))
	for _, column := range rawColumns {
		trimmed := jskit.Trim(column)
		trimmed = strings.TrimPrefix(trimmed, `"`)
		trimmed = strings.TrimSuffix(trimmed, `"`)
		columns = append(columns, jskit.ToLowerCase(trimmed))
	}
	valueItems := splitTopLevelCommas(rest[1 : closeIndex-1])
	values := make([]string, 0, len(valueItems))
	for _, value := range valueItems {
		values = append(values, jskit.Trim(value))
	}
	if len(columns) == len(values) {
		return &InsertValues{Columns: columns, Values: values}
	}
	return nil
}

func selectProjectionStart(sql string) (int, bool) {
	if distinctOn := selectDistinctOnRe.Exec(sql); distinctOn != nil {
		return skipBalancedParens(sql, len(distinctOn.Groups[0])-1), true
	}
	selectMatch := selectHeadRe.Exec(sql)
	if selectMatch == nil {
		return 0, false
	}
	selectLength := len(selectMatch.Groups[0])
	topLength := 0
	if top := selectTopRe.Exec(sql[selectLength:]); top != nil {
		topLength = len(top.Groups[0])
	}
	return selectLength + topLength, true
}

// TopLevelSelectStar returns nil when undefined.
func TopLevelSelectStar(rawSql string) *SelectStar {
	sql := jskit.TrimStart(StripSqlCommentsAndLiterals(rawSql, false, false, true))
	cursor := 0
	if withWordRe.Test(sql) {
		withEnd, ok := endOfWithClause(sql)
		if !ok {
			return nil
		}
		cursor = withEnd
	}
	rest := jskit.TrimStart(sql[cursor:])
	projectionStart, ok := selectProjectionStart(rest)
	if !ok {
		return nil
	}
	fromIndex := indexOfTopLevelFrom(rest, projectionStart)
	if fromIndex == -1 {
		return nil
	}
	fromClause := jskit.TrimStart(rest[fromIndex+4:])
	if fromTargetRe.Test(fromClause) {
		return nil
	}
	hasStar := false
	for _, item := range splitTopLevelCommas(rest[projectionStart:fromIndex]) {
		if starItemRe.Test(jskit.Trim(item)) {
			hasStar = true
			break
		}
	}
	if hasStar {
		return &SelectStar{IsSelectStar: true, FromClause: fromClause}
	}
	return nil
}
