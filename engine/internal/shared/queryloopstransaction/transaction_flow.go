// Port of lib/performance/query-loops/transaction-flow.ts.
package queryloopstransaction

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// TransactionCallback is a function a transaction callback can be: an inline arrow, an inline function expression, or a
// named local function (ArrowFunction | FunctionDeclaration | FunctionExpression).
type TransactionCallback = *ast.Node

// Aggregates that wait for every promise they are given.
var joiningAggregates = map[string]bool{"all": true, "allSettled": true}
var promiseChainMethods = map[string]bool{"then": true, "catch": true, "finally": true}
var writeStatement = jsre.MustCompile(`^(?:insert|update|delete|merge|replace)\b`, "i")
var writeKeywords = map[string]bool{"insert": true, "update": true, "delete": true, "merge": true, "replace": true}
var mysqlSqlNoise = jsre.MustCompile(
	`--(?=\s)[^\r\n]*|#[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:\\[\s\S]|''|[^'\\])*'|"(?:""|\\[\s\S]|[^"\\])*"|`+"`"+`(?:`+"``"+`|[^`+"`"+`])*`+"`",
	"g",
)

// Parentheses and CTE bodies are decoded recursively, so machine-generated SQL could nest deep enough
// to exhaust the JavaScript stack. Stop descending far past any real statement and leave the rest of a
// pathological one unclassified rather than report a write the checker could not prove.
const maxSqlNesting = 64

// The SQL scanners below index the masked text by character (a rune stands for a JavaScript code unit: only ASCII
// characters and whitespace are ever compared, and a character outside the BMP is two units that match nothing).
type sqlText = []rune

// maskSql is maskSql of transaction-flow.ts: the SQL with comments and literals masked.
func maskSql(sql string, mysql bool) string {
	// Raw SQL may use MySQL identifiers even when the TypeORM driver is unknown.
	if !mysql {
		return requestsql.StripSqlCommentsAndLiterals(sql, false, false, true)
	}
	return mysqlSqlNoise.Replace(sql, func(match *jsre.Match) string {
		token := match.Groups[0]
		if strings.HasPrefix(token, `"`) {
			return `""`
		}
		if strings.HasPrefix(token, "`") {
			return "``"
		}
		if strings.HasPrefix(token, "'") {
			return "''"
		}
		return " "
	})
}

func isSqlWhitespace(character rune) bool {
	return jskit.IsWhitespace(character)
}

