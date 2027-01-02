package migrations

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// Extraction of SQL Server operations.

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

	sqlServerAlterTable     = jsre.MustCompile(`^ALTER\s+TABLE\s+`+sqlServerTableName+`$`, "iu")
	sqlServerDropFragment   = jsre.MustCompile(`^DROP\s+(?:COLUMN|CONSTRAINT)\b`, "i")
	sqlServerDropTable      = jsre.MustCompile(`^DROP\s+TABLE\b(?:\s+IF\s+EXISTS\b)?`, "i")
	sqlServerDroppedTable   = jsre.MustCompile(`^\s*(#{0,2}`+sqlServerTableName+`)(?![\p{L}\p{Nd}_@$#]|\s*\.)\s*(,)?`, "iu")
	sqlServerTruncate       = jsre.MustCompile(`^TRUNCATE\s+TABLE\s+(`+sqlServerTableName+`)(?![\p{L}\p{Nd}_@$#]|\s*\.)`, "iu")
	sqlServerIntoTable      = jsre.MustCompile(`^\s*(`+sqlServerTableName+`)(?![\p{L}\p{Nd}_@$#]|\s*\.)`, "iu")
	sqlServerAlterTableDrop = jsre.MustCompile(`^ALTER\s+TABLE\s+(`+sqlServerTableName+`)\s+DROP\b`, "iu")
	sqlServerDroppedPart    = jsre.MustCompile(
		`^\s*(?:(COLUMN|CONSTRAINT)\b\s*)?(?:IF\s+EXISTS\s+)?(`+sql.SQLServerIdentifier+`)(?:\s+WITH\s*\([^()]*\))?\s*(,)?`, "iu")
	sqlServerDropDatabase = jsre.MustCompile(
		`^DROP\s+DATABASE\s+(?!SCOPED\s+(?:CONFIGURATION|CREDENTIAL)\b|AUDIT\s+SPECIFICATION\b|ENCRYPTION\s+KEY\b)`, "i")
	// sqlServerRename leaves out the renames of columns, indexes and types, which name their kind.
	sqlServerRename = jsre.MustCompile(
		`^(?:EXEC(?:UTE)?\s+)?(?:\[?(?:sys|dbo)\]?\s*\.\s*)?\[?sp_rename\]?\s+(?:@objname\s*=\s*)?N?'((?:[^']|'')*)'\s*,\s*`+
			`(?:@newname\s*=\s*)?N?'((?:[^']|'')*)'(?!\s*,\s*(?:@objtype\s*=\s*)?N?'(?!OBJECT'))`, "i")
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
	rejoinAlterTableDrops(sqlText, statements)
	operations := []*migrationOperation{}
	// A module definition takes the rest of its batch as its body, which runs later, not during the migration.
	moduleBatch := -1
	conditionalBatch := -1
	branches, flow := 0, 0
	for _, statement := range statements {
		if sqlServerModuleDefinition.Test(statement.Code) {
			moduleBatch = statement.Batch
		}
		if statement.Batch == moduleBatch {
			continue
		}
		addAt := func(kind string, text string, offset int) *migrationOperation {
			operation := createOperation(kind, file)
			operation.SQL = someText(text)
			operation.place(mapOffset(source.charOffset(offset)))
			operations = append(operations, operation)
			return operation
		}
		add := func(kind string) *migrationOperation { return addAt(kind, statement.Text, statement.Offset) }
		code := statement.Code
		if control, ok := sqlServerCreationControl(code); ok {
			if strings.HasPrefix(control.Action, "branch-") {
				flow++
			}
			operation := add("other")
			operation.SqlServerControl, operation.sqlServerFlow = &control, flow
			continue
		}
		if changesFlow, startsBlock := sqlServerFlow(statement.Text); changesFlow {
			flow++
			if startsBlock {
				conditionalBatch = statement.Batch
			}
		}
		if strings.Contains(statement.Text, dynamicPlaceholderPrefix) {
			continue
		}
		kind, describe := sqlServerCreate(code)
		startsWithCreate := describe != nil
		if startsWithCreate {
			describe(add(kind))
		}
		for _, nested := range nestedSqlServerStatements(statement.Text) {
			if startsWithCreate && nested.offset == 0 {
				continue
			}
			addNested := func(kind string) *migrationOperation {
				operation := addAt(kind, nested.text, statement.Offset+nested.offset)
				// An IF block can span several semicolon-separated statements.
				// Do not transfer creation evidence across an uncertain rename.
				if nested.conditional || (kind == "rename-table" && statement.Batch == conditionalBatch) {
					operation.sqlServerBranch = branches + nested.branch
				}
				return operation
			}
			if kind, describe := sqlServerCreate(nested.code); describe != nil {
				describe(addNested(kind))
				continue
			}
			if nested.into != "" {
				addNested("create-table").Table = sqlServerTable(nested.into)
				continue
			}
			for _, change := range sqlServerChanges(nested.code) {
				operation := addNested(change.kind)
				operation.Table, operation.ColumnName, operation.NewName = change.table, change.column, change.newName
			}
		}
		branches += len(statement.Text)
	}
	return sqlExtraction{operations: operations, statementCount: len(statements)}
}

