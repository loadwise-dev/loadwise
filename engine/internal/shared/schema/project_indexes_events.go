// Reads index, table and column events out of migration text for project-indexes.
package schema

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// migrationEvent is the MigrationEvent of the TypeScript. Offsets inside the package are byte offsets into the
// comment-free text; migrationEvents converts `at` to the UTF-16 offset JavaScript reports before it returns.
type migrationEvent struct {
	// An in-memory test or an exported dialect variant can own just part of a file.
	historyOwner *string
	createTable  bool
	// at is the character offset of the statement in the migration text.
	at int
	// create is nil when undefined.
	create              *model.IndexCreation
	concurrentIfMissing bool
	guardedReplacement  string
	// drop is nil when undefined; an entry "" stands for an undefined name.
	drop []string
	// ALTER TABLE drops a named constraint or key on that table alone.
	dropOnTable string
	dropPrimary string
	postgres    bool
	change      *constraintChange
	// dropTables is nil when undefined.
	dropTables []string
	// rename is nil when undefined.
	rename *migrationRename
	// dropColumns is nil when undefined.
	dropColumns *migrationDropColumns
	// opaque is "" when undefined: a table changed through a builder whose index options are not read.
	opaque string
}

type migrationRename struct {
	possibleNames map[string]bool
	from          string
	to            string
	table         string
	index         bool
}

type migrationDropColumns struct {
	table   string
	columns []string
}

type namedIndexParts struct {
	name     string
	spelling string
}

type textRange struct {
	start int
	end   int
}

// backtickPattern spells the pattern's backticks, which a Go raw string cannot hold, as the ¤ placeholder.
func backtickPattern(source string) string {
	return strings.ReplaceAll(source, "¤", "`")
}

// group is match[number] with "" for an unmatched group; every group read this way matches at least one character.
func group(match *jsre.Match, number int) string {
	text, _ := match.Group(number)
	return text
}

// sliceBytes is text.slice(start, end) for byte offsets that stand for ASCII-delimited positions.
func sliceBytes(text string, start int, end int) string {
	if start >= end {
		return ""
	}
	return text[start:min(end, len(text))]
}

func unquote(identifier string) string {
	trimmed := jskit.Trim(identifier)
	// `^[`"[]|[`"\]]$` replaced globally: one leading quote or bracket, then one trailing quote or bracket.
	if trimmed == "" {
		return trimmed
	}
	if strings.IndexByte("`\"[", trimmed[0]) >= 0 {
		trimmed = trimmed[1:]
		if trimmed == "" {
			return trimmed
		}
	}
	if strings.IndexByte("`\"]", trimmed[len(trimmed)-1]) >= 0 {
		trimmed = trimmed[:len(trimmed)-1]
	}
	return trimmed
}

// TableSpelling is tableSpelling: the table's own name as written, without its schema and quotes.
func TableSpelling(name string) string {
	lastPart := name
	if dot := strings.LastIndex(name, "."); dot >= 0 {
		lastPart = name[dot+1:]
	}
	return unquote(lastPart)
}

// TableKey is tableKey.
func TableKey(name string) string {
	return jskit.ToLowerCase(TableSpelling(name))
}

// The name the database stores: PostgreSQL folds an unquoted identifier to lower case and keeps a
// quoted one as written. MySQL compares index and column names case-insensitively, so the same
// spelling works there.
func identifierSpelling(identifier string) string {
	lastPart := identifier
	if dot := strings.LastIndex(identifier, "."); dot >= 0 {
		lastPart = identifier[dot+1:]
	}
	lastPart = jskit.Trim(lastPart)
	if lastPart != "" && strings.IndexByte("`\"[", lastPart[0]) >= 0 {
		return unquote(lastPart)
	}
	return jskit.ToLowerCase(lastPart)
}

func closingParenthesis(text string, open int) int {
	depth := 0
	for index := open; index < len(text); index++ {
		if text[index] == '(' {
			depth++
		} else if text[index] == ')' {
			depth--
			if depth == 0 {
				return index
			}
		}
	}
	return -1
}

// Splits on commas outside parentheses, brackets and braces, so it also splits a call's argument
// list.
func splitTopLevel(text string) []string {
	parts := []string{}
	depth := 0
	start := 0
	for index := 0; index < len(text); index++ {
		character := text[index]
		if strings.IndexByte("([{", character) >= 0 {
			depth++
		} else if strings.IndexByte(")]}", character) >= 0 {
			depth--
		} else if character == ',' && depth == 0 {
			parts = append(parts, jskit.Trim(text[start:index]))
			start = index + 1
		}
	}
	parts = append(parts, jskit.Trim(text[start:]))
	nonEmpty := []string{}
	for _, part := range parts {
		if part != "" {
			nonEmpty = append(nonEmpty, part)
		}
	}
	return nonEmpty
}

// commaIndex answers splitTopLevel for any slice of one text without reading the slice.
type commaIndex struct {
	text string
	// depth[offset] is the bracket depth before the byte at offset.
	depth []int
	// commas holds the offsets of the commas at each depth, in order.
	commas map[int][]int
	// keywords holds where UNIQUE and PRIMARY start, in order, and keywordEnds where each ends.
	keywords, keywordEnds []int
}

func indexCommas(text string) *commaIndex {
	index := &commaIndex{text: text, depth: make([]int, len(text)+1), commas: map[int][]int{}}
	depth := 0
	for offset := 0; offset < len(text); offset++ {
		index.depth[offset] = depth
		index.noteKeyword(offset)
		switch text[offset] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			index.commas[depth] = append(index.commas[depth], offset)
		}
	}
	index.depth[len(text)] = depth
	return index
}

// noteKeyword records UNIQUE or PRIMARY starting at the offset. columnConstraintKey spells them in ASCII letters.
func (index *commaIndex) noteKeyword(offset int) {
	for _, keyword := range []string{"unique", "primary"} {
		if end := offset + len(keyword); end <= len(index.text) && strings.EqualFold(index.text[offset:end], keyword) {
			index.keywords = append(index.keywords, offset)
			index.keywordEnds = append(index.keywordEnds, end)
		}
	}
}

func (index *commaIndex) holdsKeyword(start int, end int) bool {
	first, _ := slices.BinarySearch(index.keywords, start)
	return first < len(index.keywords) && index.keywordEnds[first] <= end
}

// split is splitTopLevel(text[start:end]), and those of its parts that name UNIQUE or PRIMARY.
func (index *commaIndex) split(start int, end int) (parts []string, named []string) {
	parts = []string{}
	add := func(from int, to int) {
		part := jskit.Trim(index.text[from:to])
		if part == "" {
			return
		}
		parts = append(parts, part)
		if index.holdsKeyword(from, to) {
			named = append(named, part)
		}
	}
	commas := index.commas[index.depth[start]]
	first, _ := slices.BinarySearch(commas, start)
	for _, comma := range commas[first:] {
		if comma >= end {
			break
		}
		add(start, comma)
		start = comma + 1
	}
	add(start, end)
	return parts, named
}