func isSqlWordCharacter(character rune) bool {
	return (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z') ||
		(character >= '0' && character <= '9') || character == '_' || character == '$'
}

func skipWhitespace(sql sqlText, position int, end int) int {
	for position < end && isSqlWhitespace(sql[position]) {
		position++
	}
	return position
}

type sqlWord struct {
	word string
	next int
}

// readWord is readWord of transaction-flow.ts; ok is false where TypeScript returns undefined.
func readWord(sql sqlText, position int, end int) (sqlWord, bool) {
	cursor := position
	for cursor < end && isSqlWordCharacter(sql[cursor]) {
		cursor++
	}
	if cursor == position {
		return sqlWord{}, false
	}
	return sqlWord{word: strings.ToLower(string(sql[position:cursor])), next: cursor}, true
}

func readCteName(sql sqlText, position int, end int) int {
	if position+1 < end && ((sql[position] == '"' && sql[position+1] == '"') || (sql[position] == '`' && sql[position+1] == '`')) {
		return position + 2
	}
	if identifier, ok := readWord(sql, position, end); ok {
		return identifier.next
	}
	return -1
}

func findMatchingParen(sql sqlText, openIndex int, end int) int {
	depth := 0
	for index := openIndex; index < end; index++ {
		if sql[index] == '(' {
			depth++
		} else if sql[index] == ')' {
			depth--
			if depth == 0 {
				return index
			}
		}
	}
	return -1
}

func skipToNextStatement(sql sqlText, position int, end int) int {
	depth := 0
	for index := position; index < end; index++ {
		if sql[index] == '(' {
			depth++
		} else if sql[index] == ')' && depth > 0 {
			depth--
		} else if sql[index] == ';' && depth == 0 {
			return index + 1
		}
	}
	return end
}

// skipStatementPrefix is the first token of the next statement: whitespace, statement delimiters and MySQL `#` line
// comments. A `#` cannot start a statement in the non-MySQL dialects either, so skipping one here cannot hide
// dialect-specific operator syntax.
func skipStatementPrefix(sql sqlText, position int, end int) int {
	for {
		for position < end && (isSqlWhitespace(sql[position]) || sql[position] == ';') {
			position++
		}
		if position >= end || sql[position] != '#' {
			return position
		}
		lineEnd := -1
		for index := position; index < end; index++ {
			if sql[index] == '\r' || sql[index] == '\n' {
				lineEnd = index - position
				break
			}
		}
		if lineEnd == -1 {
			position = end
		} else {
			position += lineEnd
		}
	}
}

// cteScanKind says where scanning a WITH clause's CTE definitions continues: after one definition's body, or at the
// start of the main statement when the text is not a CTE definition. A CTE body that writes, or a parenthesised group
// that never closes, decides the clause without scanning further.
type cteScanKind int

const (
	cteScanBody cteScanKind = iota
	cteScanMain
	cteScanWrite
	cteScanMalformed
)

type cteScan struct {
	kind cteScanKind
	next int
}

// skipRecursiveKeyword is the position where the CTE list starts, past the optional `RECURSIVE`.
func skipRecursiveKeyword(sql sqlText, start int, end int) int {
	position := skipWhitespace(sql, start, end)
	if word, ok := readWord(sql, position, end); ok && word.word == "recursive" {
		return skipWhitespace(sql, word.next, end)
	}
	return position
}

// afterParenGroup is the position after the parenthesised group that starts at `open`, or -1 when it never closes.
func afterParenGroup(sql sqlText, open int, end int) int {
	closeIndex := findMatchingParen(sql, open, end)
	if closeIndex == -1 {
		return -1
	}
	return skipWhitespace(sql, closeIndex+1, end)
}

// afterCteModifiers is the position after the optional `[NOT] MATERIALIZED` between a CTE's `AS` and its body.
func afterCteModifiers(sql sqlText, start int, end int) int {
	word, ok := readWord(sql, start, end)
	if ok && word.word == "materialized" {
		return skipWhitespace(sql, word.next, end)
	}
	if !ok || word.word != "not" {
		return start
	}
	afterNot := skipWhitespace(sql, word.next, end)
	materialized, found := readWord(sql, afterNot, end)
	if found && materialized.word == "materialized" {
		return skipWhitespace(sql, materialized.next, end)
	}
	return start
}

// scanCte is one CTE definition: `name [(columns)] AS [NOT MATERIALIZED] (body)`.
func scanCte(sql sqlText, start int, end int, depth int) cteScan {
	afterName := readCteName(sql, start, end)
	if afterName == -1 {
		return cteScan{kind: cteScanMain, next: start}
	}
	nameEnd := skipWhitespace(sql, afterName, end)
	afterColumns := nameEnd
	if nameEnd < end && sql[nameEnd] == '(' {
		afterColumns = afterParenGroup(sql, nameEnd, end)
	}
	if afterColumns == -1 {
		return cteScan{kind: cteScanMalformed}
	}
	asToken, ok := readWord(sql, afterColumns, end)
	if !ok || asToken.word != "as" {
		return cteScan{kind: cteScanMain, next: afterColumns}
	}
	body := afterCteModifiers(sql, skipWhitespace(sql, asToken.next, end), end)
	if body >= end || sql[body] != '(' {
		return cteScan{kind: cteScanMain, next: body}
	}
	closeBody := findMatchingParen(sql, body, end)
	if closeBody == -1 {
		return cteScan{kind: cteScanMalformed}
	}
	if hasWriteStatement(sql, body+1, closeBody, depth+1) {
		return cteScan{kind: cteScanWrite}
	}
	return cteScan{kind: cteScanBody, next: closeBody + 1}
}

// withClauseScan is the `number | boolean` scanWithClause returns: where the main statement starts (decided is
// false), or the clause's own answer.
type withClauseScan struct {
	main    int
	decided bool
	answer  bool
}

// scanWithClause finds where the main statement of a WITH query starts, or the clause's own answer: `true` when a CTE
// body writes, `false` when a parenthesised group never closes.
func scanWithClause(sql sqlText, start int, end int, depth int) withClauseScan {
	position := skipRecursiveKeyword(sql, start, end)
	for position < end {
		cte := scanCte(sql, position, end, depth)
		if cte.kind == cteScanWrite {
			return withClauseScan{decided: true, answer: true}
		}
		if cte.kind == cteScanMalformed {
			return withClauseScan{decided: true, answer: false}
		}
		if cte.kind == cteScanMain {
			return withClauseScan{main: cte.next}
		}
		position = skipWhitespace(sql, cte.next, end)
		if position >= end || sql[position] != ',' {
			return withClauseScan{main: position}
		}
		position = skipWhitespace(sql, position+1, end)
	}
	return withClauseScan{main: skipWhitespace(sql, position, end)}
}

// writesStatement is the statement after the final CTE: an explicit parenthesised body or a writing keyword.
func writesStatement(sql sqlText, start int, end int, depth int) bool {
	position := skipWhitespace(sql, start, end)
	if position < end && sql[position] == '(' {
		closeMain := findMatchingParen(sql, position, end)
		return closeMain != -1 && hasWriteStatement(sql, position+1, closeMain, depth+1)
	}
	keyword, ok := readWord(sql, position, end)
	return ok && writeKeywords[keyword.word]
}

func isWithWrite(sql sqlText, start int, end int, depth int) bool {
	if depth > maxSqlNesting {
		return false
	}
	scan := scanWithClause(sql, start, end, depth)
	if scan.decided {
		return scan.answer
	}
	return writesStatement(sql, scan.main, end, depth)
}

func hasWriteStatement(sql sqlText, start int, end int, depth int) bool {
	if depth > maxSqlNesting {
		return false
	}
	position := start
	for position < end {
		position = skipStatementPrefix(sql, position, end)
		if position >= end {
			return false
		}
		if sql[position] == '(' {
			closeParen := findMatchingParen(sql, position, end)
			if closeParen == -1 {
				return false
			}
			if hasWriteStatement(sql, position+1, closeParen, depth+1) {
				return true
			}
			position = skipToNextStatement(sql, closeParen+1, end)
			continue
		}
		keyword, ok := readWord(sql, position, end)
		if !ok {
			position = skipToNextStatement(sql, position, end)
			continue
		}
		if writeKeywords[keyword.word] {
			return true
		}
		if keyword.word == "with" && isWithWrite(sql, keyword.next, end, depth+1) {
			return true
		}
		position = skipToNextStatement(sql, keyword.next, end)
	}
	return false
}

// IsWriteSql is isWriteSql of transaction-flow.ts (mysql defaults to false).
//
// Whether SQL text writes: any top-level statement is an INSERT, UPDATE, DELETE, MERGE or MySQL
// REPLACE, or a `WITH` query whose statement or CTE modifies data. A read statement before a write
// does not hide it; comments, literals and quoted identifiers are masked before classification.
func IsWriteSql(sql string, mysql bool) bool {
	if writeStatement.Test(jskit.TrimStart(sql)) {
		return true
	}
	masked := sqlText(maskSql(sql, mysql))
	return hasWriteStatement(masked, 0, len(masked), 0)
}

// IsAmbient is isAmbient of transaction-flow.ts.
func IsAmbient(name *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !sourceFileOf(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// OutermostWrapper is outermostWrapper of transaction-flow.ts.
func OutermostWrapper(node *ast.Node) *ast.Node {
	current := node
	for parentOf(current) != nil && (ast.IsParenthesizedExpression(parentOf(current)) || ast.IsAsExpression(parentOf(current))) {
		current = parentOf(current)
	}
	return current
}

// IsAwaited is isAwaited of transaction-flow.ts.
func IsAwaited(node *ast.Node) bool {
	current := OutermostWrapper(node)
	return parentOf(current) != nil && ast.IsAwaitExpression(parentOf(current))
}

func isBuiltInPromise(receiver *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(receiver) {
		return receiver.Text() == "Promise" && IsAmbient(receiver, typeChecker)
	}
	return ast.IsPropertyAccessExpression(receiver) &&
		receiver.Name().Text() == "Promise" &&
		coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(expressionOf(receiver)), "globalThis", typeChecker) &&
		IsAmbient(receiver.Name(), typeChecker)
}

// isJoiningAggregate is Promise.all and Promise.allSettled on the built-in Promise.
func isJoiningAggregate(call *ast.Node, typeChecker *checker.Checker) bool {
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	callee := skipOuterExpressions(expressionOf(call))
	return ast.IsPropertyAccessExpression(callee) &&
		joiningAggregates[callee.Name().Text()] &&
		isBuiltInPromise(skipOuterExpressions(expressionOf(callee)), typeChecker)
}

// returningCallback is the inline callback that returns `node`, as its arrow body or from a return statement.
func returningCallback(node *ast.Node) *ast.Node {
	current := OutermostWrapper(node)
	parent := parentOf(current)
	if is(parent, ast.KindArrowFunction) && tsx.Unreparse(parent.Body()) == current {
		return parent
	}
	if !is(parent, ast.KindReturnStatement) {
		return nil
	}
	callback := tsx.FindAncestor(parent, ast.IsFunctionLike)
	if callback != nil && (ast.IsArrowFunction(callback) || (ast.IsFunctionExpression(callback) && callback.BodyData().AsteriskToken == nil)) {
		return callback
	}
	return nil
}

// mappedCall is the `items.map(callback)` call whose callback returns `node`.
func mappedCall(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callback := returningCallback(node)
	if callback == nil {
		return nil
	}
	wrapped := OutermostWrapper(callback)
	mapCall := parentOf(wrapped)
	if !is(mapCall, ast.KindCallExpression) {
		return nil
	}
	arguments := astkit.Arguments(mapCall)
	if len(arguments) == 0 || arguments[0] != wrapped {
		return nil
	}
	callee := skipOuterExpressions(expressionOf(mapCall))
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "map" && collections.IsStandardArrayCall(mapCall, typeChecker) {
		return mapCall
	}
	return nil
}

// joiningAggregate is the aggregate a promise is handed to: an element of its array, or the result of a `map` over it.
func joiningAggregate(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := OutermostWrapper(node)
	var joined *ast.Node
	if is(parentOf(current), ast.KindArrayLiteralExpression) {
		joined = parentOf(current)
	} else {
		joined = mappedCall(node, typeChecker)
	}
	if joined == nil {
		return nil
	}
	spread := parentOf(OutermostWrapper(joined))
	container := joined
	if is(spread, ast.KindSpreadElement) && is(parentOf(spread), ast.KindArrayLiteralExpression) {
		container = parentOf(spread)
	}
	aggregate := parentOf(OutermostWrapper(container))
	if !isJoiningAggregate(aggregate, typeChecker) {
		return nil
	}
	arguments := astkit.Arguments(aggregate)
	if len(arguments) > 0 && arguments[0] == OutermostWrapper(container) {
		return aggregate
	}
	return nil
}

// awaitedThroughLocal is the node that consumes `const pending = write()` by awaiting, returning, or joining it.
func awaitedThroughLocal(node *ast.Node, typeChecker *checker.Checker, isReturnedFromTransaction func(node *ast.Node) bool, visited map[*ast.Node]bool) *ast.Node {
	current := OutermostWrapper(node)
	// One consumer search per binding: a shared promise tree such as `Promise.all([p, p])` chains is
	// searched once per node instead of once per reference, which otherwise grows exponentially.
	if visited[current] {
		return nil
	}
	declaration := parentOf(current)
	if !is(declaration, ast.KindVariableDeclaration) || tsx.Unreparse(declaration.Initializer()) != current {
		return nil
	}
	if !ast.IsIdentifier(declaration.Name()) || !isConstDeclarationList(declaration) {
		return nil
	}
	visited[current] = true
	symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
	scope := tsx.FindAncestor(declaration, func(ancestor *ast.Node) bool {
		return ast.IsFunctionLike(ancestor) || ast.IsSourceFile(ancestor)
	})
	if symbol == nil || scope == nil {
		return nil
	}
	name := declaration.Name().Text()
	var visit func(child *ast.Node) *ast.Node
	visit = func(child *ast.Node) *ast.Node {
		if child != scope && ast.IsFunctionLike(child) {
			return nil
		}
		if ast.IsIdentifier(child) &&
			child.Text() == name &&
			child != declaration.Name() &&
			typeChecker.GetSymbolAtLocation(child) == symbol {
			if IsAwaited(child) {
				return parentOf(OutermostWrapper(child))
			}
			if IsReturned(child) && isReturnedFromTransaction(child) {
				return child
			}
			if chained := promiseChainConsumer(child, typeChecker, isReturnedFromTransaction, visited); chained != nil {
				return chained
			}
			if joined := joinedAggregateConsumer(child, typeChecker, isReturnedFromTransaction, visited); joined != nil {
				return joined
			}
		}
		var found *ast.Node
		tsx.ForEachChildUntil(child, func(inner *ast.Node) bool {
			found = visit(inner)
			return found != nil
		})
		return found
	}
	return visit(scope)
}

// promiseChainConsumer is the caller of a promise-chain step on the local: `await pending.catch(...)` waits through the
// chain's own result, which is the promise the caller holds.
func promiseChainConsumer(identifier *ast.Node, typeChecker *checker.Checker, isReturnedFromTransaction func(node *ast.Node) bool, visited map[*ast.Node]bool) *ast.Node {
	receiver := OutermostWrapper(identifier)
	access := parentOf(receiver)
	if !is(access, ast.KindPropertyAccessExpression) || receiver != expressionOf(access) || !promiseChainMethods[access.Name().Text()] {
		return nil
	}
	callee := OutermostWrapper(access)
	invocation := parentOf(callee)
	if !is(invocation, ast.KindCallExpression) || callee != expressionOf(invocation) {
		return nil
	}
	return AwaitedWorkConsumer(promiseChainResult(invocation), typeChecker, isReturnedFromTransaction, visited)
}

// promiseChainResult: promise chaining keeps the aggregate's outcome in the promise that the caller waits for.
func promiseChainResult(aggregate *ast.Node) *ast.Node {
	result := aggregate
	for {
		receiver := OutermostWrapper(result)
		access := parentOf(receiver)
		if !is(access, ast.KindPropertyAccessExpression) || receiver != expressionOf(access) || !promiseChainMethods[access.Name().Text()] {
			return result
		}
		callee := OutermostWrapper(access)
		invocation := parentOf(callee)
		if !is(invocation, ast.KindCallExpression) || callee != expressionOf(invocation) {
			return result
		}
		result = invocation
	}
}

func joinedAggregateConsumer(node *ast.Node, typeChecker *checker.Checker, isReturnedFromTransaction func(node *ast.Node) bool, visited map[*ast.Node]bool) *ast.Node {
	aggregate := joiningAggregate(node, typeChecker)
	if aggregate == nil {
		return nil
	}
	return AwaitedWorkConsumer(promiseChainResult(aggregate), typeChecker, isReturnedFromTransaction, visited)
}

// AwaitedWorkConsumer is awaitedWorkConsumer of transaction-flow.ts (nil when undefined). A nil visited stands for the
// TS default `new Set()`.
//
// The await or returned expression where a transaction waits for a promise: directly awaited,
// returned by the transaction callback, joined into an awaited aggregate, or stored in a const
// that is awaited later.
func AwaitedWorkConsumer(node *ast.Node, typeChecker *checker.Checker, isReturnedFromTransaction func(node *ast.Node) bool, visited map[*ast.Node]bool) *ast.Node {
	if visited == nil {
		visited = map[*ast.Node]bool{}
	}
	if IsAwaited(node) {
		return parentOf(OutermostWrapper(node))
	}
	if IsReturned(node) && isReturnedFromTransaction(node) {
		return node
	}
	if joined := joinedAggregateConsumer(node, typeChecker, isReturnedFromTransaction, visited); joined != nil {
		return joined
	}
	return awaitedThroughLocal(node, typeChecker, isReturnedFromTransaction, visited)
}

// IsReturned is isReturned of transaction-flow.ts.
func IsReturned(node *ast.Node) bool {
	current := OutermostWrapper(node)
	parent := parentOf(current)
	return is(parent, ast.KindReturnStatement) || (is(parent, ast.KindArrowFunction) && tsx.Unreparse(parent.Body()) == current)
}

// IsReturnedFunction is isReturnedFunction of transaction-flow.ts: a function the enclosing function returns,
// directly or through a local it returns, runs after it.
func IsReturnedFunction(fn *ast.Node, typeChecker *checker.Checker) bool {
	if IsReturned(fn) {
		return true
	}
	name := functionName(fn)
	if name == nil {
		return false
	}
	scope := tsx.FindAncestor(parentOf(OutermostWrapper(fn)), ast.IsFunctionLike)
	symbol := typeChecker.GetSymbolAtLocation(name)
	if scope == nil || symbol == nil {
		return false
	}
	var visit func(child *ast.Node) bool
	visit = func(child *ast.Node) bool {
		if child != scope && ast.IsFunctionLike(child) {
			return false
		}
		if ast.IsIdentifier(child) &&
			child.Text() == name.Text() &&
			child != name &&
			IsReturned(child) &&
			typeChecker.GetSymbolAtLocation(child) == symbol {
			return true
		}
		return tsx.ForEachChildUntil(child, visit)
	}
	return visit(scope)
}

// PropertyKey is propertyKey of transaction-flow.ts (ok is false when undefined): a property name as written: `key`,
// `'key'` or `['key']`; undefined when computed from a value.
func PropertyKey(name *ast.Node) (string, bool) {
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) {
		return name.Text(), true
	}
	if ast.IsComputedPropertyName(name) && ast.IsStringLiteralLike(expressionOf(name)) {
		return expressionOf(name).Text(), true
	}
	return "", false
}

// functionName is the name a function is declared under: `function work() {}` or `const work = async () => {}`.
func functionName(fn *ast.Node) *ast.Node {
	if ast.IsFunctionDeclaration(fn) {
		return fn.Name()
	}
	holder := parentOf(OutermostWrapper(fn))
	if !is(holder, ast.KindVariableDeclaration) || tsx.Unreparse(holder.Initializer()) != OutermostWrapper(fn) {
		return nil
	}
	if !isConstDeclarationList(holder) {
		return nil
	}
	if ast.IsIdentifier(holder.Name()) {
		return holder.Name()
	}
	return nil
}

// namedFunction is the local function a callback argument names: `db.transaction(work)` with `work` declared above.
func namedFunction(argument *ast.Node, typeChecker *checker.Checker) TransactionCallback {
	name := skipOuterExpressions(argument)
	if !ast.IsIdentifier(name) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if sourceFileOf(declaration).IsDeclarationFile {
			return nil
		}
		fn := declaration
		if ast.IsVariableDeclaration(declaration) {
			fn = nil
			if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil {
				fn = skipOuterExpressions(initializer)
			}
		}
		if fn != nil &&
			(ast.IsFunctionDeclaration(fn) || ast.IsArrowFunction(fn) || ast.IsFunctionExpression(fn)) &&
			fn.Body() != nil &&
			functionName(fn) != nil {
			return fn
		}
	}
	return nil
}

