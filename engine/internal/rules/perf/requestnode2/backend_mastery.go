// Backend mastery rules, each decided from the receiver's package rather than from names:
// - sql-select-star-in-query
// - sequential-http-in-loop
// - check-then-update-race
// - payment-missing-idempotency-key
// - webhook-missing-idempotency-check
package requestnode2

import (
	"cmp"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestsequelize"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/queryloopsrequest"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/request"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestframework"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestwebhook"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var singleRowRE = jsre.MustCompilePredicate("\\bwhere\\b[\\s\\S]*\\bid\\s*=|\\blimit\\s+1\\b", "\\bwhere\\b(?:(?!\\bwhere\\b)[\\s\\S])*\\bid\\s*=|\\blimit\\s+1\\b", "i")

// ---- sql-select-star-in-query ----

func checkSelectStar(call *ast.Node, context *rule.Context) {
	callee := requestframework.PropertyAccessCallee(call)
	if callee == nil || !requestframework.SQL_QUERY_METHODS[callee.Name().Text()] {
		return
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	argument := tsx.Unreparse(arguments[0])
	sql, _ := requestframework.StaticSqlText(argument)
	if sql == "" {
		return
	}
	parsed := requestsql.TopLevelSelectStar(sql)
	if parsed == nil || !parsed.IsSelectStar {
		return
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, requestframework.SQL_QUERY_PACKAGES) {
		return
	}
	reason := ""
	if singleRowRE.Test(parsed.FromClause) {
		reason = "A single-row lookup transfers little data; an explicit column list still keeps newly added sensitive columns out of the result."
	}
	context.Report(argument, "sql-select-star-in-query", "Raw SQL uses `SELECT *`, which transfers columns the code may not need, defeats covering-index scans, and exposes any column added later. List the columns you need.", reason, nil)
}

// ---- check-then-update-race ----

type recordDeclaration struct {
	declaration *ast.Node
	// const [row] = await query: the variable is the first row of the result.
	destructuredFirst bool
}

func declarationOfIdentifier(identifier *ast.Node, typeChecker *checker.Checker) *recordDeclaration {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(declaration) {
		return &recordDeclaration{declaration: declaration}
	}
	if !ast.IsBindingElement(declaration) || declaration.AsBindingElement().DotDotDotToken != nil || declaration.PropertyName() != nil {
		return nil
	}
	pattern := tsx.Parent(declaration)
	if !ast.IsArrayBindingPattern(pattern) || len(pattern.Elements()) == 0 || pattern.Elements()[0] != declaration {
		return nil
	}
	if parent := tsx.Parent(pattern); ast.IsVariableDeclaration(parent) {
		return &recordDeclaration{declaration: parent, destructuredFirst: true}
	}
	return nil
}

// The call a query chain starts at, past the proxy methods (session, lean, ...) it went through.
func chainBase(expression *ast.Node) *ast.Node {
	current := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsAwaitExpression(current) {
		current = ast.SkipOuterExpressions(tsx.Unreparse(current.Expression()), ast.OEKAll)
	}
	for ast.IsCallExpression(current) {
		callee := ast.SkipOuterExpressions(tsx.Unreparse(current.Expression()), ast.OEKAll)
		if !ast.IsPropertyAccessExpression(callee) {
			return nil
		}
		inner := ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
		if !ast.IsCallExpression(inner) {
			return current
		}
		switch callee.Name().Text() {
		case "session", "lean", "select", "exec", "populate":
			current = inner
		default:
			return current
		}
	}
	return nil
}

// const account = await Account.findById(id), const row = await knex('accounts').first() and
// the like: one record read outside an evidenced transaction or lock, from an entity without an
// optimistic version column.
func unlockedReadLibrary(identifier *ast.Node, typeChecker *checker.Checker) *requestframework.ReadModifyWriteLibrary {
	record := declarationOfIdentifier(identifier, typeChecker)
	if record == nil {
		return nil
	}
	initializer := tsx.Unreparse(record.declaration.Initializer())
	if initializer == nil {
		return nil
	}
	read := chainBase(initializer)
	if read == nil {
		return nil
	}
	for _, argument := range tsx.Arguments(read) {
		if request.HasTransactionOption(tsx.Unreparse(argument), typeChecker) {
			return nil
		}
	}
	library := requestframework.ReadLibrary(initializer, read, record.destructuredFirst, typeChecker)
	if library == nil || requestframework.HasVersionColumn(identifier, typeChecker) {
		return nil
	}
	return library
}

func isUnlockedModelRead(identifier *ast.Node, typeChecker *checker.Checker) bool {
	return unlockedReadLibrary(identifier, typeChecker) != nil
}

// Kysely runs the callback through db.transaction().execute(async (trx) => ...).
func isTransactionCallbackCall(call *ast.Node) bool {
	name, _ := coresyntaxast.CalleeName(call, nil)
	switch name {
	case "transaction", "transactional", "withTransaction":
		return true
	}
	callee := requestframework.PropertyAccessCallee(call)
	if callee == nil || callee.Name().Text() != "execute" {
		return false
	}
	receiver := ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
	if !ast.IsCallExpression(receiver) {
		return false
	}
	receiverName, _ := coresyntaxast.CalleeName(receiver, nil)
	return receiverName == "transaction"
}

func transactionCallback(node *ast.Node) *ast.Node {
	callback := tsx.FindAncestor(node, ast.IsFunctionLike)
	if callback == nil {
		return nil
	}
	argument := callback
	for parent := tsx.Parent(argument); parent != nil && ast.SkipOuterExpressions(parent, ast.OEKAll) == callback; parent = tsx.Parent(argument) {
		argument = parent
	}
	call := tsx.Parent(argument)
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	for _, item := range tsx.Arguments(call) {
		if tsx.Unreparse(item) == argument && isTransactionCallbackCall(call) {
			return callback
		}
	}
	return nil
}

func sharesTransactionCallback(record, write *ast.Node, typeChecker *checker.Checker) bool {
	callback := transactionCallback(write)
	found := declarationOfIdentifier(record, typeChecker)
	if callback == nil || found == nil {
		return false
	}
	read := tsx.Unreparse(found.declaration.Initializer())
	return read != nil && transactionCallback(read) == callback
}

// account!.balance and account.balance both read the field of the variable account.
func receiverOf(access *ast.Node) *ast.Node {
	receiver := ast.SkipOuterExpressions(tsx.Unreparse(access.Expression()), ast.OEKAll)
	if ast.IsIdentifier(receiver) {
		return receiver
	}
	return nil
}

func fieldOfReadModel(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	access := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if _, known := coresyntaxast.StaticMemberName(access); !known {
		return nil
	}
	receiver := receiverOf(access)
	if receiver != nil && isUnlockedModelRead(receiver, typeChecker) {
		return access
	}
	return nil
}

func isNumberType(node *ast.Node, typeChecker *checker.Checker) bool {
	return typeChecker.GetTypeAtLocation(node).Flags()&(checker.TypeFlagsNumberLike|checker.TypeFlagsBigIntLike) != 0
}

func sameField(left, right *ast.Node, typeChecker *checker.Checker) bool {
	leftName, known := coresyntaxast.StaticMemberName(left)
	if !known {
		return false
	}
	if rightName, _ := coresyntaxast.StaticMemberName(right); leftName != rightName {
		return false
	}
	leftReceiver, rightReceiver := receiverOf(left), receiverOf(right)
	if leftReceiver == nil || rightReceiver == nil {
		return false
	}
	return typeChecker.GetSymbolAtLocation(leftReceiver) == typeChecker.GetSymbolAtLocation(rightReceiver)
}

// doc.balance - amount or amount + doc.balance: arithmetic on the field that was read.
func arithmeticOn(expression, field *ast.Node, typeChecker *checker.Checker) bool {
	value := requestframework.ComputedValue(expression, typeChecker)
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindPlusToken && binary.OperatorToken.Kind != ast.KindMinusToken {
		return false
	}
	for _, operand := range []*ast.Node{binary.Left, binary.Right} {
		access := ast.SkipOuterExpressions(tsx.Unreparse(operand), ast.OEKAll)
		if sameField(access, field, typeChecker) {
			return true
		}
	}
	return false
}

// incrementedField is the field of a read record that node increases or decreases. The operator is read first: resolving
// the record costs far more, and most expressions of a file are something else.
func incrementedField(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	switch node.Kind {
	case ast.KindPrefixUnaryExpression:
		prefix := node.AsPrefixUnaryExpression()
		if prefix.Operator == ast.KindPlusPlusToken || prefix.Operator == ast.KindMinusMinusToken {
			return fieldOfReadModel(tsx.Unreparse(prefix.Operand), typeChecker)
		}
	case ast.KindPostfixUnaryExpression:
		postfix := node.AsPostfixUnaryExpression()
		if postfix.Operator == ast.KindPlusPlusToken || postfix.Operator == ast.KindMinusMinusToken {
			return fieldOfReadModel(tsx.Unreparse(postfix.Operand), typeChecker)
		}
	case ast.KindBinaryExpression:
		binary := node.AsBinaryExpression()
		switch binary.OperatorToken.Kind {
		case ast.KindPlusEqualsToken, ast.KindMinusEqualsToken:
			return fieldOfReadModel(tsx.Unreparse(binary.Left), typeChecker)
		case ast.KindEqualsToken:
			field := fieldOfReadModel(tsx.Unreparse(binary.Left), typeChecker)
			if field != nil && arithmeticOn(tsx.Unreparse(binary.Right), field, typeChecker) {
				return field
			}
		}
	}
	return nil
}

// numericEdit is one change of a numeric field of a read record.
type numericEdit struct {
	node   *ast.Node
	record *ast.Node
}

// numericEdits holds the edits of a file in source order, so that each write of a long function looks its record up
// instead of walking everything before it.
type numericEdits struct {
	all      []numericEdit
	bySymbol map[*ast.Symbol][]numericEdit
}

var numericEditsKey = rule.NewKey[map[*ast.SourceFile]*numericEdits]("requestnode2.numeric-edits")

func numericEditsOf(file *ast.SourceFile, typeChecker *checker.Checker) *numericEdits {
	files := numericEditsKey.InChecker(typeChecker, func() map[*ast.SourceFile]*numericEdits {
		return map[*ast.SourceFile]*numericEdits{}
	})
	if known := files[file]; known != nil {
		return known
	}
	edits := &numericEdits{bySymbol: map[*ast.Symbol][]numericEdit{}}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		field := incrementedField(node, typeChecker)
		if field == nil || !isNumberType(field, typeChecker) {
			return
		}
		edit := numericEdit{node: node, record: receiverOf(field)}
		symbol := typeChecker.GetSymbolAtLocation(edit.record)
		edits.all = append(edits.all, edit)
		edits.bySymbol[symbol] = append(edits.bySymbol[symbol], edit)
	})
	files[file] = edits
	return edits
}

