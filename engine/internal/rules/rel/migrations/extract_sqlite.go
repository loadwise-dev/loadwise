package migrations

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// Port of extract-sqlite.ts and sqliteStatementEnd of local-statements.ts.

// optional is a string property that may be undefined.
type optional struct {
	value string
	set   bool
}

func some(value string) optional { return optional{value: value, set: true} }

type sqliteToken struct {
	text   string
	offset int
	name   optional
	word   optional
	// literal is the unquoted text of a string literal.
	literal optional
}

// sqliteFields is what statement() recognized: nil is undefined (the statement stays unparsed).
type sqliteFields func(operation *migrationOperation)

// isIdentifierWord is /^[\p{L}_][\p{L}\p{N}_$]*$/u.
func isIdentifierWord(word string) bool {
	for index, character := range word {
		letter := unicode.IsLetter(character) || character == '_'
		if !letter && (index == 0 || !(unicode.IsNumber(character) || character == '$')) {
			return false
		}
	}
	return word != ""
}

var recognizedPragmas = map[string]bool{"FOREIGN_KEYS": true, "DEFER_FOREIGN_KEYS": true, "FOREIGN_KEY_CHECK": true}

func tokenAt(tokens []sqliteToken, index int) *sqliteToken {
	if index < 0 || index >= len(tokens) {
		return nil
	}
	return &tokens[index]
}

func nameAt(tokens []sqliteToken, index int) optional {
	if token := tokenAt(tokens, index); token != nil {
		return token.name
	}
	return optional{}
}

func textAt(tokens []sqliteToken, index int) (string, bool) {
	if token := tokenAt(tokens, index); token != nil {
		return token.text, true
	}
	return "", false
}

func isText(tokens []sqliteToken, index int, value string) bool {
	text, ok := textAt(tokens, index)
	return ok && text == value
}

func keyword(tokens []sqliteToken, index int, words ...string) bool {
	for offset, word := range words {
		token := tokenAt(tokens, index+offset)
		if token == nil || !token.word.set || token.word.value != word {
			return false
		}
	}
	return true
}

func otherKind(operation *migrationOperation) { operation.Kind = "other" }

func sqlitePragma(tokens []sqliteToken) sqliteFields {
	nameIndex := 1
	if isText(tokens, 2, ".") && nameAt(tokens, 1).value != "" {
		nameIndex = 3
	}
	rawName := nameAt(tokens, nameIndex)
	if rawName.value == "" {
		return nil
	}
	name := jskit.ToUpperCase(rawName.value)
	// Other pragmas, such as journal_mode or user_version, configure the connection or file, not rows.
	if !recognizedPragmas[name] {
		return otherKind
	}
	if name == "FOREIGN_KEY_CHECK" {
		database := someText("main")
		if nameIndex != 1 {
			database = optionalOf(tokens[1].name)
		}
		if len(tokens) == nameIndex+1 {
			return func(operation *migrationOperation) {
				operation.Kind, operation.SqliteForeignKeyCheck = "other", database
			}
		}
		return otherKind
	}
	if name != "FOREIGN_KEYS" || len(tokens) == nameIndex+1 {
		return otherKind
	}
	operator, _ := textAt(tokens, nameIndex+1)
	valueToken := tokenAt(tokens, nameIndex+2)
	value := ""
	if (operator == "=" && len(tokens) == nameIndex+3) ||
		(operator == "(" && isText(tokens, nameIndex+3, ")") && len(tokens) == nameIndex+4) {
		if valueToken != nil {
			switch {
			case valueToken.word.set:
				value = valueToken.word.value
			case valueToken.name.set:
				value = jskit.ToUpperCase(valueToken.name.value)
			case valueToken.literal.set:
				value = jskit.ToUpperCase(valueToken.literal.value)
			}
		}
	}
	state := "unknown"
	switch value {
	case "0", "OFF", "FALSE", "NO":
		state = "disabled"
	case "1", "ON", "TRUE", "YES":
		state = "enabled"
	}
	return func(operation *migrationOperation) {
		operation.Kind, operation.SqliteForeignKeys = "other", someText(state)
	}
}

func optionalOf(value optional) text {
	if value.set {
		return someText(value.value)
	}
	return text{}
}

type sqliteRelation struct {
	table       string
	tableSchema optional
	next        int
}