// flowCaches are the module-level WeakMaps of transaction-flow.ts (unusedLocalFunctions, unusedLocalInProgress and
// passingCalls), kept per checker.
type flowCaches struct {
	unusedLocalFunctions  map[*ast.Node]bool
	unusedLocalInProgress map[*ast.Node]bool
	passingCalls          map[*ast.Node][]*ast.Node
	// callsByArgument lists each scope's calls under the identifiers they pass, so a file of many functions is walked
	// once and not once per function.
	callsByArgument map[*ast.Node]map[string][]*ast.Node
}

var flowCachesKey = rule.NewKey[*flowCaches]("queryloopstransaction.flowCaches")

func flowCachesOf(typeChecker *checker.Checker) *flowCaches {
	return flowCachesKey.InChecker(typeChecker, func() *flowCaches {
		return &flowCaches{
			unusedLocalFunctions:  map[*ast.Node]bool{},
			unusedLocalInProgress: map[*ast.Node]bool{},
			passingCalls:          map[*ast.Node][]*ast.Node{},
			callsByArgument:       map[*ast.Node]map[string][]*ast.Node{},
		}
	})
}

// LocalBindingName is localBindingName of transaction-flow.ts (nil when undefined): the local binding of a function for
// reachability: `function work() {}`, or a variable initializer. Unlike `functionName` this accepts mutable bindings,
// since any reassignment is an outside reference.
func LocalBindingName(fn *ast.Node) *ast.Node {
	if ast.IsFunctionDeclaration(fn) {
		return fn.Name()
	}
	holder := parentOf(OutermostWrapper(fn))
	if is(holder, ast.KindVariableDeclaration) && tsx.Unreparse(holder.Initializer()) == OutermostWrapper(fn) && ast.IsIdentifier(holder.Name()) {
		return holder.Name()
	}
	return nil
}