// editsBefore narrows edits to those in the function around write that start before it.
func editsBefore(write *ast.Node, edits []numericEdit) []numericEdit {
	scope := tsx.FindAncestor(write, ast.IsFunctionLike)
	if scope == nil {
		return nil
	}
	firstFrom := func(position int) int {
		index, _ := slices.BinarySearchFunc(edits, position, func(edit numericEdit, position int) int {
			return cmp.Compare(edit.node.Pos(), position)
		})
		return index
	}
	return edits[firstFrom(scope.Pos()):firstFrom(write.Pos())]
}

// em in const wallet = await em.findOne(Wallet, { id }): the manager whose unit of work loaded
// the record.
func readManager(record *ast.Node, typeChecker *checker.Checker) *ast.Node {
	found := declarationOfIdentifier(record, typeChecker)
	if found == nil {
		return nil
	}
	initializer := tsx.Unreparse(found.declaration.Initializer())
	if initializer == nil {
		return nil
	}
	read := chainBase(initializer)
	if read == nil {
		return nil
	}
	callee := requestframework.PropertyAccessCallee(read)
	if callee == nil {
		return nil
	}
	return tsx.Unreparse(callee.Expression())
}

// The records a save-style call writes back: account.save() writes account, repository.save(account) and
// em.persistAndFlush(account) write their arguments.
func savedRecords(callee, call *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	receiver := ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
	if callee.Name().Text() == "save" && ast.IsIdentifier(receiver) && isUnlockedModelRead(receiver, typeChecker) {
		return []*ast.Node{receiver}
	}
	if !requestframework.IsEntityWrite(callee, typeChecker) {
		return nil
	}
	var records []*ast.Node
	for _, argument := range requestframework.SavedEntityArguments(call) {
		record := tsx.Unreparse(argument)
		if ast.IsIdentifier(record) && isUnlockedModelRead(record, typeChecker) {
			records = append(records, record)
		}
	}
	return records
}