// Every pattern of this file goes through jsre: the TypeScript patterns use \s, \w, \b and `.`.
var (
	expressionColumnName   = jsre.MustCompile(backtickPattern(`[¤"]?([A-Za-z_]\w*)[¤"]?`), "g")
	leadingParenthesisTest = jsre.MustCompile(`^\s*\(`, "")
	whitespaceRun          = jsre.MustCompile(`\s+`, "")
	collateWord            = jsre.MustCompile(`^collate$`, "i")
	nonOpclassWord         = jsre.MustCompile(`^(?:asc|desc|nulls|first|last|collate)$`, "i")
	orderingWord           = jsre.MustCompile(`^(?:desc|nulls|first|last)$`, "i")
)

// `"col" text_pattern_ops DESC` -> { column, opclass }; anything with parentheses is an expression.
func readKey(item string) model.ParsedKey {
	if strings.Contains(item, "(") {
		columns := []string{}
		input := jsre.NewInput(item)
		for _, match := range expressionColumnName.All(item) {
			if leadingParenthesisTest.ExecTail(input, match.End()) != nil {
				continue
			}
			columns = append(columns, jskit.ToLowerCase(group(match, 1)))
		}
		return model.ParsedKey{Expression: item, Columns: columns}
	}
	words := whitespaceRun.Split(item)
	name := words[0]
	rest := words[1:]
	collationAt := -1
	for index, word := range rest {
		if collateWord.Test(word) {
			collationAt = index
			break
		}
	}
	collation := []string{}
	if collationAt != -1 {
		collationEnd := min(collationAt+2, len(rest))
		collation = append(collation, rest[collationAt:collationEnd]...)
		rest = append(append([]string{}, rest[:collationAt]...), rest[collationEnd:]...)
	}
	opclass := ""
	for _, word := range rest {
		if !nonOpclassWord.Test(word) {
			opclass = jskit.ToLowerCase(word)
			break
		}
	}
	// Order and collation do not change coverage, but they decide whether one index can stand in for
	// another.
	orderingWords := []string{}
	if len(collation) > 1 {
		orderingWords = append(orderingWords, collation[1:]...)
	}
	for _, word := range rest {
		if orderingWord.Test(word) {
			orderingWords = append(orderingWords, jskit.ToLowerCase(word))
		}
	}
	return model.ParsedKey{
		Column:   jskit.ToLowerCase(unquote(name)),
		Spelling: identifierSpelling(name),
		Opclass:  opclass,
		Ordering: strings.Join(orderingWords, " "),
	}
}

// projectIndexesEventsIndexName returns the name of an index from an identifier.
func projectIndexesEventsIndexName(identifier string) string {
	if identifier == "" {
		return ""
	}
	return TableKey(identifier)
}

// An index's lower-case `name`, which drops match, and its `spelling` in the database, which
// messages show.
func namedIndex(identifier string) namedIndexParts {
	if identifier == "" {
		return namedIndexParts{}
	}
	return namedIndexParts{name: projectIndexesEventsIndexName(identifier), spelling: identifierSpelling(identifier)}
}