// Module-level functions may be invoked by consumers. A local function can only be reached through a
// reference to its binding, a self-reference does not supply that initial entry, and a reference from
// an unused local function is not reachable either: `dead` mentioning `inner` does not make it used.
func referenceInUnusedFunction(reference *ast.Node, typeChecker *checker.Checker) bool {
	owner := tsx.FindAncestor(parentOf(reference), ast.IsFunctionLike)
	return owner != nil && IsUnusedLocalFunction(owner, typeChecker)
}

// IsUnusedLocalFunction is isUnusedLocalFunction of transaction-flow.ts.
func IsUnusedLocalFunction(fn *ast.Node, typeChecker *checker.Checker) bool {
	caches := flowCachesOf(typeChecker)
	if known, ok := caches.unusedLocalFunctions[fn]; ok {
		return known
	}
	// Mutually referencing local functions: assume the cycle is reachable rather than recurse forever.
	if caches.unusedLocalInProgress[fn] {
		return false
	}
	caches.unusedLocalInProgress[fn] = true
	defer delete(caches.unusedLocalInProgress, fn)
	unused := false
	if name := LocalBindingName(fn); name != nil {
		if scope := tsx.FindAncestor(parentOf(OutermostWrapper(fn)), ast.IsBlock); scope != nil && typeChecker.GetSymbolAtLocation(name) != nil {
			unused = true
			for _, reference := range coresyntaxast.ReferencesOf(name, scope, typeChecker) {
				if !((reference.Pos() >= fn.Pos() && reference.End() <= fn.End()) || referenceInUnusedFunction(reference, typeChecker)) {
					unused = false
					break
				}
			}
		}
	}
	caches.unusedLocalFunctions[fn] = unused
	return unused
}

