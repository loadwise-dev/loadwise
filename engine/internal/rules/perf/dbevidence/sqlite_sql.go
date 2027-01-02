package dbevidence

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	sqltext "github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// SQLiteStatement is one statement of a `perf db --engine sqlite` queries file.
type SQLiteStatement struct {
	Text   string `json:"text"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Select bool   `json:"select"`
	// FilteredTable is the lower-cased name of the only, unaliased table a filtered outer SELECT reads.
	FilteredTable string `json:"filteredTable,omitempty"`
}

// SQLiteStatements splits a queries file.
func SQLiteStatements(script string) []SQLiteStatement {
	statements := []SQLiteStatement{}
	for _, statement := range sqltext.SqliteStatements(script) {
		read := SQLiteStatement{Text: statement.Text, Line: statement.Line, Column: statement.Column, Select: statement.Select}
		if read.Select {
			read.FilteredTable = unaliasedFilteredTable(statement.Text)
		}
		statements = append(statements, read)
	}
	return statements
}

func unquoteTableName(token string) string {
	if token != "" && strings.ContainsRune("\"`[", rune(token[0])) {
		token = token[1:]
	}
	if token != "" && strings.ContainsRune("\"`]", rune(token[len(token)-1])) {
		token = token[:len(token)-1]
	}
	return token
}

// A scan is bound only to an unaliased outer table: an alias or CTE can shadow a real one.
func unaliasedFilteredTable(sql string) string {
	outer := []string{}
	depth := 0
	for _, token := range sqltext.SqliteTokens(sql) {
		if token.Trivia != "" {
			continue
		}
		if token.Punctuation == "(" {
			depth++
		}
		if depth == 0 {
			outer = append(outer, jskit.ToLowerCase(token.Text))
		}
		if token.Punctuation == ")" {
			depth--
		}
	}
	selected := slices.Index(outer, "select")
	if selected < 0 {
		return ""
	}
	from := slices.Index(outer[selected+1:], "from")
	if from < 0 {
		return ""
	}
	from += selected + 1
	// An explicit main qualifier bypasses CTE shadowing. Only main is
	// inventoried and sampled by the SQLite plan reader.
	if from+4 < len(outer) && unquoteTableName(outer[from+1]) == "main" && outer[from+2] == "." && outer[from+4] == "where" {
		return unquoteTableName(outer[from+3])
	}
	if from+2 >= len(outer) || outer[from+2] != "where" {
		return ""
	}
	name := unquoteTableName(outer[from+1])
	if slices.ContainsFunc(outer[:selected], func(token string) bool { return unquoteTableName(token) == name }) {
		return ""
	}
	return name
}