// flushesEditedRecord: MikroORM's em.flush() writes every record it loaded.
func flushesEditedRecord(call, callee *ast.Node, typeChecker *checker.Checker) bool {
	flushed := requestframework.FlushedLibrary(callee, typeChecker)
	if flushed == nil {
		return false
	}
	edits := numericEditsOf(ast.GetSourceFileOfNode(call), typeChecker)
	return slices.ContainsFunc(editsBefore(call, edits.all), func(edit numericEdit) bool {
		return unlockedReadLibrary(edit.record, typeChecker) == flushed &&
			requestframework.SameManager(readManager(edit.record, typeChecker), tsx.Unreparse(callee.Expression()), typeChecker) &&
			!sharesTransactionCallback(edit.record, call, typeChecker)
	})
}

func checkSavedAfterNumericEdit(call, callee *ast.Node, context *rule.Context) bool {
	for _, record := range savedRecords(callee, call, context.Checker) {
		edits := numericEditsOf(ast.GetSourceFileOfNode(call), context.Checker)
		edited := editsBefore(call, edits.bySymbol[context.Checker.GetSymbolAtLocation(record)])
		if len(edited) > 0 && !sharesTransactionCallback(record, call, context.Checker) {
			return true
		}
	}
	return flushesEditedRecord(call, callee, context.Checker)
}