var (
	concurrentIfMissing = jsre.MustCompile(`\bCONCURRENTLY\s+IF\s+NOT\s+EXISTS\b`, "i")
	createIndexPattern  = jsre.MustCompile(backtickPattern(
		`CREATE\s+(UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?(?:([¤"\w.]+)\s+)?ON\s+(?:ONLY\s+)?([¤"\w.]+)\s*(?:USING\s+(\w+)\s*)?\(`), "gi")
	// Only the statement's head: `alterTableStatements` finds where its clauses end.
	alterTablePattern = jsre.MustCompile(backtickPattern(`ALTER\s+TABLE\s+(?:ONLY\s+)?(?:IF\s+EXISTS\s+)?([¤"\w.]+)\s+`), "gi")
	addColumnPattern  = jsre.MustCompile(`^ADD\s+(?:COLUMN\s+)?(?:IF\s+NOT\s+EXISTS\s+)?(\S[\s\S]*)$`, "i")
	// An `ADD` that adds a key rather than a column; those are read by the constraint patterns.
	keyDefinition       = jsre.MustCompile(`^(?:UNIQUE|PRIMARY|INDEX|KEY|FULLTEXT|SPATIAL|EXCLUDE)\b`, "i")
	builderTablePattern = jsre.MustCompile(backtickPattern(
		`\b(?:createTable|alterTable|addConstraint|table|new\s+Table)\s*\(\s*(?:\{\s*name\s*:\s*)?['"¤]([\w.]+)['"¤]`), "g")
	indexingBuilderOption = jsre.MustCompile(
		`\b(?:unique|isUnique|indices|uniques|fulltext|addConstraint|createUniqueConstraint)\b|\.(?:index|primary)\s*\(`, "i")
	alterConstraintPattern = jsre.MustCompile(backtickPattern(
		`ALTER\s+TABLE\s+(?:ONLY\s+)?(?:IF\s+EXISTS\s+)?([¤"\w.]+)\s+ADD\s+(?:CONSTRAINT\s+(?!FOREIGN\s+KEY\b)([¤"\w]+)\s+)?(UNIQUE(?:\s+(?:KEY|INDEX))?|PRIMARY\s+KEY|INDEX|KEY)\b\s*(?:([¤"\w]+)\s*)?\(`), "gi")
	createTablePattern = jsre.MustCompile(backtickPattern(
		`CREATE\s+(?:(?:GLOBAL|LOCAL)\s+)?(?:TEMP(?:ORARY)?\s+|UNLOGGED\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([¤"\w.]+)\s*\(`), "gi")
	// A table-level `[CONSTRAINT name] UNIQUE [KEY|INDEX] [name] (...)` or `PRIMARY KEY (...)` inside
	// CREATE TABLE.
	tableConstraintPattern = jsre.MustCompile(backtickPattern(
		`^(?:CONSTRAINT\s+(?!FOREIGN\s+KEY\b)([¤"\w]+)\s+)?(UNIQUE(?:\s+(?:KEY|INDEX))?|PRIMARY\s+KEY|INDEX|KEY)\b\s*(?:([¤"\w]+)\s*)?\(`), "i")
	// Definitions inside CREATE TABLE that are not columns.
	nonColumnDefinition = jsre.MustCompile(`^(?:CONSTRAINT|CHECK|FOREIGN|EXCLUDE|LIKE|INDEX|KEY|FULLTEXT|SPATIAL|PERIOD)\b`, "i")
	// Sequelize `addIndex`, n8n's migration DSL and TypeORM's `queryRunner.createIndex` share this call
	// shape.
	addIndexPattern    = jsre.MustCompile(backtickPattern(`\b(?:addIndex|createIndex)\(\s*['"¤]([\w.]+)['"¤]\s*,`), "g")
	removeIndexPattern = jsre.MustCompile(backtickPattern(`\b(?:removeIndex|dropIndex)\(\s*['"¤]([\w.]+)['"¤]\s*,`), "g")
	// n8n's `createTable('name')...withIndexOn(...)` chain; a chain ends at the statement's semicolon.
	createTableChainPattern = jsre.MustCompile(backtickPattern(`\bcreateTable\(\s*['"¤]([\w.]+)['"¤]\s*\)`), "g")
	chainIndexPattern       = jsre.MustCompile(`\.(withIndexOn|withUniqueConstraintOn)\(`, "g")
	// `DROP INDEX "${name}"`: the name comes from a variable, typically a loop over a list of names in
	// the file.
	dynamicDropIndexPattern = jsre.MustCompile(backtickPattern(`DROP\s+INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+EXISTS\s+)?[¤"]?\$\{`), "gi")
	// `DROP INDEX [CONCURRENTLY] [IF EXISTS] a, b`; MySQL's trailing `ON table` is not part of the name
	// list.
	dropIndexPattern = jsre.MustCompile(backtickPattern(
		`DROP\s+INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+EXISTS\s+)?([¤"\w.]+(?:\s*,\s*[¤"\w.]+)*)`), "gi")
	dropConstraintPattern = jsre.MustCompile(backtickPattern(
		`ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?([¤"\w.]+)\s+DROP\s+(CONSTRAINT|KEY)\s+(?:IF\s+EXISTS\s+)?([¤"\w]+)`), "gi")
	// Dropping a table or materialized view takes its indexes with it, even if
	// the same migration recreates the relation under the same name.
	dropTablePattern = jsre.MustCompile(backtickPattern(
		`DROP\s+(?:TABLE|MATERIALIZED\s+VIEW)\s+(?:IF\s+EXISTS\s+)?([¤"\w.]+(?:\s*,\s*[¤"\w.]+)*)`), "gi")
	quotedViewDrop       = jsre.MustCompile(`DROP\s+MATERIALIZED\s+VIEW\s`, "i")
	dropTableCallPattern = jsre.MustCompile(backtickPattern(`\b(?:dropTable|dropTableIfExists)\(\s*['"¤]([\w.]+)['"¤]`), "g")
	// knex, Sequelize and TypeORM `renameTable('old', 'new')`.
	renameTableCallPattern = jsre.MustCompile(backtickPattern(`\brenameTable\(\s*['"¤]([\w.]+)['"¤]\s*,\s*['"¤]([\w.]+)['"¤]`), "g")
	renameTablePattern     = jsre.MustCompile(backtickPattern(
		`ALTER\s+TABLE\s+(?:ONLY\s+)?(?:IF\s+EXISTS\s+)?([¤"\w.]+)\s+RENAME\s+(?:TO|AS)\s+([¤"\w.]+)`), "gi")
	renameColumnOrConstraintPattern = jsre.MustCompile(backtickPattern(
		`ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?([¤"\w.]+)\s+RENAME\s+(COLUMN|CONSTRAINT)\s+([¤"\w]+)\s+TO\s+([¤"\w]+)`), "gi")
	renameIndexPattern = jsre.MustCompile(backtickPattern(
		`ALTER\s+INDEX\s+(?:IF\s+EXISTS\s+)?([¤"\w.]+)\s+RENAME\s+TO\s+([¤"\w]+)`), "gi")
	// MySQL `RENAME TABLE a TO b, c TO d`; each pair is read on its own.
	renameTableStatementPattern = jsre.MustCompile(`\bRENAME\s+TABLE\s+([^;]+)`, "gi")
	renamePairPattern           = jsre.MustCompile(backtickPattern(`^([¤"\w.]+)\s+TO\s+([¤"\w.]+)`), "i")
	dropPrimaryClausePattern    = jsre.MustCompile(`^DROP\s+PRIMARY\s+KEY$`, "i")
	// `DROP [COLUMN] [IF EXISTS] c` inside ALTER TABLE; without COLUMN, the other `DROP <object>` forms
	// are not columns.
	dropColumnClausePattern = jsre.MustCompile(backtickPattern(
		`^DROP\s+(?:COLUMN\s+(?:IF\s+EXISTS\s+)?|(?!(?:CONSTRAINT|KEY|INDEX|PRIMARY|FOREIGN|CHECK|IF)\b))([¤"\w]+)`), "i")
	// knex `dropColumn('a')` / `dropColumns('a', 'b')` inside a table builder's callback.
	dropColumnCallPattern = jsre.MustCompile(`\bdropColumns?\(([^)]*)\)`, "g")
	// TypeORM `queryRunner.dropColumn('t', 'c' | new TableColumn({ name: 'c' }))` and `dropColumns('t',
	// [...])`; the receiver is required because knex's `dropColumns('a', 'b')` names columns only.
	queryRunnerDropColumnPattern = jsre.MustCompile(backtickPattern(`\bqueryRunner\s*\.\s*dropColumns?\(\s*['"¤]([\w.]+)['"¤]\s*,`), "g")
	columnNameOption             = jsre.MustCompile(backtickPattern(`\bname\s*:\s*['"¤](\w+)['"¤]`), "g")
	// The start of a code migration's step: `down(`, `async down(`, `down: async (`, `down: db =>` or
	// `exports.down = function`.
	rollbackStart = jsre.MustCompile(`\bdown\s*(?:\(|[:=]\s*(?:async\b|function\b|\(|\w+\s*=>))`, "")
	forwardStart  = jsre.MustCompile(`\bup\s*(?:\(|[:=]\s*(?:async\b|function\b|\(|\w+\s*=>))`, "")

	// Patterns the TypeScript writes inline.
	gooseRollbackDirective = jsre.MustCompile(`^--[ \t]*(?:\+goose[ \t]+down|migrate:down)\b`, "i")
	quotedIdentifierLike   = jsre.MustCompile(`['"](\w+)['"]`, "g")
	quotedWord             = jsre.MustCompile(backtickPattern(`['"¤](\w+)['"¤]`), "g")
	quotedWholeWord        = jsre.MustCompile(backtickPattern(`^['"¤](\w+)['"¤]$`), "")
	explicitIndexName      = jsre.MustCompile(backtickPattern(`\bname\s*:\s*['"¤](\w+)['"¤]`), "")
	customIndexName        = jsre.MustCompile(backtickPattern(`\bcustomIndexName\s*:\s*['"¤](\w+)['"¤]`), "")
	includeTail            = jsre.MustCompile(`^\s*INCLUDE\s*\(`, "i")
	partialTail            = jsre.MustCompile(`^\s*(?:INCLUDE\s*\([^)]*\)\s*)?(?:WITH\s*\([^)]*\)\s*)?WHERE\b`, "i")
	uniqueOrPrimary        = jsre.MustCompile(`UNIQUE|PRIMARY`, "i")
	constraintKind         = jsre.MustCompile(`^(?:UNIQUE|PRIMARY\s+KEY)$`, "i")
	primaryKind            = jsre.MustCompile(`PRIMARY`, "i")
	keyOrIndexKind         = jsre.MustCompile(`^(?:KEY|INDEX)$`, "i")
	typeParameters         = jsre.MustCompile(`^\s*(?:\d+\s*(?:,|$)|')`, "")
	columnDefinition       = jsre.MustCompile(backtickPattern(`^([¤"]?)(\w+)\1\s`), "")
	singleQuotedString     = jsre.MustCompile(`'(?:[^']|'')*'`, "g")
	innermostParens        = jsre.MustCompile(`\([^()]*\)`, "g")
	columnConstraintKey    = jsre.MustCompile(backtickPattern(`(?:\bCONSTRAINT\s+([¤"\w]+)\s+)?\b(UNIQUE|PRIMARY\s+KEY)\b`), "i")
	inlineKeyOrIndex       = jsre.MustCompile(`^(?:INDEX|KEY)\b`, "i")
	specialIndexOption     = jsre.MustCompile(`\bwhere\b|\busing\b|\boperator\b|fulltext`, "i")
	uniqueTrueOption       = jsre.MustCompile(`unique\s*:\s*true`, "i")
)

