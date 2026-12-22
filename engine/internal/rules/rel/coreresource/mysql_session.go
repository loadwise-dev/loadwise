// Port of lib/performance/datastores/mysql-session.ts.

// `mysql-session-on-pool`: session-scoped MySQL statements sent through a mysql2 or mysql pool. Each `pool.query()`
// borrows any idle connection and returns it at once, so a transaction, a named lock or a table lock started that way
// lives on a connection the next caller gets, and the statement that should end it may run somewhere else.
package coreresource

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var mysqlPackages = []string{"mysql2", "mysql", "@types/mysql"}
var poolTypes = []string{"Pool"}
var queryMethods = map[string]bool{"query": true, "execute": true}

var transactionControl = jsre.MustCompile(`^(?:begin(?: work)?|start transaction(?: (?:with consistent snapshot|read only|read write)(?:,\s*(?:with consistent snapshot|read only|read write))*)?|commit(?: work)?|rollback(?: work)?)$`, "i")
var autocommit = jsre.MustCompile(`^set (?:(?:session|local) |@@(?:(?:session|local)\.)?)?autocommit\s*:?=\s*(?:[01]|off|on|false|true)$`, "i")
var tableLock = jsre.MustCompile(`^lock tables? `, "i")
var namedLock = jsre.MustCompile(`(?<![\w$.])get_lock\s*\(`, "gi")

// The statement a query sends, when it is a fixed string: `pool.query('BEGIN')` or `pool.query({ sql: 'BEGIN' })`.
// The second result is false where the TS returns undefined.
func statementText(argument *ast.Node) (string, bool) {
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(argument))
	if value == nil {
		return "", false
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return "", false
	}
	property, unknown := coresyntaxast.EffectiveProperty(value, "sql", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown || !ast.IsPropertyAssignment(property) {
		return "", false
	}
	sql := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
	if ast.IsStringLiteralLike(sql) {
		return sql.Text(), true
	}
	return "", false
}

// singleStatementKind stands for the TS union `string | typeof unterminatedQuote | typeof statementBatch | undefined`.
type singleStatementKind int

const (
	// statementUndefined is `undefined`.
	statementUndefined singleStatementKind = iota
	// unterminatedQuote is the symbol `unterminatedQuote`.
	unterminatedQuote
	// statementBatch is the symbol `statementBatch`.
	statementBatch
	// statementString is a string result.
	statementString
)

type singleStatementResult struct {
	kind      singleStatementKind
	statement string
}

// quotedEnd works on the code points of the statement. The second result is false where the TS returns undefined.
func quotedEnd(text []rune, start int, backslashEscapes bool) (int, bool) {
	quote := text[start]
	for index := start + 1; index < len(text); index++ {
		character := text[index]
		if backslashEscapes && character == '\\' && quote != '`' {
			index++
		} else if character == quote {
			if index+1 >= len(text) || text[index+1] != quote {
				return index + 1, true
			}
			index++
		}
	}
	return 0, false
}

var executableComment = jsre.MustCompile(`^\/\*M?!(?:[0-9]{5,6})?`, "i")

// startsWithRunes is `text.startsWith(prefix, start)`.
func startsWithRunes(text []rune, prefix string, start int) bool {
	prefixRunes := []rune(prefix)
	if start+len(prefixRunes) > len(text) {
		return false
	}
	for offset, character := range prefixRunes {
		if text[start+offset] != character {
			return false
		}
	}
	return true
}

// indexOfRunes is `text.indexOf(search, from)`.
func indexOfRunes(text []rune, search string, from int) int {
	for index := from; index+len([]rune(search)) <= len(text); index++ {
		if startsWithRunes(text, search, index) {
			return index
		}
	}
	return -1
}

// longestExecutableMarker is `/*M!` and six digits, what executableComment can match.
const longestExecutableMarker = 10

// ordinaryCommentEnd: the second result is false where the TS returns undefined.
func ordinaryCommentEnd(text []rune, start int) (int, bool) {
	if startsWithRunes(text, "/*", start) {
		// The marker is at most longestExecutableMarker long; testing the whole rest would be quadratic.
		if executableComment.Test(string(text[start:min(start+longestExecutableMarker, len(text))])) {
			return 0, false
		}
		end := indexOfRunes(text, "*/", start+2)
		if end == -1 {
			return 0, false
		}
		return end + 2, true
	}
	// `charCodeAt` past the end is NaN, which is neither <= 32 nor 127.
	afterDashKnown := start+2 < len(text)
	var afterDash rune
	if afterDashKnown {
		afterDash = text[start+2]
	}
	dashComment := startsWithRunes(text, "--", start) && afterDashKnown && (afterDash <= 32 || afterDash == 127)
	if text[start] != '#' && !dashComment {
		return 0, false
	}
	end := start + 1
	for end < len(text) && text[end] != '\r' && text[end] != '\n' {
		end++
	}
	return end, true
}

