// Port of lib/performance/sql/sqlite-tokens.ts.
package sql

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
)

// sqliteToken: the TypeScript leaves a group undefined when it did not take part in the match; matched groups are
// never empty, so "" stands for undefined. Offsets are UTF-8 byte offsets.
type sqliteToken struct {
	text        string
	offset      int
	trivia      string
	identifier  string
	literal     string
	word        string
	punctuation string
}

// sqliteTokens is the generator of the TypeScript, collected into a slice. It scans with the alternatives of
//
//	(--[^\r\n]*|\/\*[\s\S]*?(?:\*\/|$)|\s+)|("(?:[^"]|"")*"|`(?:[^`]|``)*`)|('(?:[^']|'')*')|([\p{L}\p{N}_$]+)|([\s\S])
//
// (flags g, u) by hand, because a regular expression run from every offset would copy the text each time.
func sqliteTokens(sql string) []sqliteToken {
	result := []sqliteToken{}
	// An unmatched '[' is punctuation. Do not search the remaining SQL again at each unmatched opener.
	lastBracket := strings.LastIndex(sql, "]")
	lastIndex := 0
	for lastIndex < len(sql) {
		token := scanSqliteToken(sql, lastIndex)
		lastIndex = token.offset + len(token.text)
		if token.punctuation == "[" && token.offset < lastBracket {
			lastIndex = token.offset + 1 + strings.Index(sql[token.offset+1:], "]") + 1
			quoted := sql[token.offset:lastIndex]
			result = append(result, sqliteToken{text: quoted, offset: token.offset, identifier: quoted})
		} else {
			result = append(result, token)
		}
	}
	return result
}

// scanSqliteToken matches the regular expression of sqliteTokens at `offset`.
func scanSqliteToken(sql string, offset int) sqliteToken {
	character, width := utf8.DecodeRuneInString(sql[offset:])
	switch {
	case character == '-' && strings.HasPrefix(sql[offset:], "--"):
		end := offset + 2
		for end < len(sql) && sql[end] != '\r' && sql[end] != '\n' {
			end++
		}
		return sqliteToken{text: sql[offset:end], offset: offset, trivia: sql[offset:end]}
	case character == '/' && strings.HasPrefix(sql[offset:], "/*"):
		end := len(sql)
		if close := strings.Index(sql[offset+2:], "*/"); close != -1 {
			end = offset + 2 + close + 2
		}
		return sqliteToken{text: sql[offset:end], offset: offset, trivia: sql[offset:end]}
	case jskit.IsWhitespace(character):
		end := offset + width
		for end < len(sql) {
			next, nextWidth := utf8.DecodeRuneInString(sql[end:])
			if !jskit.IsWhitespace(next) {
				break
			}
			end += nextWidth
		}
		return sqliteToken{text: sql[offset:end], offset: offset, trivia: sql[offset:end]}
	case character == '"' || character == '`':
		if end, ok := scanDoubledQuote(sql, offset, byte(character)); ok {
			return sqliteToken{text: sql[offset:end], offset: offset, identifier: sql[offset:end]}
		}
	case character == '\'':
		if end, ok := scanDoubledQuote(sql, offset, '\''); ok {
			return sqliteToken{text: sql[offset:end], offset: offset, literal: sql[offset:end]}
		}
	}
	if isSqliteWordCharacter(character) {
		end := offset + width
		for end < len(sql) {
			next, nextWidth := utf8.DecodeRuneInString(sql[end:])
			if !isSqliteWordCharacter(next) {
				break
			}
			end += nextWidth
		}
		return sqliteToken{text: sql[offset:end], offset: offset, word: sql[offset:end]}
	}
	return sqliteToken{text: sql[offset : offset+width], offset: offset, punctuation: sql[offset : offset+width]}
}

// scanDoubledQuote is `"(?:[^"]|"")*"` for the given quote at `offset`: a doubled quote is an escape unless the text
// ends before a closing quote, in which case the regular expression backtracks to close at the last doubled pair's
// first quote.
func scanDoubledQuote(sql string, offset int, quote byte) (int, bool) {
	cursor := offset + 1
	lastDoubled := -1
	for cursor < len(sql) {
		if sql[cursor] != quote {
			cursor++
			continue
		}
		if cursor+1 < len(sql) && sql[cursor+1] == quote {
			lastDoubled = cursor
			cursor += 2
			continue
		}
		return cursor + 1, true
	}
	if lastDoubled != -1 {
		return lastDoubled + 1, true
	}
	return 0, false
}

// isSqliteWordCharacter is `[\p{L}\p{N}_$]`.
func isSqliteWordCharacter(character rune) bool {
	return unicode.IsLetter(character) || unicode.IsNumber(character) || character == '_' || character == '$'
}