// The character range of a code migration's `down` step. It undoes the migration and never runs on
// a migrated database, so its statements must not count. Goose and dbmate use SQL directives.
func rollbackRange(text string, filename string) *textRange {
	if strings.HasSuffix(filename, ".sql") {
		return nil
	}
	down := rollbackStart.Exec(text)
	if down == nil {
		return nil
	}
	up := forwardStart.Exec(text)
	end := len(text)
	if up != nil && up.Index > down.Index {
		end = up.Index
	}
	return &textRange{start: down.Index, end: end}
}

type literalMode int

const (
	// literalModeLine ends a code string at its line, so a stray quote in a regex literal cannot swallow the rest of
	// the file.
	literalModeLine literalMode = iota
	// literalModeMultiline is the backtick string of code.
	literalModeMultiline
	// literalModeSQL is a SQL string, which doubles its quote instead of escaping it.
	literalModeSQL
)

// A string literal from its opening quote: backticks and SQL strings may span lines, a code string
// ends at its line so a stray quote in a regex literal cannot swallow the rest of the file.
func stringLiteralEnd(text string, start int, multiline literalMode) int {
	quote := text[start]
	for position := start + 1; position < len(text); position++ {
		character := text[position]
		if character == '\n' && multiline == literalModeLine {
			return position
		}
		if character == '\\' && multiline != literalModeSQL {
			position++
		} else if character == quote {
			if multiline == literalModeSQL && position+1 < len(text) && text[position+1] == quote {
				position++
			} else {
				return position + 1
			}
		}
	}
	return len(text)
}

// blanked is the text with every character but newlines replaced by spaces, one space per UTF-16 unit.
func blanked(text string) string {
	var spaces strings.Builder
	for _, character := range text {
		switch {
		case character == '\n':
			spaces.WriteByte('\n')
		case character >= 0x10000:
			spaces.WriteString("  ")
		default:
			spaces.WriteByte(' ')
		}
	}
	return spaces.String()
}

// The text with every comment blanked out, newlines and offsets kept, so a commented-out statement
// cannot count as schema. Strings are skipped so a `//` or `--` inside one is not taken for a
// comment.
func withoutComments(text string, filename string) string {
	sql := strings.HasSuffix(filename, ".sql")
	return stripMigrationComments(text, sql, sql)
}

// MigrationWithoutComments is withoutComments for rules that read statements of a migration themselves.
func MigrationWithoutComments(text, filename string) string {
	return withoutComments(text, filename)
}

func stripMigrationComments(text string, sql, rollbackDirectives bool) string {
	lineComment := "//"
	if sql {
		lineComment = "--"
	}
	var result strings.Builder
	position := 0
	for position < len(text) {
		end := -1
		if strings.HasPrefix(text[position:], lineComment) {
			newline := strings.Index(text[position:], "\n")
			if newline < 0 {
				end = len(text)
			} else {
				end = position + newline
			}
			// Read whole-line rollback directives while comments and strings are still distinct.
			if rollbackDirectives &&
				gooseRollbackDirective.Test(text[position:end]) &&
				jskit.Trim(text[strings.LastIndex(text[:position], "\n")+1:position]) == "" {
				return result.String()
			}
		} else if strings.HasPrefix(text[position:], "/*") {
			closeAt := strings.Index(text[position+2:], "*/")
			if closeAt < 0 {
				end = len(text)
			} else {
				end = position + 2 + closeAt + 2
			}
		}
		if end >= 0 {
			result.WriteString(blanked(text[position:end]))
			position = end
			continue
		}
		character := text[position]
		if character == '\'' || character == '"' || character == '`' {
			multiline := literalModeLine
			if sql {
				multiline = literalModeSQL
			} else if character == '`' {
				multiline = literalModeMultiline
			}
			end = stringLiteralEnd(text, position, multiline)
			literal := text[position:end]
			// A code string can contain a SQL statement. Inside that SQL,
			// quoted values and comments can describe a DROP without running it.
			const shortestQuotedDrop = "'DROP MATERIALIZED VIEW x'"
			if sql && character == '\'' && len(literal) >= len(shortestQuotedDrop) && quotedViewDrop.Test(literal) {
				result.WriteString(blanked(literal))
			} else if !sql && len(literal) > 1 && literal[len(literal)-1] == character &&
				(strings.Contains(literal, "--") || strings.Contains(literal, "/*") || strings.Contains(literal[1:len(literal)-1], "'")) &&
				dropTablePattern.Test(literal) {
				result.WriteByte(character)
				result.WriteString(stripMigrationComments(literal[1:len(literal)-1], true, false))
				result.WriteByte(character)
			} else {
				result.WriteString(literal)
			}
			position = end
			continue
		}
		result.WriteByte(character)
		position++
	}
	return result.String()
}

// Every string literal of a code migration (comments already blanked), in text order.
func codeStringLiterals(text string) []textRange {
	literals := []textRange{}
	position := 0
	for position < len(text) {
		character := text[position]
		if character != '\'' && character != '"' && character != '`' {
			position++
			continue
		}
		multiline := literalModeLine
		if character == '`' {
			multiline = literalModeMultiline
		}
		end := stringLiteralEnd(text, position, multiline)
		literals = append(literals, textRange{start: position, end: end})
		position = end
	}
	return literals
}