func skipSqlTrivia(text []rune, start int) int {
	index := start
	for index < len(text) {
		if jskit.IsWhitespace(text[index]) {
			index++
			continue
		}
		end, ok := ordinaryCommentEnd(text, index)
		if !ok {
			break
		}
		index = end
	}
	return index
}

// standaloneExecutableStatement: the second result is false where the TS returns undefined.
func standaloneExecutableStatement(text []rune) (string, bool) {
	start := skipSqlTrivia(text, 0)
	marker := executableComment.Exec(string(text[start:]))
	if marker == nil {
		return "", false
	}
	// The marker is ASCII, so its length in UTF-16 units is its length in code points.
	body := start + len(marker.Groups[0])
	end := indexOfRunes(text, "*/", body)
	if end == -1 {
		return "", false
	}
	suffix := skipSqlTrivia(text, end+2)
	afterTerminator := suffix
	if suffix < len(text) && text[suffix] == ';' {
		afterTerminator = skipSqlTrivia(text, suffix+1)
	}
	if afterTerminator == len(text) {
		return string(text[body:end]), true
	}
	return "", false
}

var getLockName = jsre.MustCompile(`^get_lock$`, "i")
var onOffValue = jsre.MustCompile(`^(?:off|on)$`, "i")
var enumEscape = jsre.MustCompile(`^[oOfFN]$`, "")
var backslashPair = jsre.MustCompile(`\\([\s\S])`, "g")

// quotedValue is the TS object `{ end, keyword }`.
type quotedValue struct {
	end     int
	keyword string
}

// readQuotedValue: the second result is false where the TS returns undefined.
func readQuotedValue(text []rune, start int, backslashEscapes bool) (quotedValue, bool) {
	end, ok := quotedEnd(text, start, backslashEscapes)
	if !ok {
		return quotedValue{}, false
	}
	if text[start] == '`' {
		keyword := "?"
		if getLockName.Test(string(text[start+1 : end-1])) {
			keyword = "get_lock"
		}
		return quotedValue{end: end, keyword: keyword}, true
	}
	quotedText := slices.Clone(text[start+1 : end-1])
	for end < len(text) {
		next := skipSqlTrivia(text, end)
		if next >= len(text) || (text[next] != '\'' && text[next] != '"') {
			break
		}
		closing, closed := quotedEnd(text, next, backslashEscapes)
		if !closed {
			return quotedValue{}, false
		}
		quotedText = append(quotedText, text[next+1:closing-1]...)
		end = closing
	}
	quoted := string(quotedText)
	// Only escapes that could produce the enum letters matter. Keep every other pair intact.
	if backslashEscapes {
		quoted = backslashPair.Replace(quoted, func(match *jsre.Match) string {
			escaped, _ := match.Group(1)
			if enumEscape.Test(escaped) {
				return escaped
			}
			return match.Groups[0]
		})
	}
	// MySQL accepts the string enum values OFF and ON for this boolean system variable.
	keyword := "?"
	if onOffValue.Test(quoted) {
		keyword = quoted
	}
	return quotedValue{end: end, keyword: keyword}, true
}