func relation(tokens []sqliteToken, index int) *sqliteRelation {
	first := nameAt(tokens, index)
	if first.value == "" {
		return nil
	}
	if !isText(tokens, index+1, ".") {
		return &sqliteRelation{table: first.value, next: index + 1}
	}
	if table := nameAt(tokens, index+2); table.value != "" {
		return &sqliteRelation{table: table.value, tableSchema: first, next: index + 3}
	}
	return nil
}

func (r *sqliteRelation) identity() tableIdentity {
	return tableIdentity{Table: someText(r.table), TableSchema: optionalOf(r.tableSchema)}
}

// afterColumns is the index after the parenthesized list at start, or -1.
func afterColumns(tokens []sqliteToken, start int) int {
	if !isText(tokens, start, "(") {
		return -1
	}
	depth := 0
	for index := start; index < len(tokens); index++ {
		if tokens[index].text == "(" {
			depth++
		}
		if tokens[index].text == ")" {
			depth--
			if depth == 0 {
				return index + 1
			}
		}
	}
	return -1
}

func wordOrText(token sqliteToken) string {
	if token.word.set {
		return token.word.value
	}
	return token.text
}

var createTableTail = map[string]bool{
	"STRICT": true, "WITHOUT ROWID": true, "STRICT , WITHOUT ROWID": true, "WITHOUT ROWID , STRICT": true,
}

func sqliteCreate(tokens []sqliteToken, index int, temporary bool) sqliteFields {
	createIfAbsent := keyword(tokens, index, "IF", "NOT", "EXISTS")
	start := index
	if createIfAbsent {
		start += 3
	}
	target := relation(tokens, start)
	if target == nil {
		return nil
	}
	if temporary && target.tableSchema.value != "" && jskit.ToLowerCase(target.tableSchema.value) != "temp" {
		return nil
	}
	end := afterColumns(tokens, target.next)
	if end == -1 || end == target.next+2 {
		return nil
	}
	tail := make([]string, 0, len(tokens)-end)
	for _, token := range tokens[end:] {
		tail = append(tail, wordOrText(token))
	}
	if joined := strings.Join(tail, " "); joined != "" && !createTableTail[joined] {
		return nil
	}
	mayDiscardRows := false
	for position := range tokens {
		if keyword(tokens, position, "ON", "CONFLICT", "IGNORE") || keyword(tokens, position, "ON", "CONFLICT", "REPLACE") {
			mayDiscardRows = true
			break
		}
	}
	return func(operation *migrationOperation) {
		operation.Kind, operation.Table = "create-table", someText(target.table)
		operation.TableSchema = optionalOf(target.tableSchema)
		if temporary {
			operation.TableSchema = someText("temp")
		}
		operation.CreateIfAbsent, operation.SqliteMayDiscardRows = createIfAbsent, mayDiscardRows
	}
}

func sqliteAlter(tokens []sqliteToken) sqliteFields {
	target := relation(tokens, 2)
	if target == nil {
		return nil
	}
	next := target.next
	withIdentity := func(kind string, fill func(operation *migrationOperation)) sqliteFields {
		return func(operation *migrationOperation) {
			identity := target.identity()
			operation.Table, operation.TableSchema, operation.Kind = identity.Table, identity.TableSchema, kind
			fill(operation)
		}
	}
	if keyword(tokens, next, "RENAME", "TO") && next+3 == len(tokens) && nameAt(tokens, next+2).value != "" {
		return withIdentity("rename-table", func(operation *migrationOperation) {
			operation.NewName = someText(tokens[next+2].name.value)
		})
	}
	if keyword(tokens, next, "RENAME", "COLUMN") && keyword(tokens, next+3, "TO") && next+5 == len(tokens) &&
		nameAt(tokens, next+2).value != "" && nameAt(tokens, next+4).value != "" {
		return withIdentity("rename-column", func(operation *migrationOperation) {
			operation.ColumnName, operation.NewName = someText(tokens[next+2].name.value), someText(tokens[next+4].name.value)
		})
	}
	// SQLite also permits omitting COLUMN in DROP and RENAME.
	if keyword(tokens, next, "RENAME") && keyword(tokens, next+2, "TO") && next+4 == len(tokens) &&
		nameAt(tokens, next+1).value != "" && nameAt(tokens, next+3).value != "" {
		return withIdentity("rename-column", func(operation *migrationOperation) {
			operation.ColumnName, operation.NewName = someText(tokens[next+1].name.value), someText(tokens[next+3].name.value)
		})
	}
	if keyword(tokens, next, "DROP") {
		columnIndex := next + 1
		if keyword(tokens, next+1, "COLUMN") {
			columnIndex = next + 2
		}
		if columnIndex+1 == len(tokens) && nameAt(tokens, columnIndex).value != "" {
			return withIdentity("drop-column", func(operation *migrationOperation) {
				operation.ColumnName = someText(tokens[columnIndex].name.value)
			})
		}
	}
	if keyword(tokens, next, "ADD") {
		nameIndex := next + 1
		if keyword(tokens, next+1, "COLUMN") {
			nameIndex = next + 2
		}
		if nameAt(tokens, nameIndex).value != "" {
			return withIdentity("add-column", func(*migrationOperation) {})
		}
	}
	return nil
}