type alterTableStatement struct {
	at      int
	table   string
	clauses []string
	// constraintClauses are the clauses that name UNIQUE or PRIMARY, the only ones that can give a column a constraint.
	constraintClauses []string
}

// `ALTER TABLE t <clauses>`: the clauses run to the next semicolon, and in a code migration also stop
// at the end of the string literal holding the statement, so code written without semicolons does not
// make the first statement swallow every later one.
func alterTableStatements(text string, filename string) []alterTableStatement {
	literals := []textRange{}
	if !strings.HasSuffix(filename, ".sql") {
		literals = codeStringLiterals(text)
	}
	literalIndex := 0
	statements := []alterTableStatement{}
	// Built at the first statement: bodies without semicolons hold each other, so splitting each is quadratic.
	var commas *commaIndex
	for _, match := range alterTablePattern.All(text) {
		if commas == nil {
			commas = indexCommas(text)
		}
		bodyStart := match.Index + len(match.Groups[0])
		bodyLimit := len(text)
		for literalIndex < len(literals) && literals[literalIndex].end <= match.Index {
			literalIndex++
		}
		if literalIndex < len(literals) && literals[literalIndex].start < match.Index {
			literal := literals[literalIndex]
			closed := literal.end-1 > literal.start && text[literal.end-1] == text[literal.start]
			closeAt := literal.end
			if closed {
				closeAt = literal.end - 1
			}
			bodyLimit = max(bodyStart, closeAt)
		}
		bodyEnd := bodyLimit
		if semicolon := strings.Index(text[bodyStart:], ";"); semicolon >= 0 && bodyStart+semicolon < bodyLimit {
			bodyEnd = bodyStart + semicolon
		}
		clauses, constraintClauses := commas.split(bodyStart, bodyEnd)
		statements = append(statements, alterTableStatement{at: match.Index, table: group(match, 1), clauses: clauses, constraintClauses: constraintClauses})
	}
	return statements
}

// In a column definition like key VARCHAR(255) or key ENUM('a', 'b'), the
// parentheses contain type parameters, not the identifiers of an index.
func hasTypeParameters(kind string, contents string) bool {
	return keyOrIndexKind.Test(kind) && typeParameters.Test(contents)
}

func readKeys(contents string) []model.ParsedKey {
	keys := []model.ParsedKey{}
	for _, item := range splitTopLevel(contents) {
		keys = append(keys, readKey(item))
	}
	return keys
}

// startsIncludeOrWithOrWhere says whether includeTail or partialTail can match tail at all.
func startsIncludeOrWithOrWhere(tail string) bool {
	rest := strings.TrimLeftFunc(tail, jskit.IsWhitespace)
	return rest != "" && strings.IndexByte("iIwW", rest[0]) >= 0
}

func createEvents(text string) []migrationEvent {
	events := []migrationEvent{}
	for _, match := range createIndexPattern.All(text) {
		open := match.Index + len(match.Groups[0]) - 1
		closeAt := closingParenthesis(text, open)
		if closeAt < 0 {
			continue
		}
		keys := readKeys(text[open+1 : closeAt])
		tail := text[closeAt+1:]
		include, partial := false, false
		// Both patterns are anchored, yet a failed Test reads the whole tail, once per index in the file.
		if startsIncludeOrWithOrWhere(tail) {
			include, partial = includeTail.Test(tail), partialTail.Test(tail)
		}
		unique := group(match, 1) != ""
		named := namedIndex(group(match, 2))
		events = append(events, migrationEvent{
			at:                  match.Index,
			concurrentIfMissing: concurrentIfMissing.Test(match.Groups[0]),
			create: &model.IndexCreation{
				Table:     group(match, 3),
				Name:      named.name,
				Spelling:  named.spelling,
				Keys:      keys,
				Unique:    unique,
				Method:    jskit.ToLowerCase(group(match, 4)),
				Partial:   partial,
				PlainKeys: !include,
			},
		})
	}
	for _, match := range alterConstraintPattern.All(text) {
		open := match.Index + len(match.Groups[0]) - 1
		closeAt := closingParenthesis(text, open)
		if closeAt < 0 {
			continue
		}
		contents := text[open+1 : closeAt]
		if hasTypeParameters(group(match, 3), contents) {
			continue
		}
		keys := readKeys(contents)
		unique := uniqueOrPrimary.Test(group(match, 3))
		// A constraint's index is removed with DROP CONSTRAINT, not DROP INDEX.
		constraint := group(match, 2) != "" || constraintKind.Test(group(match, 3))
		nameSource := group(match, 2)
		if _, matched := match.Group(2); !matched {
			nameSource = group(match, 4)
		}
		named := namedIndex(nameSource)
		events = append(events, migrationEvent{
			at:                 match.Index,
			guardedReplacement: guardedIndexReplacement(text, match.Index),
			create: &model.IndexCreation{
				Table:      group(match, 1),
				Name:       named.name,
				Spelling:   named.spelling,
				Keys:       keys,
				Unique:     unique,
				Constraint: constraint,
				Primary:    primaryKind.Test(group(match, 3)),
				PlainKeys:  true,
			},
		})
	}
	return events
}

// columnConstraintParts is the shape columnConstraint and tableConstraint return.
type columnConstraintParts struct {
	named      namedIndexParts
	keys       []model.ParsedKey
	constraint bool
	primary    bool
}

// A column definition's own `UNIQUE` or `PRIMARY KEY`, read with parenthesized parts and string
// literals removed so a CHECK, DEFAULT or REFERENCES clause cannot supply the keyword.
func columnConstraint(definition string) *columnConstraintParts {
	if nonColumnDefinition.Test(definition) {
		return nil
	}
	column := columnDefinition.Exec(definition)
	if column == nil {
		return nil
	}
	bare := singleQuotedString.Replace(definition, func(match *jsre.Match) string { return "''" })
	bare = innermostParens.Replace(bare, func(match *jsre.Match) string { return "()" })
	constraint := columnConstraintKey.Exec(bare)
	if constraint == nil {
		return nil
	}
	keys := []model.ParsedKey{{Column: jskit.ToLowerCase(group(column, 2)), Spelling: identifierSpelling(group(column, 0))}}
	return &columnConstraintParts{
		named:      namedIndex(group(constraint, 1)),
		keys:       keys,
		constraint: true,
		primary:    primaryKind.Test(group(constraint, 2)),
	}
}