// A PostgreSQL transaction can use READ COMMITTED. A second argument may
// supply stronger isolation, and the read check already excludes row locks.
func plainDrizzleTransaction(write *ast.Node, typeChecker *checker.Checker) bool {
	callback := transactionCallback(write)
	if callback == nil {
		return false
	}
	call := tsx.Parent(callback)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 {
		return false
	}
	transaction := requestframework.PropertyAccessCallee(call)
	update := requestframework.PropertyAccessCallee(write)
	return transaction != nil && update != nil && requestsequelize.IsPostgresTransactionWrite(transaction.Name(), update.Name(), typeChecker)
}

// { balance: row.balance - amount } writes back arithmetic on the same numeric field it read; a
// value derived into another column ({ previousBalance: row.balance - amount }) loses nothing. An
// untyped row (plain Knex) counts when the other operand is a number.
func arithmeticRaceMessage(property, write *ast.Node, typeChecker *checker.Checker) string {
	name := property.Name()
	if !ast.IsIdentifier(name) && !ast.IsStringLiteral(name) {
		return ""
	}
	value := requestframework.WrittenValue(property, typeChecker)
	if !ast.IsBinaryExpression(value) {
		return ""
	}
	binary := value.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindPlusToken && binary.OperatorToken.Kind != ast.KindMinusToken {
		return ""
	}
	for _, operands := range [2][2]*ast.Node{{binary.Left, binary.Right}, {binary.Right, binary.Left}} {
		field := fieldOfReadModel(tsx.Unreparse(operands[0]), typeChecker)
		if field == nil {
			continue
		}
		if fieldName, _ := coresyntaxast.StaticMemberName(field); name.Text() != fieldName {
			continue
		}
		if !isNumberType(field, typeChecker) && !(requestframework.IsAnyType(field, typeChecker) && isNumberType(tsx.Unreparse(operands[1]), typeChecker)) {
			continue
		}
		record := receiverOf(field)
		if record == nil || !sharesTransactionCallback(record, write, typeChecker) {
			return raceMessage
		}
		if plainDrizzleTransaction(write, typeChecker) {
			return drizzleRaceMessage
		}
	}
	return ""
}

