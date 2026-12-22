package migrations

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// Port of extractSqlServer of sqlserver.ts.

const (
	sqlServerTableName = sql.SQLServerIdentifier + `(?:\s*\.\s*` + sql.SQLServerIdentifier + `){0,2}`
	sqlServerIndexKey  = sql.SQLServerIdentifier + `(?:\s+(?:ASC|DESC))?`
)

var (
	sqlServerCreateTable = jsre.MustCompile(`^CREATE\s+TABLE\s+(`+sqlServerTableName+`)\s*\(`, "iu")
	sqlServerCreateIndex = jsre.MustCompile(
		`^CREATE\s+(?:UNIQUE\s+)?(?:(?:NON)?CLUSTERED\s+)?INDEX\s+(`+sql.SQLServerIdentifier+`)\s+ON\s+(`+sqlServerTableName+
			`)\s*\(\s*`+sqlServerIndexKey+`(?:\s*,\s*`+sqlServerIndexKey+`)*\s*\)(?=\s*(?:$|(?:INCLUDE|WHERE|WITH|ON)\b))`, "iu")
	sqlServerModuleDefinition = jsre.MustCompile(
		`^(?:CREATE(?:\s+OR\s+ALTER)?|ALTER)\s+(?:PROC(?:EDURE)?|FUNCTION|TRIGGER|VIEW)\b`, "i")
	sqlServerQuoted      = jsre.MustCompile(`'(?:[^']|'')*'|"(?:[^"]|"")*"|\[(?:[^\]]|\]\])*\]`, "g")
	sqlServerWithOptions = jsre.MustCompile(`\bWITH\s*\(`, "i")
	sqlServerOptionToken = jsre.MustCompile(`[()]|\bONLINE\s*=\s*ON\b`, "gi")
	sqlServerUse         = jsre.MustCompile(`^USE\b`, "i")
	sqlServerRollback    = jsre.MustCompile(`^ROLLBACK\b`, "i")
)

func isOnlineIndex(suffix string) bool {
	// A filtered predicate or quoted identifier can contain text resembling an option.
	clauses := sqlServerQuoted.ReplaceClosable(suffix, func(*jsre.Match) string { return " " }, jsre.Opener('[', ']', 'x'))
	options := sqlServerWithOptions.Exec(clauses)
	if options == nil {
		return false
	}
	depth := 1
	for _, token := range sqlServerOptionToken.All(clauses[options.End():]) {
		switch token.Groups[0] {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return false
			}
		default:
			if depth == 1 {
				return true
			}
		}
	}
	return false
}

func sqlServerCreationControl(code string) (sql.SQLServerControl, bool) {
	if control, ok := sql.SQLServerStatementControl(code); ok {
		return control, true
	}
	if sqlServerUse.Test(code) {
		return sql.SQLServerControl{Action: "unknown-use"}, true
	}
	if sqlServerRollback.Test(code) {
		return sql.SQLServerControl{Action: "unknown-rollback"}, true
	}
	return sql.SQLServerControl{}, false
}

// sqlServerTable is JSON.stringify(sqlServerNames(name)).
func sqlServerTable(name string) text {
	names := []any{}
	for _, part := range sql.SQLServerNames(name) {
		names = append(names, part)
	}
	return someText(stringify(names))
}

func extractSqlServer(sqlText string, file string, mapOffset offsetMapper) sqlExtraction {
	source := newSourceText(sqlText)
	statements := sql.SQLServerStatements(sqlText)
	operations := []*migrationOperation{}
	// A module definition takes the rest of its batch as its body, which runs later, not during the migration.
	moduleBatch := -1
	for _, statement := range statements {
		if sqlServerModuleDefinition.Test(statement.Code) {
			moduleBatch = statement.Batch
		}
		if statement.Batch == moduleBatch {
			continue
		}
		add := func(kind string) *migrationOperation {
			operation := createOperation(kind, file)
			operation.SQL = someText(statement.Text)
			operation.place(mapOffset(source.charOffset(statement.Offset)))
			operations = append(operations, operation)
			return operation
		}
		code := statement.Code
		if control, ok := sqlServerCreationControl(code); ok {
			add("other").SqlServerControl = &control
			continue
		}
		if strings.Contains(statement.Text, dynamicPlaceholderPrefix) {
			continue
		}
		if table := sqlServerCreateTable.Exec(code); table != nil {
			add("create-table").Table = sqlServerTable(table.Groups[1])
			continue
		}
		index := sqlServerCreateIndex.Exec(code)
		if index == nil {
			continue
		}
		operation := add("create-index")
		operation.Index = someText(index.Groups[1])
		operation.Table = sqlServerTable(index.Groups[2])
		operation.Online = isOnlineIndex(code[index.End():])
	}
	return sqlExtraction{operations: operations, statementCount: len(statements)}
}