func tableConstraint(definition string) *columnConstraintParts {
	match := tableConstraintPattern.Exec(definition)
	if match == nil {
		return nil
	}
	open := len(match.Groups[0]) - 1
	closeAt := closingParenthesis(definition, open)
	if closeAt < 0 {
		return nil
	}
	contents := definition[open+1 : closeAt]
	if hasTypeParameters(group(match, 2), contents) {
		return nil
	}
	nameSource := group(match, 1)
	if _, matched := match.Group(1); !matched {
		nameSource = group(match, 3)
	}
	return &columnConstraintParts{
		named:      namedIndex(nameSource),
		keys:       readKeys(contents),
		constraint: constraintKind.Test(group(match, 2)),
		primary:    primaryKind.Test(group(match, 2)),
	}
}

func creationOf(table string, parts *columnConstraintParts, unique bool) *model.IndexCreation {
	return &model.IndexCreation{
		Table:      table,
		Name:       parts.named.name,
		Spelling:   parts.named.spelling,
		Keys:       parts.keys,
		Unique:     unique,
		Constraint: parts.constraint,
		Primary:    parts.primary,
		PlainKeys:  true,
	}
}

// A MySQL inline KEY or INDEX is non-unique unless explicitly qualified.
func createTableEvents(text string) []migrationEvent {
	events := []migrationEvent{}
	for _, match := range createTablePattern.All(text) {
		open := match.Index + len(match.Groups[0]) - 1
		closeAt := closingParenthesis(text, open)
		if closeAt < 0 {
			continue
		}
		for _, definition := range splitTopLevel(text[open+1 : closeAt]) {
			constraint := tableConstraint(definition)
			if constraint == nil {
				constraint = columnConstraint(definition)
			}
			if constraint != nil {
				events = append(events, migrationEvent{
					at:          match.Index,
					createTable: true,
					create:      creationOf(group(match, 1), constraint, !inlineKeyOrIndex.Test(definition)),
				})
			}
		}
	}
	return events
}

// `ALTER TABLE t ADD COLUMN c text UNIQUE`: the column's own constraint is a unique index, like in
// CREATE TABLE.
func alterColumnEvents(statements []alterTableStatement) []migrationEvent {
	events := []migrationEvent{}
	for _, statement := range statements {
		// A leading DROP runs before the replacement inline PRIMARY KEY.
		if len(statement.clauses) > 0 && dropPrimaryClausePattern.Test(statement.clauses[0]) {
			events = append(events, migrationEvent{at: statement.at, dropPrimary: statement.table})
		}
		// Reading every other clause takes quadratic time where statements without semicolons hold each other.
		for _, clause := range statement.constraintClauses {
			added := addColumnPattern.Exec(clause)
			if added == nil {
				continue
			}
			definition := group(added, 1)
			if definition == "" || keyDefinition.Test(definition) {
				continue
			}
			constraint := columnConstraint(definition)
			if constraint != nil {
				events = append(events, migrationEvent{at: statement.at, create: creationOf(statement.table, constraint, true)})
			}
		}
	}
	return events
}

type builderTable struct {
	at    int
	table string
}

// Tables a code migration changes through a builder whose unique or index options this scan does
// not read (`knex.schema.alterTable('t', ...)`, Sequelize `createTable`, TypeORM `new Table({ name
// })`). Their index set is unknown, so rules stay silent on them.
func builderTables(text string) []builderTable {
	tables := []builderTable{}
	for _, match := range builderTablePattern.All(text) {
		open := match.Index + strings.Index(match.Groups[0], "(")
		closeAt := closingParenthesis(text, open)
		if closeAt >= 0 && indexingBuilderOption.Test(sliceBytes(text, open, closeAt)) {
			tables = append(tables, builderTable{at: match.Index, table: group(match, 1)})
		}
	}
	return tables
}

// A name quoted with double quotes inside a template literal is followed by the literal's closing
// backtick, which the identifier pattern also accepts.
func withoutTemplateEnd(identifier string) string {
	name := jskit.Trim(identifier)
	if strings.HasSuffix(name, "`") && !strings.HasPrefix(name, "`") {
		return name[:len(name)-1]
	}
	return name
}

func dropEvents(text string) []migrationEvent {
	events := []migrationEvent{}
	for _, match := range dropIndexPattern.All(text) {
		names := []string{}
		for name := range strings.SplitSeq(group(match, 1), ",") {
			names = append(names, projectIndexesEventsIndexName(withoutTemplateEnd(name)))
		}
		events = append(events, migrationEvent{at: match.Index, drop: names})
	}
	for _, match := range dropConstraintPattern.All(text) {
		name := withoutTemplateEnd(group(match, 3))
		event := migrationEvent{
			at: match.Index, dropOnTable: TableKey(group(match, 1)),
			drop: []string{projectIndexesEventsIndexName(name)},
		}
		if strings.EqualFold(group(match, 2), "constraint") {
			event.change = &constraintChange{table: group(match, 1), name: identifierSpelling(name)}
		}
		events = append(events, event)
	}
	// The variable's values are unknown, so every identifier-like string literal in the file counts
	// as dropped.
	literals := []string{}
	for _, literal := range quotedIdentifierLike.All(text) {
		literals = append(literals, jskit.ToLowerCase(group(literal, 1)))
	}
	for _, match := range dynamicDropIndexPattern.All(text) {
		events = append(events, migrationEvent{at: match.Index, drop: literals})
	}
	return events
}

var (
	indexRenameLoop = jsre.MustCompile(`\bVALUES\s*(\([^;]+?)\s+LOOP\b|\b(END\s+LOOP)\b|`+
		`\bEXECUTE\s+format\s*\(\s*'ALTER\s+INDEX\s+(?:IF\s+EXISTS\s+)?(?:(?:%I|\w+)\.)?%I\s+RENAME\s+TO\s+%I'`, "gi")
	indexNamePair = jsre.MustCompile(`\(\s*'(\w+)'\s*,\s*'\w+'\s*\)`, "g")
)

// A conditional ALTER INDEX in a PostgreSQL VALUES loop can change a name.
// Keep the overlap, but do not assume the branch ran or suggest SQL using the old name.
func possibleIndexRenames(text string) []migrationEvent {
	if !strings.Contains(text, "%I") {
		return nil
	}
	var events []migrationEvent
	var pairs string
	for _, step := range indexRenameLoop.All(text) {
		if values := group(step, 1); values != "" {
			pairs = values
		} else if group(step, 2) != "" {
			pairs = ""
		} else if pairs != "" {
			names := make(map[string]bool)
			for _, pair := range indexNamePair.All(pairs) {
				names[group(pair, 1)] = true
			}
			pairs = ""
			if len(names) > 0 {
				events = append(events, migrationEvent{at: step.Index, rename: &migrationRename{possibleNames: names}})
			}
		}
	}
	return events
}