// plainColumns is `name, name, ...` from start up to end, folded for comparison, or nil for anything else.
func plainColumns(tokens []sqliteToken, start int, end int) []string {
	if (end-start)%2 == 0 {
		return nil
	}
	columns := []string{}
	for index := start; index < end; index += 2 {
		name := nameAt(tokens, index)
		if name.value == "" || (index+1 < end && tokens[index+1].text != ",") {
			return nil
		}
		columns = append(columns, foldASCII(name.value))
	}
	seen := map[string]bool{}
	for _, column := range columns {
		seen[column] = true
	}
	if len(columns) == 0 || len(seen) != len(columns) {
		return nil
	}
	return columns
}

func copyFields(target *sqliteRelation, source *sqliteRelation, namesColumns bool) sqliteFields {
	return func(operation *migrationOperation) {
		identity := target.identity()
		copied := source.identity()
		operation.Kind, operation.Table, operation.TableSchema = "data", identity.Table, identity.TableSchema
		operation.SqliteCopyFrom = &copied
		operation.SqliteCopyNamesColumns = namesColumns
	}
}

func dataKind(operation *migrationOperation) { operation.Kind = "data" }

// sqliteNamedCopy is `INSERT INTO new (a, b) SELECT a, b FROM old`, as Prisma and drizzle-kit write table rebuilds.
func sqliteNamedCopy(tokens []sqliteToken, target *sqliteRelation) sqliteFields {
	listEnd := afterColumns(tokens, target.next)
	if listEnd == -1 || !keyword(tokens, listEnd, "SELECT") {
		return nil
	}
	destination := plainColumns(tokens, target.next+1, listEnd-1)
	fromIndex := -1
	for index, token := range tokens {
		if index > listEnd && token.word.set && token.word.value == "FROM" {
			fromIndex = index
			break
		}
	}
	var projection []string
	var source *sqliteRelation
	if fromIndex != -1 {
		projection = plainColumns(tokens, listEnd+1, fromIndex)
		source = relation(tokens, fromIndex+1)
	}
	if destination == nil || projection == nil || source == nil || source.next != len(tokens) {
		return nil
	}
	if strings.Join(destination, "\x00") != strings.Join(projection, "\x00") {
		return nil
	}
	return copyFields(target, source, true)
}

func sqliteCopy(tokens []sqliteToken) sqliteFields {
	if !keyword(tokens, 0, "INSERT", "INTO") {
		return dataKind
	}
	target := relation(tokens, 2)
	if target == nil {
		return dataKind
	}
	selectIndex := target.next
	if isText(tokens, selectIndex, "(") {
		if named := sqliteNamedCopy(tokens, target); named != nil {
			return named
		}
		return dataKind
	}
	if !keyword(tokens, selectIndex, "SELECT") {
		return dataKind
	}
	// A named projection cannot establish that every source column survives the rebuild.
	if !isText(tokens, selectIndex+1, "*") || !keyword(tokens, selectIndex+2, "FROM") {
		return dataKind
	}
	source := relation(tokens, selectIndex+3)
	if source == nil || source.next != len(tokens) {
		return dataKind
	}
	return copyFields(target, source, false)
}

func sqliteIndex(tokens []sqliteToken, index int) sqliteFields {
	start := index
	if keyword(tokens, index, "IF", "NOT", "EXISTS") {
		start += 3
	}
	name := relation(tokens, start)
	if name == nil || !keyword(tokens, name.next, "ON") {
		return nil
	}
	table := relation(tokens, name.next+1)
	if table == nil {
		return nil
	}
	columns := afterColumns(tokens, table.next)
	if columns == -1 {
		return nil
	}
	if columns == len(tokens) || (keyword(tokens, columns, "WHERE") && columns+1 < len(tokens)) {
		return otherKind
	}
	return nil
}

