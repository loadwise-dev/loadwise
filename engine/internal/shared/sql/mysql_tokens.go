package sql

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Offsets (token start/end, statement ranges) are UTF-8 byte offsets. Known difference from the TypeScript, which
// walks UTF-16 units: a character outside the BMP that is not a word character becomes one punct token here and two
// (lone surrogate) punct tokens there.

type qualifiedName struct {
	table  string
	schema *string
	next   int
}

type recognizer func(tokens []model.MysqlToken) (model.RecognizedStatement, bool)

const defaultDelimiter = ";"

var columnSkipWords = map[string]bool{"COLUMN": true}
var nonColumnDropWords = map[string]bool{"INDEX": true, "KEY": true, "PRIMARY": true, "FOREIGN": true, "CONSTRAINT": true, "CHECK": true, "PARTITION": true}
var onlineIgnoreWords = map[string]bool{"ONLINE": true, "IGNORE": true}

// isWordCharacter is `/[\p{L}\p{N}_$@]/u.test(text[index])`: a UTF-16 unit, so a code point outside the BMP never
// matches.
func isWordCharacter(character rune) bool {
	if character >= 0x10000 {
		return false
	}
	return unicode.IsLetter(character) || unicode.IsNumber(character) || character == '_' || character == '$' || character == '@'
}

// isJsWhitespace is `/\s/.test(character)`.
func isJsWhitespace(character rune) bool {
	return jskit.IsWhitespace(character)
}

// isWhitespaceAt is `/\s/.test(text[index])`.
func isWhitespaceAt(text string, index int) bool {
	character, _ := utf8.DecodeRuneInString(text[index:])
	return isJsWhitespace(character)
}

func isLineCommentStart(text string, index int) bool {
	if text[index] == '#' {
		return true
	}
	return text[index] == '-' && index+1 < len(text) && text[index+1] == '-' && (index+2 >= len(text) || isWhitespaceAt(text, index+2))
}

func skipBlockComment(text string, index int) int {
	close := strings.Index(text[min(index+2, len(text)):], "*/")
	if close == -1 {
		return len(text)
	}
	return min(index+2, len(text)) + close + 2
}