// Dropped and renamed tables; their indexes go with them or move to the new name.
func tableEvents(text string) []migrationEvent {
	events := possibleIndexRenames(text)
	for _, match := range dropTablePattern.All(text) {
		tables := []string{}
		for name := range strings.SplitSeq(group(match, 1), ",") {
			tables = append(tables, TableKey(withoutTemplateEnd(name)))
		}
		events = append(events, migrationEvent{at: match.Index, dropTables: tables})
	}
	for _, match := range dropTableCallPattern.All(text) {
		events = append(events, migrationEvent{at: match.Index, dropTables: []string{TableKey(group(match, 1))}})
	}
	for _, match := range renameTablePattern.All(text) {
		events = append(events, migrationEvent{at: match.Index, rename: &migrationRename{from: TableKey(group(match, 1)), to: withoutTemplateEnd(group(match, 2))}})
	}
	for _, match := range renameTableCallPattern.All(text) {
		events = append(events, migrationEvent{at: match.Index, rename: &migrationRename{from: TableKey(group(match, 1)), to: group(match, 2)}})
	}
	for _, match := range renameColumnOrConstraintPattern.All(text) {
		events = append(events, migrationEvent{at: match.Index, rename: &migrationRename{
			table: TableKey(group(match, 1)), index: strings.EqualFold(group(match, 2), "constraint"),
			from: identifierSpelling(group(match, 3)), to: withoutTemplateEnd(group(match, 4)),
		}})
	}
	for _, match := range renameIndexPattern.All(text) {
		events = append(events, migrationEvent{at: match.Index, rename: &migrationRename{
			index: true, from: identifierSpelling(group(match, 1)), to: withoutTemplateEnd(group(match, 2)),
		}})
	}
	for _, match := range renameTableStatementPattern.All(text) {
		for _, pair := range splitTopLevel(group(match, 1)) {
			names := renamePairPattern.Exec(pair)
			if names != nil {
				events = append(events, migrationEvent{at: match.Index, rename: &migrationRename{from: TableKey(group(names, 1)), to: group(names, 2)}})
			}
		}
	}
	return events
}

// A dropped column takes every index that includes it, so none can be named by a later finding.
func dropColumnEvents(text string, statements []alterTableStatement) []migrationEvent {
	events := []migrationEvent{}
	for _, statement := range statements {
		columns := []string{}
		for _, clause := range statement.clauses {
			dropped := dropColumnClausePattern.Exec(clause)
			if dropped == nil {
				continue
			}
			if column, matched := dropped.Group(1); matched {
				columns = append(columns, jskit.ToLowerCase(unquote(withoutTemplateEnd(column))))
			}
		}
		if len(columns) > 0 {
			events = append(events, migrationEvent{at: statement.at, dropColumns: &migrationDropColumns{table: TableKey(withoutTemplateEnd(statement.table)), columns: columns}})
		}
	}
	for _, match := range builderTablePattern.All(text) {
		open := match.Index + strings.Index(match.Groups[0], "(")
		closeAt := closingParenthesis(text, open)
		if closeAt < 0 {
			continue
		}
		columnCalls := jsre.Unclosable(sliceBytes(text, open, closeAt), jsre.Opener('(', ')', '_'))
		for _, call := range dropColumnCallPattern.All(columnCalls) {
			events = append(events, migrationEvent{at: match.Index, dropColumns: &migrationDropColumns{table: TableKey(group(match, 1)), columns: quotedColumns(group(call, 1))}})
		}
	}
	for _, match := range queryRunnerDropColumnPattern.All(text) {
		open := match.Index + strings.Index(match.Groups[0], "(")
		closeAt := closingParenthesis(text, open)
		if closeAt < 0 {
			continue
		}
		target := sliceBytes(text, match.Index+len(match.Groups[0]), closeAt)
		named := []string{}
		for _, option := range columnNameOption.All(target) {
			named = append(named, jskit.ToLowerCase(group(option, 1)))
		}
		columns := quotedColumns(target)
		if len(named) > 0 {
			columns = named
		}
		events = append(events, migrationEvent{at: match.Index, dropColumns: &migrationDropColumns{table: TableKey(group(match, 1)), columns: columns}})
	}
	return events
}

// The name a code helper gives an index created or dropped by table and columns, when no explicit
// name is known. The parentheses keep it apart from real index names.
func columnListName(table string, columns []string) string {
	return TableKey(table) + "(" + strings.Join(columns, ",") + ")"
}

func quotedColumns(list string) []string {
	columns := []string{}
	for _, item := range quotedWord.All(list) {
		columns = append(columns, jskit.ToLowerCase(group(item, 1)))
	}
	return columns
}

// stringLiteral returns "" where the TypeScript returns undefined.
func stringLiteral(argument string) string {
	match := quotedWholeWord.Exec(jskit.Trim(argument))
	if match == nil {
		return ""
	}
	return group(match, 1)
}

// partAt is parts[index], with false where the destructured element is undefined.
func partAt(parts []string, index int) (string, bool) {
	if index < len(parts) {
		return parts[index], true
	}
	return "", false
}

// Sequelize `queryInterface.addIndex('Table', ['a', 'b'], { ... })` or `addIndex('Table', { fields:
// [...] })`, TypeORM `queryRunner.createIndex('table', new TableIndex({ columnNames: [...] }))` and
// n8n's DSL
// `createIndex('table', ['a'], isUnique, customIndexName, whereClause)`.
func addIndexEvents(text string) []migrationEvent {
	events := []migrationEvent{}
	for _, match := range addIndexPattern.All(text) {
		open := match.Index + strings.Index(match.Groups[0], "(")
		closeAt := closingParenthesis(text, open)
		if closeAt < 0 {
			continue
		}
		call := sliceBytes(text, open+1, closeAt)
		listSearchFrom := strings.Index(call, ",") + 1
		listStart := strings.Index(call[listSearchFrom:], "[")
		if listStart < 0 {
			continue
		}
		listStart += listSearchFrom
		listEnd := strings.Index(call[listStart+1:], "]")
		if listEnd < 0 {
			continue
		}
		listEnd += listStart + 1
		list := call[listStart+1 : listEnd]
		keys := []model.ParsedKey{}
		for _, item := range quotedWord.All(list) {
			keys = append(keys, model.ParsedKey{Column: jskit.ToLowerCase(group(item, 1)), Spelling: group(item, 1)})
		}
		if len(keys) == 0 {
			continue
		}
		columns := []string{}
		for _, key := range keys {
			columns = append(columns, key.Column)
		}
		// Object fields (`{ name: 'a', order: 'DESC' }`) carry ordering that the quoted-name scan
		// cannot read.
		plainKeys := !strings.Contains(list, "{")
		callParts := splitTopLevel(call)
		positionalUnique, _ := partAt(callParts, 2)
		positionalName, _ := partAt(callParts, 3)
		positionalWhere, hasWhere := partAt(callParts, 4)
		special := specialIndexOption.Test(call) || (hasWhere && positionalWhere != "undefined")
		unique := uniqueTrueOption.Test(call) || positionalUnique == "true"
		explicitName := stringLiteral(positionalName)
		if named := explicitIndexName.Exec(call); named != nil {
			explicitName = group(named, 1)
		}
		// These helpers quote the names they are given, so an explicit name is stored as written.
		creation := &model.IndexCreation{Table: group(match, 1), Keys: keys, Unique: unique, Partial: special, PlainKeys: plainKeys}
		if explicitName != "" {
			creation.Name = projectIndexesEventsIndexName(explicitName)
			creation.Spelling = explicitName
		} else {
			creation.Name = columnListName(group(match, 1), columns)
		}
		events = append(events, migrationEvent{at: match.Index, create: creation})
	}
	return events
}