var sqliteResultCommand = map[string]bool{
	"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true, "REPLACE": true, "VALUES": true, "PRAGMA": true, "EXPLAIN": true,
}
var compoundSelect = map[string]bool{"UNION": true, "INTERSECT": true, "EXCEPT": true}
var scalarAggregates = map[string]bool{
	"COUNT": true, "SUM": true, "AVG": true, "MIN": true, "MAX": true, "TOTAL": true, "GROUP_CONCAT": true,
	"JSON_GROUP_ARRAY": true, "JSON_GROUP_OBJECT": true,
}

var decimalLiteral = jsre.MustCompile(`^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:E[+-]?\d+)?$`, "u")
var nonnegativeHex = jsre.MustCompile(`^\+?0X(?:[0-9A-F]{1,15}|[0-7][0-9A-F]{15})$`, "u")

// sqliteItem is one element of a SqliteGroup: a token string or a nested group (Array.isArray).
type sqliteItem struct {
	text    string
	group   sqliteGroup
	isGroup bool
}

type sqliteGroup []sqliteItem

func stringItem(text string) sqliteItem {
	return sqliteItem{text: text}
}

// is is `item === value` for a string value.
func (item sqliteItem) is(value string) bool {
	return !item.isGroup && item.text == value
}

func sqliteExpressionTokens(sql string) []string {
	result := []string{}
	caseDepth := 0
	for _, token := range sqliteTokens(sql) {
		if token.trivia != "" {
			continue
		}
		var expression string
		switch {
		case token.identifier != "":
			expression = "quoted-identifier"
		case token.literal != "":
			expression = token.literal
		case token.word != "":
			expression = jskit.ToUpperCase(token.word)
		default:
			expression = token.text
		}
		if expression == "CASE" {
			if caseDepth == 0 {
				result = append(result, "case-expression")
			}
			caseDepth++
		} else if caseDepth == 0 {
			result = append(result, expression)
		} else if expression == "END" {
			caseDepth--
		}
	}
	return result
}

// sqliteGroups returns nil for the TypeScript's undefined.
func sqliteGroups(sql string) (sqliteGroup, bool) {
	// Groups are built bottom-up: each open parenthesis pushes a frame that is appended to its parent when closed.
	frames := []sqliteGroup{{}}
	for _, token := range sqliteExpressionTokens(sql) {
		if token == "(" {
			frames = append(frames, sqliteGroup{})
		} else if token == ")" {
			if len(frames) == 1 {
				return nil, false
			}
			child := frames[len(frames)-1]
			frames = frames[:len(frames)-1]
			frames[len(frames)-1] = append(frames[len(frames)-1], sqliteItem{group: child, isGroup: true})
		} else {
			frames[len(frames)-1] = append(frames[len(frames)-1], stringItem(token))
		}
	}
	if len(frames) == 1 {
		return frames[0], true
	}
	return nil, false
}

func sqliteLiteralText(terms sqliteGroup) string {
	if len(terms) == 1 && terms[0].isGroup {
		return sqliteLiteralText(terms[0].group)
	}
	if len(terms) == 2 && (terms[0].is("+") || terms[0].is("-")) && terms[1].isGroup {
		inner := sqliteLiteralText(terms[1].group)
		if inner != "" {
			return terms[0].text + inner
		}
		return ""
	}
	for _, term := range terms {
		if term.isGroup {
			return ""
		}
	}
	var joined strings.Builder
	for _, term := range terms {
		joined.WriteString(term.text)
	}
	return joined.String()
}

func isNonnegativeInteger(text string) bool {
	number, ok := jskit.ToNumber(text)
	return ok && !math.IsInf(number, 0) && number == math.Trunc(number) && number >= 0
}

func isNonnegativeNumericLimit(value string) bool {
	if value == "TRUE" || value == "FALSE" {
		return true
	}
	if strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'") {
		inner := jskit.Trim(strings.ReplaceAll(innerOfQuotes(value), "''", "'"))
		return decimalLiteral.Test(inner) && isNonnegativeInteger(inner)
	}
	return nonnegativeHex.Test(value) || (decimalLiteral.Test(value) && isNonnegativeInteger(value))
}

func hasNonnegativeSqliteLimit(groups sqliteGroup) bool {
	index := -1
	for position := len(groups) - 1; position >= 0; position-- {
		if groups[position].is("LIMIT") {
			index = position
			break
		}
	}
	if index < 0 {
		return false
	}
	terms := groups[index+1:]
	// SQLite's two-argument LIMIT puts the row count after the comma.
	comma := indexOfItem(terms, ",", 0)
	offset := indexOfItem(terms, "OFFSET", 0)
	var valueTerms sqliteGroup
	if comma != -1 {
		valueTerms = terms[comma+1:]
	} else if offset == -1 {
		valueTerms = terms
	} else {
		valueTerms = terms[:offset]
	}
	return isNonnegativeNumericLimit(sqliteLiteralText(valueTerms))
}