func isInUnusedLocalFunction(call *ast.Node, typeChecker *checker.Checker) bool {
	owner := tsx.FindAncestor(parentOf(call), ast.IsFunctionLike)
	return owner != nil && IsUnusedLocalFunction(owner, typeChecker)
}

// CallsPassingFunction is callsPassingFunction of transaction-flow.ts: the calls in a named function's scope that pass
// it as an argument by name.
func CallsPassingFunction(fn *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	caches := flowCachesOf(typeChecker)
	if known, ok := caches.passingCalls[fn]; ok {
		return known
	}
	calls := []*ast.Node{}
	name := functionName(fn)
	var scope *ast.Node
	if name != nil {
		scope = tsx.FindAncestor(parentOf(OutermostWrapper(fn)), func(ancestor *ast.Node) bool {
			return ast.IsBlock(ancestor) || ast.IsSourceFile(ancestor)
		})
	}
	if name != nil && scope != nil {
		passesFunction := func(argument *ast.Node) bool {
			return ast.IsIdentifier(argument) && argument.Text() == name.Text() && namedFunction(argument, typeChecker) == fn
		}
		for _, call := range callsPassingName(caches, scope, name.Text()) {
			if slices.ContainsFunc(astkit.Arguments(call), passesFunction) && !isInUnusedLocalFunction(call, typeChecker) {
				calls = append(calls, call)
			}
		}
	}
	caches.passingCalls[fn] = calls
	return calls
}