// `removeIndex('table', 'name')` / `dropIndex('table', 'name')` drop by name; with a column list
// they drop the index that `columnListName` named, or n8n's `{ customIndexName }`.
func removeIndexEvents(text string) []migrationEvent {
	events := []migrationEvent{}
	for _, match := range removeIndexPattern.All(text) {
		open := match.Index + strings.Index(match.Groups[0], "(")
		closeAt := closingParenthesis(text, open)
		if closeAt < 0 {
			continue
		}
		callParts := splitTopLevel(sliceBytes(text, open+1, closeAt))
		target, hasTarget := partAt(callParts, 1)
		options, _ := partAt(callParts, 2)
		namedTarget := stringLiteral(target)
		if namedTarget != "" {
			events = append(events, migrationEvent{at: match.Index, drop: []string{projectIndexesEventsIndexName(namedTarget)}})
			continue
		}
		if !hasTarget || !strings.HasPrefix(target, "[") {
			continue
		}
		drop := []string{columnListName(group(match, 1), quotedColumns(target))}
		if custom := customIndexName.Exec(options); custom != nil {
			drop = append(drop, projectIndexesEventsIndexName(group(custom, 1)))
		}
		events = append(events, migrationEvent{at: match.Index, drop: drop})
	}
	return events
}

// n8n's `createTable('table').withColumns(...).withIndexOn(['a', 'b'],
// true).withUniqueConstraintOn('c')`.
func createTableChainEvents(text string) []migrationEvent {
	events := []migrationEvent{}
	for _, match := range createTableChainPattern.All(text) {
		chainEnd := len(text)
		if semicolon := strings.Index(text[match.Index:], ";"); semicolon >= 0 {
			chainEnd = match.Index + semicolon
		}
		chain := text[match.Index:chainEnd]
		for _, call := range chainIndexPattern.All(chain) {
			open := call.Index + len(call.Groups[0]) - 1
			closeAt := closingParenthesis(chain, open)
			if closeAt < 0 {
				continue
			}
			callParts := splitTopLevel(chain[open+1 : closeAt])
			columnsArgument, _ := partAt(callParts, 0)
			uniqueArgument, _ := partAt(callParts, 1)
			columns := quotedColumns(columnsArgument)
			if len(columns) == 0 {
				continue
			}
			unique := group(call, 1) == "withUniqueConstraintOn" || uniqueArgument == "true"
			keys := []model.ParsedKey{}
			for _, column := range columns {
				keys = append(keys, model.ParsedKey{Column: column})
			}
			events = append(events, migrationEvent{
				at: match.Index,
				create: &model.IndexCreation{
					Table:     group(match, 1),
					Name:      columnListName(group(match, 1), columns),
					Keys:      keys,
					Unique:    unique,
					PlainKeys: true,
				},
			})
		}
	}
	return events
}

// Expected schema text can contain both CREATE and DROP statements. Keep executable
// queries in the same file, including the expression passed to expect itself.
func withoutInlineSnapshots(source, filename string) string {
	const matcher = "toMatchInlineSnapshot"
	if strings.HasSuffix(filename, ".sql") || !strings.Contains(source, matcher) {
		return source
	}
	parserPath := tspath.GetNormalizedAbsolutePath(filename, "/")
	options := ast.SourceFileParseOptions{FileName: parserPath, Path: tspath.Path(parserPath)}
	file := parser.ParseSourceFile(options, source, core.GetScriptKindFromFileName(filename))
	var result strings.Builder
	start := 0
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if !ast.IsStringLiteralLike(node) || !ast.IsCallExpression(node.Parent) {
			return
		}
		method := node.Parent.Expression()
		if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != matcher {
			return
		}
		assertion := method.Expression()
		if !ast.IsCallExpression(assertion) || !ast.IsIdentifier(assertion.Expression()) || assertion.Expression().Text() != "expect" {
			return
		}
		open := tsx.Start(file, node)
		result.WriteString(source[start:open])
		result.WriteString(blanked(source[open:node.End()]))
		start = node.End()
	})
	if start == 0 {
		return source
	}
	result.WriteString(source[start:])
	return result.String()
}

// migrationEvents is migrationEvents: one migration file's index creates and drops in text order, leaving out its
// rollback step.
func migrationEvents(source string, filename string) []migrationEvent {
	return eventsOf(migrationText(source, filename), filename)
}

func migrationText(source, filename string) string {
	return withoutComments(withoutInlineSnapshots(source, filename), filename)
}

func eventsOf(text, filename string) []migrationEvent {
	rollback := rollbackRange(text, filename)
	inRollback := func(event migrationEvent) bool {
		return rollback != nil && event.at >= rollback.start && event.at < rollback.end
	}
	alterTables := alterTableStatements(text, filename)
	all := []migrationEvent{}
	all = append(all, createEvents(text)...)
	all = append(all, createTableEvents(text)...)
	all = append(all, alterColumnEvents(alterTables)...)
	for _, builder := range builderTables(text) {
		all = append(all, migrationEvent{at: builder.at, opaque: builder.table})
	}
	all = append(all, dropEvents(text)...)
	if strings.HasSuffix(filename, ".sql") {
		all = append(all, attachedConstraints(alterTables)...)
	}
	all = append(all, tableEvents(text)...)
	all = append(all, dropColumnEvents(text, alterTables)...)
	all = append(all, addIndexEvents(text)...)
	all = append(all, removeIndexEvents(text)...)
	all = append(all, createTableChainEvents(text)...)
	events := []migrationEvent{}
	for _, event := range all {
		if !inRollback(event) {
			events = append(events, event)
		}
	}
	jskit.SortStable(events, func(left, right migrationEvent) int { return left.at - right.at })
	tagMigrationVariants(text, filename, events)
	if tsx.UTF16Len(text) != len(text) {
		for index := range events {
			events[index].at = tsx.UTF16Offset(text, events[index].at)
		}
	}
	return events
}