func sqliteSavepointStatement(tokens []sqliteToken) sqliteFields {
	var command string
	if len(tokens) > 0 && tokens[0].word.set {
		command = tokens[0].word.value
	}
	nameIndex := 1
	if command == "ROLLBACK" {
		if keyword(tokens, nameIndex, "TRANSACTION") {
			nameIndex++
		}
		if !keyword(tokens, nameIndex, "TO") {
			return nil
		}
		nameIndex++
	} else if command != "SAVEPOINT" && command != "RELEASE" {
		return nil
	}
	if command != "SAVEPOINT" && keyword(tokens, nameIndex, "SAVEPOINT") {
		nameIndex++
	}
	token := tokenAt(tokens, nameIndex)
	var name optional
	if token != nil {
		name = token.name
		if !name.set {
			name = token.literal
		}
	}
	if !name.set || len(tokens) != nameIndex+1 {
		return nil
	}
	action := "rollback"
	if command == "SAVEPOINT" {
		action = "create"
	} else if command == "RELEASE" {
		action = "release"
	}
	return func(operation *migrationOperation) {
		// Retain the coverage finding until migration rules model operations inside savepoints.
		operation.Kind = "unparsed"
		operation.SavepointAction, operation.SavepointName = someText(action), someText(foldASCII(name.value))
	}
}

var maintenanceCommand = jsre.MustCompile(`^(?:VACUUM|ANALYZE|REINDEX)$`, "")

// sqliteSchemaObject: statements that keep table rows intact: indexes, views and triggers, and database maintenance.
func sqliteSchemaObject(tokens []sqliteToken) sqliteFields {
	temporary := 0
	if keyword(tokens, 1, "TEMP") || keyword(tokens, 1, "TEMPORARY") {
		temporary = 1
	}
	if keyword(tokens, 0, "CREATE") && keyword(tokens, 1+temporary, "VIEW") {
		for _, token := range tokens {
			if token.word.set && token.word.value == "AS" {
				return otherKind
			}
		}
		return nil
	}
	// Trigger bodies may only insert, update, delete or select rows.
	if keyword(tokens, 0, "CREATE") && keyword(tokens, 1+temporary, "TRIGGER") {
		if lastToken := tokens[len(tokens)-1]; lastToken.word.set && lastToken.word.value == "END" {
			return otherKind
		}
		return nil
	}
	for _, objectType := range []string{"INDEX", "VIEW", "TRIGGER"} {
		if !keyword(tokens, 0, "DROP", objectType) {
			continue
		}
		start := 2
		if keyword(tokens, 2, "IF", "EXISTS") {
			start = 4
		}
		if target := relation(tokens, start); target != nil && target.next == len(tokens) {
			return otherKind
		}
		return nil
	}
	first := ""
	if len(tokens) > 0 && tokens[0].word.set {
		first = tokens[0].word.value
	}
	if maintenanceCommand.Test(first) {
		return otherKind
	}
	return nil
}

var (
	sqliteBegin = jsre.MustCompile(`^BEGIN(?: (?:DEFERRED|IMMEDIATE|EXCLUSIVE))?(?: TRANSACTION)?$`, "")
	sqliteEnd   = jsre.MustCompile(`^(?:COMMIT|END|ROLLBACK)(?: TRANSACTION)?$`, "")
)