// sqlServerCreate recognizes a table or rowstore index creation; describe is nil for anything else.
func sqlServerCreate(code string) (kind string, describe func(operation *migrationOperation)) {
	if table := sqlServerCreateTable.Exec(code); table != nil {
		return "create-table", func(operation *migrationOperation) { operation.Table = sqlServerTable(table.Groups[1]) }
	}
	if index := sqlServerCreateIndex.Exec(code); index != nil {
		return "create-index", func(operation *migrationOperation) {
			operation.Index = someText(index.Groups[1])
			operation.Table = sqlServerTable(index.Groups[2])
			operation.Online = isOnlineIndex(code[index.End():])
		}
	}
	return "", nil
}

// rejoinAlterTableDrops repairs `CREATE TABLE a (...) ALTER TABLE b DROP COLUMN c`, which the splitter cuts at DROP.
func rejoinAlterTableDrops(sqlText string, statements []sql.SQLServerStatement) {
	for index := 1; index < len(statements); index++ {
		statement, previous := &statements[index], statements[index-1]
		if statement.Batch != previous.Batch || !sqlServerDropFragment.Test(statement.Code) {
			continue
		}
		nested := nestedSqlServerStatements(previous.Text)
		if len(nested) == 0 || !sqlServerAlterTable.Test(nested[len(nested)-1].code) {
			continue
		}
		alter := nested[len(nested)-1]
		end := statement.Offset + len(statement.Text)
		statement.Offset = previous.Offset + alter.offset
		statement.Text = sqlText[statement.Offset:end]
		statement.Code = alter.code + " " + statement.Code
	}
}

// sqlServerChange is a drop, a TRUNCATE, or a rename through sp_rename.
type sqlServerChange struct {
	kind                   string
	table, column, newName text
}

func sqlServerChanges(code string) []sqlServerChange {
	if sqlServerDropDatabase.Test(code) {
		return []sqlServerChange{{kind: "drop-database"}}
	}
	if renamed := sqlServerRename.Exec(code); renamed != nil {
		return []sqlServerChange{{
			kind: "rename-table", table: sqlServerTable(renamed.Groups[1]), newName: someText(strings.ReplaceAll(renamed.Groups[2], "''", "'")),
		}}
	}
	// The name of a temporary table starts with #, which this pattern refuses unless it is quoted.
	if truncated := sqlServerTruncate.Exec(code); truncated != nil && !strings.HasPrefix(strings.TrimLeft(truncated.Groups[1], `["`), "#") {
		return []sqlServerChange{{kind: "truncate", table: sqlServerTable(truncated.Groups[1])}}
	}
	var changes []sqlServerChange
	if head := sqlServerDropTable.Exec(code); head != nil {
		for _, item := range sqlServerList(sqlServerDroppedTable, code[head.End():]) {
			// A name that starts with # is a temporary table.
			if !strings.HasPrefix(strings.TrimLeft(item.Groups[1], `["`), "#") {
				changes = append(changes, sqlServerChange{kind: "drop-table", table: sqlServerTable(item.Groups[1])})
			}
		}
	}
	if head := sqlServerAlterTableDrop.Exec(code); head != nil {
		// COLUMN also applies to the names after it; a name without a keyword is a constraint.
		isColumn := false
		for _, item := range sqlServerList(sqlServerDroppedPart, code[head.End():]) {
			if keyword := item.Groups[1]; keyword != "" {
				isColumn = strings.EqualFold(keyword, "COLUMN")
			}
			if isColumn {
				column := someText(sql.SQLServerNames(item.Groups[2])[0])
				changes = append(changes, sqlServerChange{kind: "drop-column", table: sqlServerTable(head.Groups[1]), column: column})
			}
		}
	}
	return changes
}

// sqlServerList reads the comma-separated items a text starts with; the last group of the pattern is the comma.
func sqlServerList(item *jsre.Regexp, text string) []*jsre.Match {
	var items []*jsre.Match
	input := jsre.NewInput(text)
	for position := 0; ; {
		match := item.ExecTail(input, position)
		if match == nil {
			return items
		}
		items = append(items, match)
		if match.Groups[len(match.Groups)-1] == "" {
			return items
		}
		position += match.End()
	}
}

type nestedSqlServerStatement struct {
	text   string
	code   string
	offset int
	// conditional says an IF, ELSE or WHILE decides whether the statement runs; branch tells the paths of one IF apart
	// and is positive.
	conditional bool
	branch      int
	// into is the table that `SELECT ... INTO` creates.
	into string
}

// sqlServerToken is a comment, a quoted run, a parenthesis or a word; the text between tokens does not matter here. An
// unclosed quote runs to the end.
var sqlServerToken = regexp.MustCompile(`--[^\r\n]*|/\*|'[^']*(?:'|$)|"[^"]*(?:"|$)|\[(?:[^\]]|\]\])*(?:\]|$)|[()]|[\p{L}_@#$][\p{L}\p{Nd}_@#$]*`)

