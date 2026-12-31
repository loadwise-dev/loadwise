package dbevidence

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	sqltext "github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// MySQLQuery is one statement of a `perf db --queries` file.
type MySQLQuery struct {
	Text   string `json:"text"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Select bool   `json:"select"`
	// Refusal answers for a SELECT, so explaining it needs no further request.
	Refusal string `json:"refusal"`
}

// MySQLQueries splits a script and marks the statements that may be explained.
func MySQLQueries(script string) []MySQLQuery {
	queries := []MySQLQuery{}
	for _, statement := range sqltext.MysqlScriptStatements(script) {
		query := MySQLQuery{Text: statement.Text, Line: statement.Line, Column: statement.Column, Select: IsMySQLSelect(statement.Text)}
		if query.Select {
			query.Refusal = MySQLExplainRefusal(statement.Text)
		}
		queries = append(queries, query)
	}
	return queries
}

func mysqlTokens(sql string) []model.MysqlToken {
	return sqltext.TokenizeRange(sql, 0, len(sql))
}

var mysqlResultCommands = map[string]bool{"SELECT": true, "UPDATE": true, "INSERT": true, "REPLACE": true, "DELETE": true, "VALUES": true, "TABLE": true}

// IsMySQLSelect reports whether the statement's result comes from a SELECT.
func IsMySQLSelect(sql string) bool {
	tokens := mysqlTokens(sql)
	if len(tokens) == 0 || tokens[0].Type != model.MysqlTokenTypeWord {
		return false
	}
	if tokens[0].Upper != "WITH" {
		return tokens[0].Upper == "SELECT"
	}
	// The SELECT inside a CTE says nothing about the statement that consumes it.
	depth := 0
	for _, token := range tokens {
		switch {
		case token.Type == model.MysqlTokenTypePunct && token.Value == "(":
			depth++
		case token.Type == model.MysqlTokenTypePunct && token.Value == ")":
			depth--
		case depth == 0 && token.Type == model.MysqlTokenTypeWord && mysqlResultCommands[token.Upper]:
			return token.Upper == "SELECT"
		}
	}
	return false
}

// MySQLCheck is what one statement may be used for.
type MySQLCheck struct {
	Select  bool   `json:"select"`
	Refusal string `json:"refusal"`
}

// ExplainChecks answers for several statements of one server at once, in their order.
func ExplainChecks(engine string, statements []string) []any {
	answers := []any{}
	for _, statement := range statements {
		if engine == "mysql" {
			answers = append(answers, MySQLCheck{Select: IsMySQLSelect(statement), Refusal: MySQLExplainRefusal(statement)})
		} else {
			answers = append(answers, PostgresExplainCandidate(statement).Answer())
		}
	}
	return answers
}

var mysqlExecutableComment = regexp.MustCompile(`/\*[Mm]?!`)

const delimiterKeyword = "delimiter"

func isLineTerminator(character rune) bool {
	return character == '\n' || character == '\r' || character == '\u2028' || character == '\u2029'
}

func isASCIIWord(character byte) bool {
	return character == '_' || '0' <= character && character <= '9' || 'a' <= character && character <= 'z' || 'A' <= character && character <= 'Z'
}

// hasDelimiterDirective is `/^[^\S\r\n\u2028\u2029]*delimiter\b/im`, which Go's regular expressions cannot spell:
// their `^` and `\s` know fewer line ends and spaces.
func hasDelimiterDirective(sql string) bool {
	lineStart := true
	for index, character := range sql {
		if isLineTerminator(character) {
			lineStart = true
			continue
		}
		if !lineStart || jskit.IsWhitespace(character) {
			continue
		}
		lineStart = false
		end := index + len(delimiterKeyword)
		if utf8.RuneLen(character) == 1 && end <= len(sql) && strings.EqualFold(sql[index:end], delimiterKeyword) &&
			(end == len(sql) || !isASCIIWord(sql[end])) {
			return true
		}
	}
	return false
}

// MySQLExplainRefusal says why a statement may not be sent after EXPLAIN, or "" when it is one plain SELECT.
// EXPLAIN without ANALYZE never executes on MySQL; this still keeps it to that.
func MySQLExplainRefusal(sql string) string {
	switch {
	case jskit.Trim(sql) == "":
		return "EXPLAIN needs a statement."
	// Executable comments and DELIMITER directives are refused outright.
	case mysqlExecutableComment.MatchString(sql):
		return "Executable comments are not explained."
	case hasDelimiterDirective(sql):
		return "DELIMITER directives are not allowed in EXPLAIN."
	}
	if count := len(sqltext.MysqlScriptStatements(sql)); count != 1 {
		return fmt.Sprintf("Expected one statement, found %d.", count)
	}
	if !IsMySQLSelect(sql) {
		return "Only SELECT statements are explained on MySQL."
	}
	return ""
}

// MySQL's EXPLAIN names a table by its alias (`FROM orders o` gives table_name `o`), so plan entries are resolved
// through the aliases the statement declares.
type mysqlTableName struct {
	Schema *string `json:"schema,omitempty"`
	Name   string  `json:"name"`
}

// EXPLAIN can reuse a name in different query blocks. Nil marks a name with conflicting targets.
type mysqlAliases map[string]*mysqlTableName

// Words that can follow a table reference and are not an alias.
var mysqlClauseWords = map[string]bool{
	"WHERE": true, "JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "CROSS": true, "NATURAL": true,
	"STRAIGHT_JOIN": true, "ON": true, "USING": true, "USE": true, "FORCE": true, "IGNORE": true, "PARTITION": true,
	"GROUP": true, "ORDER": true, "HAVING": true, "WINDOW": true, "LIMIT": true, "UNION": true, "EXCEPT": true,
	"INTERSECT": true, "FOR": true, "LOCK": true, "INTO": true,
}

func isMySQLNameAt(tokens []model.MysqlToken, position int) bool {
	return position < len(tokens) && (tokens[position].Type == model.MysqlTokenTypeIdent || tokens[position].Type == model.MysqlTokenTypeWord)
}

func hasValueAt(tokens []model.MysqlToken, position int, value string) bool {
	return position < len(tokens) && tokens[position].Value == value
}

func sameTable(left, right *mysqlTableName) bool {
	if left.Name != right.Name || (left.Schema == nil) != (right.Schema == nil) {
		return false
	}
	return left.Schema == nil || *left.Schema == *right.Schema
}

// readReference reads `[schema.]table [AS] alias` at `position`; it returns the position after it.
func (aliases mysqlAliases) readReference(tokens []model.MysqlToken, position int) int {
	if !isMySQLNameAt(tokens, position) {
		return position
	}
	table := &mysqlTableName{Name: tokens[position].Value}
	cursor := position + 1
	if hasValueAt(tokens, position+1, ".") && isMySQLNameAt(tokens, position+2) {
		table = &mysqlTableName{Schema: &tokens[position].Value, Name: tokens[position+2].Value}
		cursor = position + 3
	}
	if cursor < len(tokens) && tokens[cursor].Upper == "AS" {
		cursor++
	}
	name := table.Name
	aliased := isMySQLNameAt(tokens, cursor) && (tokens[cursor].Type == model.MysqlTokenTypeIdent || !mysqlClauseWords[tokens[cursor].Upper])
	if aliased {
		name = tokens[cursor].Value
		cursor++
	}
	if previous, found := aliases[name]; !found {
		aliases[name] = table
	} else if previous != nil && !sameTable(previous, table) {
		aliases[name] = nil
	}
	return cursor
}

// mysqlTableAliases reads the aliases declared after FROM and JOIN, including comma-separated FROM lists.
func mysqlTableAliases(sql string) mysqlAliases {
	aliases := mysqlAliases{}
	tokens := mysqlTokens(sql)
	for position, token := range tokens {
		if token.Type != model.MysqlTokenTypeWord || (token.Upper != "FROM" && token.Upper != "JOIN") {
			continue
		}
		cursor := aliases.readReference(tokens, position+1)
		for hasValueAt(tokens, cursor, ",") {
			cursor = aliases.readReference(tokens, cursor+1)
		}
	}
	return aliases
}

// resolve is the table a plan entry names, or nil when the statement gives that name more than one meaning.
func (aliases mysqlAliases) resolve(planName string) *mysqlTableName {
	if target, found := aliases[planName]; found {
		return target
	}
	return &mysqlTableName{Name: planName}
}