// indexOfItem is `items.indexOf(value, from)` for a string value.
func indexOfItem(items sqliteGroup, value string, from int) int {
	for position := max(from, 0); position < len(items); position++ {
		if items[position].is(value) {
			return position
		}
	}
	return -1
}

func includesItem(items sqliteGroup, value string) bool {
	return indexOfItem(items, value, 0) != -1
}

func isAggregateCall(name string, args sqliteGroup) bool {
	if !scalarAggregates[name] {
		return false
	}
	// SQLite's two-or-more-argument min()/max() are scalar functions, not aggregates.
	if name == "MIN" || name == "MAX" {
		return len(args) > 0 && !includesItem(args, ",")
	}
	return true
}

func hasScalarAggregate(group sqliteGroup) bool {
	if includesItem(group, "SELECT") || includesItem(group, "VALUES") {
		return false
	}
	for index := 0; index < len(group); index++ {
		token := group[index]
		if token.isGroup {
			if hasScalarAggregate(token.group) {
				return true
			}
			continue
		}
		if index+1 >= len(group) || !group[index+1].isGroup {
			continue
		}
		args := group[index+1].group
		if isAggregateCall(token.text, args) {
			after := index + 2
			if after < len(group) && group[after].is("FILTER") && after+1 < len(group) && group[after+1].isGroup {
				after += 2
			}
			if after >= len(group) || !group[after].is("OVER") {
				return true
			}
		}
	}
	return false
}

// sliceItems is `items.slice(start, end)` for non-negative bounds, `end` < 0 meaning undefined.
func sliceItems(items sqliteGroup, start int, end int) sqliteGroup {
	if end < 0 || end > len(items) {
		end = len(items)
	}
	if start >= end {
		return sqliteGroup{}
	}
	return items[start:end]
}

func indexOfString(words []string, value string, from int) int {
	for position := max(from, 0); position < len(words); position++ {
		if words[position] == value {
			return position
		}
	}
	return -1
}

func isSingleRowSelect(groups sqliteGroup, outer []string) bool {
	for _, word := range outer {
		if compoundSelect[word] {
			return false
		}
	}
	selectIndex := indexOfString(outer, "SELECT", 0)
	if selectIndex < 0 {
		return false
	}
	start := selectIndex + 1
	if selectIndex+1 < len(outer) && (outer[selectIndex+1] == "DISTINCT" || outer[selectIndex+1] == "ALL") {
		start = selectIndex + 2
	}
	fromIndex := indexOfString(outer, "FROM", start)
	selectList := sliceItems(groups, start, fromIndex)
	if len(selectList) == 0 {
		return false
	}
	if fromIndex < 0 {
		return true
	}
	if indexOfString(outer, "GROUP", 0) != -1 {
		return false
	}
	items := []sqliteGroup{{}}
	for _, token := range selectList {
		if token.is(",") {
			items = append(items, sqliteGroup{})
		} else {
			items[len(items)-1] = append(items[len(items)-1], token)
		}
	}
	for _, item := range items {
		if len(item) > 0 && hasScalarAggregate(item) {
			return true
		}
	}
	return false
}

func isSqliteSelect(sql string) bool {
	first, ok := sqliteGroups(sql)
	if !ok || len(first) == 0 {
		return false
	}
	if !first[0].is("WITH") {
		return first[0].is("SELECT")
	}
	for _, token := range first {
		if !token.isGroup && sqliteResultCommand[token.text] {
			return token.text == "SELECT"
		}
	}
	return false
}

// SqliteSelectMayReadMultipleRows is sqliteSelectMayReadMultipleRows.
func SqliteSelectMayReadMultipleRows(sql string) bool {
	tokens, ok := sqliteGroups(sql)
	if !ok {
		return false
	}
	groups := tokens
	if len(tokens) > 0 && tokens[len(tokens)-1].is(";") {
		groups = tokens[:len(tokens)-1]
	}
	outer := make([]string, len(groups))
	for position, token := range groups {
		if token.isGroup {
			outer[position] = "()"
		} else {
			outer[position] = token.text
		}
	}
	firstCommand := ""
	for _, word := range outer {
		if sqliteResultCommand[word] {
			firstCommand = word
			break
		}
	}
	if firstCommand != "SELECT" || hasNonnegativeSqliteLimit(groups) {
		return false
	}
	if indexOfString(outer, ";", 0) != -1 || isSingleRowSelect(groups, outer) {
		return false
	}
	return true
}