var sqlServerIfExistsName = regexp.MustCompile(`(?i)^\s+EXISTS\s*[^\s(]`)

var sqlServerStatementWords = map[string]bool{
	"ALTER": true, "BEGIN": true, "COMMIT": true, "CREATE": true, "DECLARE": true, "DELETE": true, "DROP": true,
	"ELSE": true, "END": true, "EXEC": true, "EXECUTE": true, "IF": true, "INSERT": true, "MERGE": true, "PRINT": true,
	"RAISERROR": true, "RETURN": true, "ROLLBACK": true, "SAVE": true, "SELECT": true, "SET": true, "THROW": true,
	"TRUNCATE": true, "UPDATE": true, "USE": true, "WHILE": true,
}

// sqlServerCommentLength is the length of the block comment a text starts with. T-SQL block comments nest.
func sqlServerCommentLength(text string) int {
	depth := 0
	for index := 0; index+1 < len(text); index++ {
		switch text[index : index+2] {
		case "/*":
			depth++
			index++
		case "*/":
			depth--
			index++
			if depth == 0 {
				return index + 1
			}
		}
	}
	return len(text)
}

var sqlServerFlowWords = map[string]bool{
	"COMMIT": true, "ELSE": true, "GOTO": true, "IF": true, "RETURN": true, "ROLLBACK": true, "WHILE": true,
}

// A single-statement IF ends at the semicolon. Only a block can make a later
// statement in the batch conditional on the same IF.
func sqlServerFlow(text string) (changesFlow, startsBlock bool) {
	for cursor := 0; cursor < len(text); {
		match := sqlServerToken.FindStringIndex(text[cursor:])
		if match == nil {
			break
		}
		position, end := cursor+match[0], cursor+match[1]
		cursor = end
		word := strings.ToUpper(text[position:end])
		if word == "/*" {
			cursor = position + sqlServerCommentLength(text[position:])
		} else if changesFlow && word == "BEGIN" {
			return true, true
		} else if sqlServerFlowWords[word] && !(word == "IF" && sqlServerIfExistsName.MatchString(text[end:])) {
			changesFlow = true
		}
	}
	return changesFlow, false
}

// nestedSqlServerStatements finds the CREATE, ALTER, DROP, TRUNCATE, EXEC and SELECT statements in a statement's text: T-SQL needs no
// semicolon after `ALTER TABLE t ADD c int`, and an idempotent script puts the change under `IF NOT EXISTS (...)`.
func nestedSqlServerStatements(text string) []nestedSqlServerStatement {
	var found []nestedSqlServerStatement
	// The text itself is the first one: `sp_rename 'a', 'b'` can start a batch without EXEC.
	start, depth, elseBranches := 0, 0, 0
	conditional := false
	isSelect, intoEnd := false, -1
	codeUpTo := func(end int) string {
		if parts := sql.SQLServerStatements(text[start:end]); len(parts) > 0 {
			return parts[0].Code
		}
		return ""
	}
	finish := func(end int) {
		code := ""
		if start != -1 {
			code = codeUpTo(end)
		}
		if code != "" {
			nested := nestedSqlServerStatement{
				text: strings.TrimSpace(text[start:end]), code: code, offset: start, conditional: conditional, branch: elseBranches + 1,
			}
			if intoEnd != -1 {
				if created := sqlServerIntoTable.Exec(text[intoEnd:end]); created != nil {
					nested.into = created.Groups[1]
				}
			}
			found = append(found, nested)
		}
		start, isSelect, intoEnd = -1, false, -1
	}
	for cursor := 0; cursor < len(text); {
		match := sqlServerToken.FindStringIndex(text[cursor:])
		if match == nil {
			break
		}
		position, end := cursor+match[0], cursor+match[1]
		token := text[position:end]
		cursor = end
		switch {
		case token == "/*":
			cursor = position + sqlServerCommentLength(text[position:])
		case token == "(":
			depth++
		case token == ")":
			depth--
		case depth == 0:
			word := strings.ToUpper(token)
			if word == "INTO" && isSelect && intoEnd == -1 {
				intoEnd = end
			}
			if !sqlServerStatementWords[word] {
				continue
			}
			if word == "DROP" && start != -1 && sqlServerAlterTable.Test(codeUpTo(position)) {
				continue
			}
			// `DROP TABLE IF EXISTS t` goes on; `IF EXISTS (SELECT ...)` starts a statement.
			if word == "IF" && sqlServerIfExistsName.MatchString(text[end:]) {
				continue
			}
			finish(position)
			switch word {
			case "ALTER", "CREATE", "DROP", "EXEC", "EXECUTE", "SELECT", "TRUNCATE":
				start = position
				isSelect = word == "SELECT"
			case "IF", "WHILE":
				conditional = true
			case "ELSE":
				conditional = true
				elseBranches++
			}
		}
	}
	finish(len(text))
	return found
}