// MySQL strings allow both doubled quotes and backslash escapes; backticks only double.
func skipQuoted(text string, index int, quote byte) int {
	cursor := index + 1
	for cursor < len(text) {
		character := text[cursor]
		if character == '\\' && quote != '`' {
			// Skips the escaped character, a whole code point.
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

func skipTrivia(text string, start int, end int) int {
	index := start
	for index < end {
		if isWhitespaceAt(text, index) {
			_, width := utf8.DecodeRuneInString(text[index:])
			index += width
		} else if isLineCommentStart(text, index) {
			index = system.SkipLineComment(text, index)
		} else if strings.HasPrefix(text[index:], "/*") {
			index = skipBlockComment(text, index)
		} else {
			break
		}
	}
	return min(index, end)
}

// createToken: `value` is nil for the TypeScript default `text.slice(start, end)`.
func createToken(tokenType model.MysqlTokenType, text string, start int, end int, value *string) model.MysqlToken {
	tokenValue := text[start:end]
	if value != nil {
		tokenValue = *value
	}
	// Keep backticks in keyword comparisons while exposing the decoded identifier as value.
	spelling := tokenValue
	if tokenType == model.MysqlTokenTypeIdent {
		spelling = text[start:end]
	}
	return model.MysqlToken{Type: tokenType, Value: tokenValue, Upper: jskit.ToUpperCase(spelling), Start: start, End: end}
}

func readQuotedToken(text string, index int) model.MysqlToken {
	quote := text[index]
	end := skipQuoted(text, index, quote)
	if quote == '`' {
		// The TypeScript drops the last UTF-16 unit, the closing backtick or the last character of an unterminated name.
		_, lastWidth := utf8.DecodeLastRuneInString(text[:end])
		name := strings.ReplaceAll(text[index+1:max(index+1, end-lastWidth)], "``", "`")
		return createToken(model.MysqlTokenTypeIdent, text, index, end, &name)
	}
	return createToken(model.MysqlTokenTypeString, text, index, end, nil)
}

func readWordToken(text string, index int, end int) model.MysqlToken {
	cursor := index
	for cursor < end {
		character, width := utf8.DecodeRuneInString(text[cursor:])
		if !isWordCharacter(character) {
			break
		}
		cursor += width
	}
	return createToken(model.MysqlTokenTypeWord, text, index, cursor, nil)
}

// Tokens of text[start, end): comments are dropped, positions stay absolute.
func tokenizeRange(text string, start int, end int) []model.MysqlToken {
	tokens := []model.MysqlToken{}
	index := start
	for index < end {
		trivia := skipTrivia(text, index, end)
		if trivia != index {
			index = trivia
			continue
		}
		character, width := utf8.DecodeRuneInString(text[index:])
		if character == '\'' || character == '"' || character == '`' {
			token := readQuotedToken(text, index)
			tokens = append(tokens, token)
			index = token.End
		} else if isWordCharacter(character) {
			token := readWordToken(text, index, end)
			tokens = append(tokens, token)
			index = token.End
		} else {
			tokens = append(tokens, createToken(model.MysqlTokenTypePunct, text, index, index+width, nil))
			index += width
		}
	}
	return tokens
}

// TokenizeRange is tokenizeRange.
func TokenizeRange(text string, start int, end int) []model.MysqlToken {
	return tokenizeRange(text, start, end)
}

type delimiterMatch struct {
	delimiter string
	end       int
}

// readDelimiterCommand is `^delimiter[ \t]+(\S+)[^\n]*`, read by hand: a regular expression copies the whole line for
// every statement on it.
func readDelimiterCommand(text string, index int) *delimiterMatch {
	// Every statement asks, so look for the end of the line only when the line is a command.
	const keyword = "delimiter"
	if len(text)-index < len(keyword) || !strings.EqualFold(text[index:index+len(keyword)], keyword) {
		return nil
	}
	rest := text[index+len(keyword):]
	argument := strings.TrimLeft(rest, " \t")
	if len(argument) == len(rest) {
		return nil
	}
	length := strings.IndexFunc(argument, isJsWhitespace)
	if length == -1 {
		length = len(argument)
	}
	if length == 0 {
		return nil
	}
	end := len(text)
	if lineEnd := strings.IndexByte(text[index:], '\n'); lineEnd != -1 {
		end = index + lineEnd
	}
	return &delimiterMatch{delimiter: argument[:length], end: end}
}

func findStatementEnd(text string, start int, delimiter string) int {
	index := start
	// The next occurrence is searched once: comparing at every position takes quadratic time with a long delimiter.
	next := -1
	for index < len(text) {
		character := text[index]
		if next < index {
			found := strings.Index(text[index:], delimiter)
			if found < 0 {
				next = len(text)
			} else {
				next = index + found
			}
		}
		if next == index {
			return index
		}
		if isLineCommentStart(text, index) {
			index = system.SkipLineComment(text, index)
		} else if strings.HasPrefix(text[index:], "/*") {
			index = skipBlockComment(text, index)
		} else if character == '\'' || character == '"' || character == '`' {
			index = skipQuoted(text, index, character)
		} else {
			index++
		}
	}
	return len(text)
}

// Statement ranges, honouring `DELIMITER xx` commands (which are not statements themselves).
func splitStatementRanges(text string) []model.StatementRange {
	ranges := []model.StatementRange{}
	delimiter := defaultDelimiter
	index := 0
	for index < len(text) {
		start := skipTrivia(text, index, len(text))
		if start >= len(text) {
			break
		}
		command := readDelimiterCommand(text, start)
		if command != nil {
			delimiter = command.delimiter
			index = command.end
			continue
		}
		end := findStatementEnd(text, start, delimiter)
		if end > start {
			ranges = append(ranges, model.StatementRange{Start: start, End: end})
		}
		index = end + len(delimiter)
	}
	return ranges
}

func tokenAt(tokens []model.MysqlToken, index int) *model.MysqlToken {
	if index < 0 || index >= len(tokens) {
		return nil
	}
	return &tokens[index]
}

// upperAt is `tokens[index]?.upper`, with "" for undefined (no token has an empty upper).
func upperAt(tokens []model.MysqlToken, index int) string {
	token := tokenAt(tokens, index)
	if token == nil {
		return ""
	}
	return token.Upper
}

// valueAt is `tokens[index]?.value ?? null`.
func valueAt(tokens []model.MysqlToken, index int) *string {
	token := tokenAt(tokens, index)
	if token == nil {
		return nil
	}
	value := token.Value
	return &value
}

// innerOfQuotes is `value.slice(1, -1)`.
func innerOfQuotes(value string) string {
	if len(value) < 2 {
		return ""
	}
	return value[1 : len(value)-1]
}

func readQualifiedName(tokens []model.MysqlToken, position int) *qualifiedName {
	parts := []string{}
	cursor := position
	for isNameToken(tokenAt(tokens, cursor)) {
		// ANSI_QUOTES applies in name positions. Keep double-quoted values as strings in the shared lexer.
		token := tokens[cursor]
		if token.Type == model.MysqlTokenTypeString {
			parts = append(parts, strings.ReplaceAll(innerOfQuotes(token.Value), `""`, `"`))
		} else {
			parts = append(parts, token.Value)
		}
		dot := tokenAt(tokens, cursor+1)
		if dot != nil && dot.Value == "." && isNameToken(tokenAt(tokens, cursor+2)) {
			cursor += 2
		} else {
			cursor++
			break
		}
	}
	if len(parts) == 0 {
		return nil
	}
	var schema *string
	if len(parts) > 1 {
		schema = &parts[len(parts)-2]
	}
	return &qualifiedName{table: parts[len(parts)-1], schema: schema, next: cursor}
}

func isNameToken(token *model.MysqlToken) bool {
	return token != nil &&
		(token.Type == model.MysqlTokenTypeIdent ||
			token.Type == model.MysqlTokenTypeWord ||
			(token.Type == model.MysqlTokenTypeString && strings.HasPrefix(token.Value, `"`) && strings.HasSuffix(token.Value, `"`)))
}

func skipWords(tokens []model.MysqlToken, position int, words map[string]bool) int {
	cursor := position
	for cursor < len(tokens) && tokens[cursor].Type == model.MysqlTokenTypeWord && words[tokens[cursor].Upper] {
		cursor++
	}
	return cursor
}

// Position after an `IF EXISTS` / `IF NOT EXISTS` clause starting at `position`, else `position`.
func skipIfClause(tokens []model.MysqlToken, position int) int {
	if upperAt(tokens, position) != "IF" {
		return position
	}
	existsAt := position + 1
	if upperAt(tokens, position+1) == "NOT" {
		existsAt = position + 2
	}
	if upperAt(tokens, existsAt) == "EXISTS" {
		return existsAt + 1
	}
	return position
}

func skipColumnKeywords(tokens []model.MysqlToken, position int) int {
	return skipIfClause(tokens, skipWords(tokens, position, columnSkipWords))
}

func readOptionValue(tokens []model.MysqlToken, optionName string) *string {
	for index := 0; index < len(tokens); index++ {
		if tokens[index].Type != model.MysqlTokenTypeWord || tokens[index].Upper != optionName {
			continue
		}
		valueIndex := index + 1
		if next := tokenAt(tokens, index+1); next != nil && next.Value == "=" {
			valueIndex = index + 2
		}
		if token := tokenAt(tokens, valueIndex); token != nil {
			upper := token.Upper
			return &upper
		}
	}
	return nil
}

func splitTopLevelCommas(tokens []model.MysqlToken) [][]model.MysqlToken {
	groups := [][]model.MysqlToken{{}}
	depth := 0
	for _, token := range tokens {
		punctuation := ""
		isPunctuation := token.Type == model.MysqlTokenTypePunct
		if isPunctuation {
			punctuation = token.Value
		}
		if isPunctuation && punctuation == "(" {
			depth++
		} else if isPunctuation && punctuation == ")" {
			depth--
		}
		if isPunctuation && punctuation == "," && depth == 0 {
			groups = append(groups, []model.MysqlToken{})
		} else {
			groups[len(groups)-1] = append(groups[len(groups)-1], token)
		}
	}
	nonEmpty := [][]model.MysqlToken{}
	for _, group := range groups {
		if len(group) > 0 {
			nonEmpty = append(nonEmpty, group)
		}
	}
	return nonEmpty
}

func hasWordSequence(tokens []model.MysqlToken, words ...string) bool {
	for index := range tokens {
		matches := true
		for offset, word := range words {
			if tokenAt(tokens, index+offset) == nil || tokens[index+offset].Upper != word {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

func describeAddColumn(tokens []model.MysqlToken, position int) model.AlterAction {
	namePosition := skipColumnKeywords(tokens, position)
	rest := []model.MysqlToken{}
	if namePosition+1 < len(tokens) {
		rest = tokens[namePosition+1:]
	}
	autoIncrement := false
	for _, token := range rest {
		if token.Type == model.MysqlTokenTypeWord && token.Upper == "AUTO_INCREMENT" {
			autoIncrement = true
			break
		}
	}
	return model.AlterAction{
		Type:          model.AlterActionAddColumn,
		Column:        valueAt(tokens, namePosition),
		NotNull:       hasWordSequence(rest, "NOT", "NULL"),
		HasDefault:    hasWordSequence(rest, "DEFAULT"),
		AutoIncrement: autoIncrement,
	}
}

func describeAdd(tokens []model.MysqlToken) model.AlterAction {
	afterAdd := 1
	next := upperAt(tokens, afterAdd)
	constraint := next
	if next == "CONSTRAINT" {
		constraint = upperAt(tokens, afterAdd+1)
	}
	namedConstraint := ""
	if next == "CONSTRAINT" && isNameToken(tokenAt(tokens, afterAdd+1)) {
		namedConstraint = upperAt(tokens, afterAdd+2)
	}
	switch next {
	case "INDEX", "KEY", "FULLTEXT", "SPATIAL":
		return model.AlterAction{Type: model.AlterActionAddIndex, Unique: false}
	case "UNIQUE":
		return model.AlterAction{Type: model.AlterActionAddIndex, Unique: true}
	case "CONSTRAINT", "PRIMARY", "FOREIGN", "CHECK", "PARTITION":
		return model.AlterAction{Type: model.AlterActionAddConstraint, PrimaryKey: constraint == "PRIMARY" || namedConstraint == "PRIMARY"}
	}
	return describeAddColumn(tokens, afterAdd)
}

// addedElements splits `ADD [COLUMN] (c int, d int, KEY (c))`, which adds several columns and keys in one action. Any
// other action is returned whole.
func addedElements(action []model.MysqlToken) [][]model.MysqlToken {
	open := skipColumnKeywords(action, 1)
	if action[0].Upper != "ADD" || upperAt(action, open) != "(" {
		return [][]model.MysqlToken{action}
	}
	elements := tokensFrom(action, open+1)
	if last := len(elements) - 1; last >= 0 && elements[last].Value == ")" {
		elements = elements[:last]
	}
	return splitTopLevelCommas(elements)
}

func describeDrop(tokens []model.MysqlToken) model.AlterAction {
	next := upperAt(tokens, 1)
	if next == "PRIMARY" {
		return model.AlterAction{Type: model.AlterActionDropPrimaryKey}
	}
	if next == "INDEX" || next == "KEY" {
		return model.AlterAction{Type: model.AlterActionDropIndex, Index: valueAt(tokens, skipIfClause(tokens, 2))}
	}
	if nonColumnDropWords[next] {
		return model.AlterAction{Type: model.AlterActionDropConstraint}
	}
	return model.AlterAction{Type: model.AlterActionDropColumn, Column: valueAt(tokens, skipColumnKeywords(tokens, 1))}
}

func describeRename(tokens []model.MysqlToken) model.AlterAction {
	next := upperAt(tokens, 1)
	if next == "COLUMN" {
		column := skipIfClause(tokens, 2)
		return model.AlterAction{Type: model.AlterActionRenameColumn, Column: valueAt(tokens, column), NewName: valueAt(tokens, column+2)}
	}
	if next == "INDEX" || next == "KEY" {
		return model.AlterAction{Type: model.AlterActionRenameIndex}
	}
	nameStart := 1
	if next == "TO" || next == "AS" {
		nameStart = 2
	}
	return model.AlterAction{Type: model.AlterActionRenameTable, NewName: valueAt(tokens, nameStart)}
}

func describeAlterAction(tokens []model.MysqlToken) model.AlterAction {
	keyword := tokens[0].Upper
	afterKeyword := skipColumnKeywords(tokens, 1)
	if keyword == "ADD" {
		return describeAdd(tokens)
	}
	if keyword == "DROP" {
		return describeDrop(tokens)
	}
	if keyword == "MODIFY" {
		return model.AlterAction{Type: model.AlterActionModifyColumn, Column: valueAt(tokens, afterKeyword)}
	}
	if keyword == "CHANGE" {
		return model.AlterAction{Type: model.AlterActionChangeColumn, Column: valueAt(tokens, afterKeyword), NewName: valueAt(tokens, afterKeyword+1)}
	}
	if keyword == "RENAME" {
		return describeRename(tokens)
	}
	if keyword == "CONVERT" && upperAt(tokens, 1) == "TO" {
		return model.AlterAction{Type: model.AlterActionConvertCharset}
	}
	return model.AlterAction{Type: model.AlterActionOther}
}

func isStatementOption(actionTokens []model.MysqlToken) bool {
	return actionTokens[0].Type == model.MysqlTokenTypeWord && (actionTokens[0].Upper == "ALGORITHM" || actionTokens[0].Upper == "LOCK")
}

func alterTableName(tokens []model.MysqlToken) *qualifiedName {
	position := skipWords(tokens, 1, onlineIgnoreWords)
	if upperAt(tokens, position) != "TABLE" {
		return nil
	}
	return readQualifiedName(tokens, skipIfClause(tokens, position+1))
}

func topLevelTokens(tokens []model.MysqlToken) []model.MysqlToken {
	depth := 0
	result := []model.MysqlToken{}
	for _, token := range tokens {
		if token.Type == model.MysqlTokenTypePunct && token.Value == ")" {
			depth--
		}
		atTop := depth == 0
		if token.Type == model.MysqlTokenTypePunct && token.Value == "(" {
			depth++
		}
		if atTop {
			result = append(result, token)
		}
	}
	return result
}

func tokensFrom(tokens []model.MysqlToken, start int) []model.MysqlToken {
	if start >= len(tokens) {
		return []model.MysqlToken{}
	}
	return tokens[start:]
}

func recognizeAlterTable(tokens []model.MysqlToken) (model.RecognizedStatement, bool) {
	name := alterTableName(tokens)
	if name == nil {
		return model.RecognizedStatement{}, false
	}
	groups := splitTopLevelCommas(tokensFrom(tokens, name.next))
	options := []model.MysqlToken{}
	for _, group := range groups {
		if isStatementOption(group) {
			options = append(options, group...)
		}
	}
	actions := []model.AlterAction{}
	for _, group := range groups {
		if isStatementOption(group) {
			continue
		}
		for _, element := range addedElements(group) {
			start := element[0].Start
			action := model.AlterAction{}
			if element[0].Start == group[0].Start {
				action = describeAlterAction(element)
			} else {
				action = describeAdd(append([]model.MysqlToken{group[0]}, element...))
			}
			action.Start = &start
			actions = append(actions, action)
		}
	}
	return model.RecognizedStatement{
		Kind:      model.StatementKindAlterTable,
		Table:     name.table,
		Schema:    name.schema,
		Actions:   actions,
		Algorithm: readOptionValue(options, "ALGORITHM"),
		Lock:      readOptionValue(options, "LOCK"),
	}, true
}

func recognizeCreateIndex(tokens []model.MysqlToken) (model.RecognizedStatement, bool) {
	position := 1
	modifiers := []string{}
	for {
		upper := upperAt(tokens, position)
		if upper != "UNIQUE" && upper != "FULLTEXT" && upper != "SPATIAL" && upper != "ONLINE" {
			break
		}
		modifiers = append(modifiers, upper)
		position++
	}
	if upperAt(tokens, position) != "INDEX" {
		return model.RecognizedStatement{}, false
	}
	index := valueAt(tokens, skipIfClause(tokens, position+1))
	onPosition := -1
	for tokenIndex, token := range tokens {
		if tokenIndex > position && token.Upper == "ON" {
			onPosition = tokenIndex
			break
		}
	}
	var name *qualifiedName
	if onPosition != -1 {
		name = readQualifiedName(tokens, onPosition+1)
	}
	if name == nil {
		return model.RecognizedStatement{}, false
	}
	options := topLevelTokens(tokensFrom(tokens, name.next))
	unique := false
	for _, modifier := range modifiers {
		if modifier == "UNIQUE" {
			unique = true
		}
	}
	return model.RecognizedStatement{
		Kind:      model.StatementKindCreateIndex,
		Index:     index,
		Table:     name.table,
		Schema:    name.schema,
		Unique:    unique,
		Algorithm: readOptionValue(options, "ALGORITHM"),
		Lock:      readOptionValue(options, "LOCK"),
	}, true
}

func readNameList(tokens []model.MysqlToken, position int) []model.TableName {
	names := []model.TableName{}
	cursor := position
	for {
		name := readQualifiedName(tokens, cursor)
		if name == nil {
			break
		}
		names = append(names, model.TableName{Table: name.table, Schema: name.schema})
		cursor = name.next
		if token := tokenAt(tokens, cursor); token == nil || token.Value != "," {
			break
		}
		cursor++
	}
	return names
}

func recognizeDrop(tokens []model.MysqlToken) (model.RecognizedStatement, bool) {
	target := 1
	if upperAt(tokens, 1) == "TEMPORARY" {
		target = 2
	}
	if upperAt(tokens, target) == "TABLE" {
		return model.RecognizedStatement{Kind: model.StatementKindDropTable, Tables: readNameList(tokens, skipIfClause(tokens, target+1))}, true
	}
	if upperAt(tokens, target) == "INDEX" {
		onPosition := -1
		for tokenIndex, token := range tokens {
			if token.Upper == "ON" {
				onPosition = tokenIndex
				break
			}
		}
		var name *qualifiedName
		if onPosition != -1 {
			name = readQualifiedName(tokens, onPosition+1)
		}
		if name == nil {
			return model.RecognizedStatement{}, false
		}
		options := tokensFrom(tokens, name.next)
		return model.RecognizedStatement{
			Kind:      model.StatementKindDropIndex,
			Index:     valueAt(tokens, skipIfClause(tokens, target+1)),
			Table:     name.table,
			Schema:    name.schema,
			Algorithm: readOptionValue(options, "ALGORITHM"),
			Lock:      readOptionValue(options, "LOCK"),
		}, true
	}
	return model.RecognizedStatement{}, false
}

func recognizeRenameTable(tokens []model.MysqlToken) (model.RecognizedStatement, bool) {
	if upperAt(tokens, 1) != "TABLE" {
		return model.RecognizedStatement{}, false
	}
	renames := []model.TableRename{}
	cursor := 2
	for {
		from := readQualifiedName(tokens, cursor)
		if from == nil || upperAt(tokens, from.next) != "TO" {
			break
		}
		to := readQualifiedName(tokens, from.next+1)
		if to == nil {
			break
		}
		renames = append(renames, model.TableRename{
			From: model.TableName{Table: from.table, Schema: from.schema},
			To:   model.TableName{Table: to.table, Schema: to.schema},
		})
		cursor = to.next
		if token := tokenAt(tokens, cursor); token == nil || token.Value != "," {
			break
		}
		cursor++
	}
	if len(renames) > 0 {
		return model.RecognizedStatement{Kind: model.StatementKindRenameTable, Renames: renames}, true
	}
	return model.RecognizedStatement{}, false
}

// recognizerFor picks the recognizer of the statement's first word.
func recognizerFor(keyword string) recognizer {
	switch keyword {
	case "ALTER":
		return recognizeAlterTable
	case "CREATE":
		return recognizeCreateIndex
	case "DROP":
		return recognizeDrop
	case "RENAME":
		return recognizeRenameTable
	}
	return nil
}

func recognizeStatement(tokens []model.MysqlToken) model.RecognizedStatement {
	var found recognizer
	if len(tokens) > 0 {
		found = recognizerFor(tokens[0].Upper)
	}
	if found != nil {
		if statement, ok := found(tokens); ok {
			return statement
		}
	}
	// Anything the recognizers do not fully understand stays 'other' rather than being guessed.
	return model.RecognizedStatement{Kind: model.StatementKindOther}
}

func parseMysqlStatements(text string) []model.MysqlStatement {
	index := createPositionIndex(text)
	statements := []model.MysqlStatement{}
	for _, statementRange := range splitStatementRanges(text) {
		tokens := tokenizeRange(text, statementRange.Start, statementRange.End)
		begin := index.fromByteOffset(statementRange.Start)
		statements = append(statements, model.MysqlStatement{
			RecognizedStatement: recognizeStatement(tokens),
			Start:               statementRange.Start,
			End:                 statementRange.End,
			Line:                begin.Line,
			Column:              begin.Column,
			Text:                text[statementRange.Start:statementRange.End],
		})
	}
	return statements
}