// isWordCharacter is `[\w]` of a JavaScript pattern.
func isWordCharacter(character rune) bool {
	return character == '_' || (character >= '0' && character <= '9') || (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

// withoutQuotePrefix is `code.replace(/(?<![\w$])(?:n|_[a-z0-9_]+)$/i, ”)`: the pattern can only start where the run
// of word characters at the end of `code` starts, and only when that run is `n` or begins with `_`. Written out because
// `$` of a .NET-style engine also matches before a final newline.
func withoutQuotePrefix[T string | []byte](code T) T {
	runStart := len(code)
	for runStart > 0 && isWordCharacter(rune(code[runStart-1])) {
		runStart--
	}
	if runStart == len(code) {
		return code
	}
	if runStart > 0 && code[runStart-1] == '$' {
		return code
	}
	run := string(code[runStart:])
	if run == "n" || run == "N" || run[0] == '_' && len(run) > 1 {
		return code[:runStart]
	}
	return code
}

var whitespaceRun = jsre.MustCompile(`\s+`, "g")

// Keep only the SQL syntax used by the session matcher. Quoted comments, semicolons and function
// names are data. A complete standalone executable comment can contain the fixed statement.
func singleStatement(sourceText string, backslashEscapes bool) singleStatementResult {
	text := []rune(sourceText)
	if standalone, ok := standaloneExecutableStatement(text); ok {
		text = []rune(standalone)
	}
	var code []byte
	for index := 0; index < len(text); {
		character := text[index]
		if character == '\'' || character == '"' || character == '`' {
			quote, ok := readQuotedValue(text, index, backslashEscapes)
			if !ok {
				return singleStatementResult{kind: unterminatedQuote}
			}
			if quote.keyword != "?" && character == '\'' {
				code = withoutQuotePrefix(code)
			}
			code = append(code, " "+quote.keyword+" "...)
			index = quote.end
			continue
		}
		if commentEnd, ok := ordinaryCommentEnd(text, index); ok {
			code = append(code, ' ')
			index = commentEnd
			continue
		}
		if startsWithRunes(text, "/*", index) {
			return singleStatementResult{kind: statementUndefined}
		}
		code = utf8.AppendRune(code, character)
		index++
	}
	// `.replace(/;$/, '')` drops one trailing semicolon.
	statement := jskit.Trim(strings.TrimSuffix(jskit.Trim(string(code)), ";"))
	statement = whitespaceRun.Replace(statement, func(match *jsre.Match) string { return " " })
	if strings.Contains(statement, ";") {
		return singleStatementResult{kind: statementBatch}
	}
	return singleStatementResult{kind: statementString, statement: statement}
}

func hasUnqualifiedNamedLock(statement string) bool {
	for _, match := range namedLock.All(statement) {
		if !strings.HasSuffix(jskit.TrimEnd(statement[:match.Index]), ".") {
			return true
		}
	}
	return false
}

var selectStatement = jsre.MustCompile(`^select `, "i")

// sessionProblem returns "" where the TS returns undefined.
func sessionProblem(statement string) string {
	if transactionControl.Test(statement) || autocommit.Test(statement) {
		return "Each pool query can run on a different connection, so this statement does not share a transaction with the queries around it."
	}
	if tableLock.Test(statement) {
		return "LOCK TABLES holds its locks on the connection this query borrowed, and the pool hands that connection to the next caller with the tables still locked."
	}
	if selectStatement.Test(statement) && hasUnqualifiedNamedLock(statement) {
		return "GET_LOCK takes a lock owned by the connection this query borrowed, so the pool hands the lock to the next caller and RELEASE_LOCK can run on another connection."
	}
	return ""
}

func checkMysqlSession(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access) {
		return
	}
	method, ok := coresyntaxast.StaticMemberName(access)
	if !ok || !queryMethods[method] {
		return
	}
	var firstArgument *ast.Node
	if arguments := tsx.Arguments(call); len(arguments) > 0 {
		firstArgument = arguments[0]
	}
	text, hasText := statementText(firstArgument)
	if !hasText {
		return
	}
	statement := singleStatement(text, true)
	// NO_BACKSLASH_ESCAPES may make a statement with an otherwise unterminated quote valid.
	// A known batch or executable comment must not fall back to another interpretation.
	if statement.kind == unterminatedQuote {
		statement = singleStatement(text, false)
	}
	problem := ""
	if statement.kind == statementString {
		problem = sessionProblem(statement.statement)
	}
	if problem == "" || !isPackageType(context, access.Expression(), mysqlPackages, poolTypes) {
		return
	}
	// The driver type does not establish session SQL mode. Keep uncertain batches quiet.
	if strings.Contains(text, "\\") && singleStatement(text, false).kind == statementBatch {
		return
	}
	var reported *ast.Node
	if ast.IsPropertyAccessExpression(access) {
		reported = access.Name()
	} else {
		reported = access.AsElementAccessExpression().ArgumentExpression
	}
	context.Report(reported, "mysql-session-on-pool", problem+" Check out one connection with `pool.getConnection()`, run every statement on it, and release it in finally.", "", nil)
}