// Account.updateOne({ _id }, { balance: account.balance - amount }): the new value is computed
// from the read.
func checkWriteFromReadValue(call, callee *ast.Node, context *rule.Context) string {
	index, ok := requestframework.WrittenValueIndex(callee, context.Checker)
	arguments := tsx.Arguments(call)
	if !ok || index >= len(arguments) {
		return ""
	}
	for _, property := range requestframework.WrittenProperties(tsx.Unreparse(arguments[index])) {
		if message := arithmeticRaceMessage(property, call, context.Checker); message != "" {
			return message
		}
	}
	return ""
}

const drizzleRaceMessage = "This transaction writes a value computed from an earlier read. At READ COMMITTED, concurrent writers can overwrite each other. Use an atomic SQL update or lock the row before reading it."

const raceMessage = "A numeric field is read from the database, changed in JavaScript, and written back outside a transaction, so two concurrent requests can both start from the same value and one update is lost. Use an atomic update (`$inc`, `increment`, `UPDATE ... SET col = col - $1 WHERE col >= $1`) or lock the row inside a transaction."
const redisRaceMessage = "A Redis value is read, changed in JavaScript, and written back, so two concurrent requests can both start from the same value and one update is lost. Use `INCRBY`, `INCRBYFLOAT` or `HINCRBY`, or guard the read with `WATCH` and write inside `MULTI`."

func checkCheckThenUpdateRace(call *ast.Node, context *rule.Context) {
	callee := requestframework.PropertyAccessCallee(call)
	if callee == nil {
		return
	}
	var message string
	if requestframework.MayWriteRecord(callee.Name().Text()) {
		if checkSavedAfterNumericEdit(call, callee, context) {
			message = raceMessage
		} else {
			message = checkWriteFromReadValue(call, callee, context)
		}
	}
	// Redis commands are case-insensitive and need at least a key and a value.
	if message == "" && len(call.Arguments()) >= 2 && requestframework.IsRedisReadModifyWrite(call, context.Checker) {
		message = redisRaceMessage
	}
	if message == "" {
		return
	}
	reason := ""
	if message == drizzleRaceMessage {
		reason = "Check the configured isolation level and any write guards before changing the transaction."
	} else if requestsources.EnclosingRequestHandler(call) == nil {
		reason = "Not inside a request handler, so concurrent writers may not exist; confirm before changing."
	}
	context.Report(call, "check-then-update-race", message, reason, nil)
}

// CheckBackendMasteryCall is exported from the TS as `check`.
func CheckBackendMasteryCall(call *ast.Node, context *rule.Context) {
	checkSequentialHttp(call, context)
	if requestnode.IsTestSource(context.FS(), ast.GetSourceFileOfNode(call).FileName()) {
		return
	}
	checkSelectStar(call, context)
	requestsequelize.CheckBuilderSelectStar(call, context)
	checkCheckThenUpdateRace(call, context)
	queryloopsrequest.CheckPaymentIdempotency(call, context)
	queryloopsrequest.CheckRawHttpPaymentIdempotency(call, context)
	requestwebhook.CheckWebhookRules(call, performanceContext(context))
}