// callsPassingName is the calls in scope that pass an identifier spelled name, in source order.
func callsPassingName(caches *flowCaches, scope *ast.Node, name string) []*ast.Node {
	byArgument, known := caches.callsByArgument[scope]
	if !known {
		byArgument = map[string][]*ast.Node{}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				for _, argument := range astkit.Arguments(node) {
					if !ast.IsIdentifier(argument) {
						continue
					}
					// A call that repeats an argument is listed once.
					listed := byArgument[argument.Text()]
					if len(listed) == 0 || listed[len(listed)-1] != node {
						byArgument[argument.Text()] = append(listed, node)
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(scope)
		caches.callsByArgument[scope] = byArgument
	}
	return byArgument[name]
}

// spanSqlText is a template span's contribution to the SQL text: a literal interpolation is joined as its own text, so
// a quoted comment marker such as ${'--'} masks the rest of the statement the way the database reads it.
// An unresolved value stays a parameter placeholder: the checker cannot know what text it supplies.
func spanSqlText(expression *ast.Node) string {
	value := skipOuterExpressions(expression)
	if ast.IsStringLiteralLike(value) {
		return value.Text()
	}
	if ast.IsTemplateExpression(value) {
		if text, ok := StaticSqlText(value); ok {
			return text
		}
	}
	return "$1"
}

// StaticSqlText is staticSqlText of transaction-flow.ts (ok is false when undefined; expression may be nil).
func StaticSqlText(expression *ast.Node) (string, bool) {
	if expression == nil {
		return "", false
	}
	value := skipOuterExpressions(expression)
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		var text strings.Builder
		text.WriteString(template.Head.Text())
		for _, span := range template.TemplateSpans.Nodes {
			spanData := span.AsTemplateSpan()
			text.WriteString(spanSqlText(tsx.Unreparse(spanData.Expression)))
			text.WriteString(spanData.Literal.Text())
		}
		return text.String(), true
	}
	return "", false
}
