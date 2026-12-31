package sql

// Splits a plain SQLite script for the database check, without treating quoted semicolons or the semicolons inside a
// trigger body as boundaries.

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// ScriptStatement is one statement of a SQLite script.
type ScriptStatement struct {
	Text   string
	Line   int
	Column int
	// Select says the statement's result comes from a SELECT.
	Select bool
}

// sqliteStatementEnd is fed each token of a statement and reports the `;` that ends it.
func sqliteStatementEnd() func(token string) bool {
	head := []string{}
	trigger, startsBodyStatement, closesTrigger := false, false, false
	return func(token string) bool {
		if token == ";" {
			startsBodyStatement = true
			return !trigger || closesTrigger
		}
		if len(head) < 3 {
			head = append(head, jskit.ToUpperCase(token))
			trigger = head[0] == "CREATE" && len(head) > 1 &&
				(head[1] == "TRIGGER" || (head[1] == "TEMP" || head[1] == "TEMPORARY") && len(head) > 2 && head[2] == "TRIGGER")
		}
		// The trigger's END follows a body semicolon. CASE ... END occurs within a body statement.
		closesTrigger = startsBodyStatement && strings.EqualFold(token, "end")
		startsBodyStatement = false
		return false
	}
}

// isSqliteSelect follows a WITH clause to the command that consumes it.
func isSqliteSelect(sql string) bool {
	groups, balanced := sqliteGroups(sql)
	if !balanced || len(groups) == 0 {
		return false
	}
	if !groups[0].is("WITH") {
		return groups[0].is("SELECT")
	}
	for _, item := range groups {
		for _, command := range []string{"SELECT", "INSERT", "UPDATE", "DELETE", "REPLACE", "VALUES", "PRAGMA", "EXPLAIN"} {
			if item.is(command) {
				return command == "SELECT"
			}
		}
	}
	return false
}

// SqliteStatements lists the statements of a script with their 1-based positions.
func SqliteStatements(script string) []ScriptStatement {
	statements := []ScriptStatement{}
	positions := createPositionIndex(script)
	start := -1
	endsStatement := sqliteStatementEnd()
	finish := func(end int) {
		if start != -1 {
			text := jskit.TrimEnd(script[start:end])
			position := positions.fromByteOffset(start)
			statements = append(statements, ScriptStatement{Text: text, Line: position.Line, Column: position.Column, Select: isSqliteSelect(text)})
		}
		start = -1
		endsStatement = sqliteStatementEnd()
	}
	for cursor := 0; cursor < len(script); {
		character, width := utf8.DecodeRuneInString(script[cursor:])
		if jskit.IsWhitespace(character) {
			cursor += width
			continue
		}
		next := statementTokenEnd(script, cursor)
		token := script[cursor:next]
		if token == "/*" {
			cursor = skipBlockComment(script, cursor)
			continue
		}
		if strings.HasPrefix(token, "--") {
			cursor = next
			continue
		}
		if endsStatement(token) {
			finish(cursor)
		} else if start == -1 {
			start = cursor
		}
		cursor = next
	}
	finish(len(script))
	return statements
}