func sqliteStatement(tokens []sqliteToken) sqliteFields {
	if keyword(tokens, 0, "CREATE", "TABLE") {
		return sqliteCreate(tokens, 2, false)
	}
	if keyword(tokens, 0, "CREATE", "TEMP", "TABLE") || keyword(tokens, 0, "CREATE", "TEMPORARY", "TABLE") {
		return sqliteCreate(tokens, 3, true)
	}
	if keyword(tokens, 0, "DROP", "TABLE") {
		start := 2
		if keyword(tokens, 2, "IF", "EXISTS") {
			start = 4
		}
		target := relation(tokens, start)
		if target == nil || target.next != len(tokens) {
			return nil
		}
		return func(operation *migrationOperation) {
			identity := target.identity()
			operation.Kind, operation.Table, operation.TableSchema = "drop-table", identity.Table, identity.TableSchema
		}
	}
	if keyword(tokens, 0, "ALTER", "TABLE") {
		return sqliteAlter(tokens)
	}
	words := make([]string, len(tokens))
	for index, token := range tokens {
		words[index] = "?"
		if token.word.set {
			words[index] = token.word.value
		}
	}
	joined := strings.Join(words, " ")
	if sqliteBegin.Test(joined) {
		return func(operation *migrationOperation) { operation.Kind = "transaction-begin" }
	}
	if sqliteEnd.Test(joined) {
		rollback := keyword(tokens, 0, "ROLLBACK")
		return func(operation *migrationOperation) {
			operation.Kind, operation.TransactionRollback = "transaction-end", rollback
		}
	}
	if keyword(tokens, 0, "INSERT") {
		return sqliteCopy(tokens)
	}
	// In SQLite a leading WITH can only prefix SELECT, INSERT, UPDATE, DELETE or REPLACE.
	if len(tokens) > 0 && tokens[0].word.set && slices.Contains([]string{"SELECT", "UPDATE", "DELETE", "REPLACE", "WITH"}, tokens[0].word.value) {
		return dataKind
	}
	if keyword(tokens, 0, "PRAGMA") {
		return sqlitePragma(tokens)
	}
	if keyword(tokens, 0, "CREATE", "INDEX") {
		return sqliteIndex(tokens, 2)
	}
	if keyword(tokens, 0, "CREATE", "UNIQUE", "INDEX") {
		return sqliteIndex(tokens, 3)
	}
	if fields := sqliteSchemaObject(tokens); fields != nil {
		return fields
	}
	return sqliteSavepointStatement(tokens)
}

var endWord = jsre.MustCompile(`^end$`, "i")

// sqliteStatementEnd: fed each token of a statement, it reports the `;` that ends it, skipping trigger body semicolons.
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
			at := func(index int) string {
				if index < len(head) {
					return head[index]
				}
				return ""
			}
			trigger = at(0) == "CREATE" && (at(1) == "TRIGGER" || ((at(1) == "TEMP" || at(1) == "TEMPORARY") && at(2) == "TRIGGER"))
		}
		// The trigger's END follows a body semicolon. CASE … END occurs within a body statement.
		closesTrigger = startsBodyStatement && endWord.Test(token)
		startsBodyStatement = false
		return false
	}
}

// unquote is `quoted.slice(1, -1).replaceAll(quote + quote, quote)` for a token whose first and last characters
// are ASCII.
func unquote(quoted string, quote string) string {
	if len(quoted) < 2 {
		return ""
	}
	_, lastWidth := utf8.DecodeLastRuneInString(quoted)
	return strings.ReplaceAll(quoted[1:len(quoted)-lastWidth], quote+quote, quote)
}

func extractSqlite(sqlText string, file string, mapOffset offsetMapper) sqlExtraction {
	source := newSourceText(sqlText)
	operations := []*migrationOperation{}
	tokens := []sqliteToken{}
	invalid := false
	endsStatement := sqliteStatementEnd()
	flush := func(end int) {
		if len(tokens) == 0 {
			return
		}
		start := tokens[0].offset
		statementText := sqlText[start:end]
		operation := createOperation("unparsed", file)
		operation.SQL = someText(statementText)
		operation.Dynamic = containsPlaceholder(operation.SQL)
		operation.place(mapOffset(source.charOffset(start)))
		if !operation.Dynamic && !invalid {
			if fields := sqliteStatement(tokens); fields != nil {
				fields(operation)
			}
		}
		operations = append(operations, operation)
		tokens = []sqliteToken{}
		invalid = false
		endsStatement = sqliteStatementEnd()
	}
	for _, token := range sql.SqliteTokens(sqlText) {
		if token.Trivia != "" {
			continue
		}
		if token.Punctuation != "" && (strings.Contains(`"'`+"`[]", token.Punctuation) || strings.HasPrefix(sqlText[token.Offset:], "/*")) {
			invalid = true
		}
		// Semicolons inside a trigger body do not end the CREATE TRIGGER statement.
		if endsStatement(token.Text) {
			flush(token.Offset)
			continue
		}
		next := sqliteToken{text: token.Text, offset: token.Offset}
		if token.Identifier != "" {
			next.name = some(unquote(token.Identifier, token.Identifier[:1]))
		} else if token.Word != "" && isIdentifierWord(token.Word) {
			next.name = some(token.Word)
		}
		if token.Word != "" {
			next.word = some(jskit.ToUpperCase(token.Word))
		}
		if token.Literal != "" {
			next.literal = some(unquote(token.Literal, "'"))
		}
		tokens = append(tokens, next)
	}
	flush(len(sqlText))
	return sqlExtraction{operations: operations, statementCount: len(operations)}
}
