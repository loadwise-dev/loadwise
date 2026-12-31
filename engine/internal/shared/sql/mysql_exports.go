package sql

import "github.com/loadwise-dev/loadwise/engine/internal/shared/model"

// MysqlScriptStatements splits a script as the database check reads it: unlike ParseMysqlStatements, executable
// comments stay comments, because that check never runs what they hold.
func MysqlScriptStatements(text string) []model.MysqlStatement {
	return parseMysqlStatements(text)
}
