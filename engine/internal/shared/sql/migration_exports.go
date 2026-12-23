package sql

import "github.com/loadwise-dev/loadwise/engine/internal/shared/model"

// The migration extractors of lib/performance/migrations call these module functions directly.

// SplitPostgresStatements is splitStatements of pg-parser.ts, with UTF-8 byte ranges.
func SplitPostgresStatements(text string) []model.StatementRange {
	return splitPostgresScript(text, true)
}

// ParseMysqlStatements is parseMysqlStatements of mysql-tokens.ts, with UTF-8 byte offsets.
func ParseMysqlStatements(text string) []model.MysqlStatement {
	return parseMysqlStatements(mysqlExecutableComments(text))
}

// SqliteToken is a token of sqlite-tokens.ts; an empty capture is an undefined group (no group matches empty text).
type SqliteToken struct {
	Text        string
	Offset      int
	Trivia      string
	Identifier  string
	Literal     string
	Word        string
	Punctuation string
}

// SqliteTokens is sqliteTokens of sqlite-tokens.ts, with UTF-8 byte offsets.
func SqliteTokens(sql string) []SqliteToken {
	tokens := sqliteTokens(sql)
	exported := make([]SqliteToken, len(tokens))
	for index, token := range tokens {
		exported[index] = SqliteToken{
			Text: token.text, Offset: token.offset, Trivia: token.trivia, Identifier: token.identifier,
			Literal: token.literal, Word: token.word, Punctuation: token.punctuation,
		}
	}
	return exported
}
