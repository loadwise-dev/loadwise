package queryloopsrequest

import (
	"maps"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopstransaction"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type enclosingTransaction = evidencefrontendseo.EnclosingTransaction

// A write found in an awaited chain, with what it needs to be proven outside the transaction.
type libraryWrite struct {
	library *queryloopstransaction.TransactionLibrary
	// Builder libraries are instance-bound: only a write on the transaction's own handle escapes it.
	sameHandle bool
	label      string
}

const libraryTransactionEscapeRuleID = "orm-transaction-client-escape"

// Write methods by package, with the argument index of the options that carry the session or
// transaction (-1 when the transaction binds through the chain instead).
func writeMethod(library, method string) (int, bool) {
	switch library {
	case "Knex":
		switch method {
		case "insert", "update", "del", "delete", "upsert", "increment", "decrement", "truncate":
			return -1, true
		}
	case "Objection":
		switch method {
		case "insert", "insertAndFetch", "insertGraph", "insertGraphAndFetch", "upsertGraph",
			"upsertGraphAndFetch", "update", "updateAndFetch", "updateAndFetchById", "patch",
			"patchAndFetch", "patchAndFetchById", "delete", "deleteById", "relate", "unrelate":
			return -1, true
		}
	case "Drizzle":
		switch method {
		case "insert", "update", "delete":
			return -1, true
		}
	case "Kysely":
		switch method {
		case "insertInto", "replaceInto", "updateTable", "deleteFrom", "mergeInto":
			return -1, true
		}
	case "Sequelize":
		switch method {
		case "create", "bulkCreate", "update", "upsert", "increment", "decrement":
			return 1, true
		case "destroy", "restore", "findOrCreate":
			return 0, true
		}
	case "Mongoose", "MongoDB":
		switch method {
		case "create", "findByIdAndDelete":
			return 1, library == "Mongoose"
		case "findByIdAndUpdate":
			return 2, library == "Mongoose"
		case "insertOne":
			return 1, library == "MongoDB"
		case "insertMany", "deleteOne", "deleteMany", "findOneAndDelete", "bulkWrite":
			return 1, true
		case "updateOne", "updateMany", "replaceOne", "findOneAndUpdate", "findOneAndReplace":
			return 2, true
		}
	}
	return 0, false
}

// Chain steps that bind a query to a connection, transaction or session the rule cannot follow.
func bindingStep(call *ast.Node) bool {
	name, _ := queryloopstransaction.MethodName(call)
	switch name {
	case "transacting", "session", "bindKnex", "bindTransaction", "connection":
		return true
	}
	return false
}

func libraryFix(library string) string {
	switch library {
	case "Knex":
		return "Run it on the transaction instead (`trx(table)` or `.transacting(trx)`)."
	case "Objection":
		return "Pass the transaction to the query: `Model.query(trx)`."
	case "Drizzle":
		return "Run it through the transaction the callback receives (`tx.insert(...)`)."
	case "Kysely":
		return "Run it through the transaction the callback receives (`trx.insertInto(...)`)."
	case "postgres.js":
		return "Use the `sql` that `begin()` passes to the callback."
	case "Sequelize":
		return "Pass the transaction in the options: `{ transaction: t }`."
	case "Mongoose", "MongoDB":
		return "Pass the session in the options: `{ session }`."
	case "pg":
		return "Run it on the client that ran `BEGIN`."
	case "mysql2":
		return "Run it on the connection that ran `beginTransaction()`."
	}
	return "undefined"
}

func chainCalls(node *ast.Node) []*ast.Node {
	var calls []*ast.Node
	for current := transactionUnwrap(node); ; current = transactionUnwrap(current.Expression()) {
		if ast.IsCallExpression(current) {
			calls = append(calls, current)
		} else if !ast.IsPropertyAccessExpression(current) && !ast.IsElementAccessExpression(current) {
			return calls
		}
	}
}

// undefined, null or void 0: a binding that binds nothing.
func isEmptyValue(node *ast.Node, typeChecker *checker.Checker) bool {
	if node == nil {
		return true
	}
	value := transactionUnwrap(node)
	if value.Kind == ast.KindNullKeyword || ast.IsVoidExpression(value) {
		return true
	}
	if !ast.IsIdentifier(value) || value.Text() != "undefined" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	return symbol == nil || len(symbol.Declarations) == 0 || queryloopstransaction.IsAmbient(value, typeChecker)
}

func hasOptionsBinding(call *ast.Node, optionsIndex int, typeChecker *checker.Checker) bool {
	options := astkit.Argument(call, optionsIndex)
	if options == nil {
		return false
	}
	literal := transactionUnwrap(options)
	// Options built elsewhere can carry the transaction.
	if !ast.IsObjectLiteralExpression(literal) {
		return true
	}
	for _, key := range []string{"transaction", "session"} {
		property, unknown := coresyntaxast.EffectiveProperty(literal, key, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if !unknown {
			if property != nil && (!ast.IsPropertyAssignment(property) || !isEmptyValue(property.Initializer(), typeChecker)) {
				return true
			}
			continue
		}
		if maySupplyKey(literal, key, typeChecker) {
			return true
		}
	}
	return false
}

// A dynamic key or opaque spread can still supply the binding. An empty value cannot.
func maySupplyKey(literal *ast.Node, key string, typeChecker *checker.Checker) bool {
	for _, candidate := range literal.Properties() {
		if ast.IsSpreadAssignment(candidate) {
			return true
		}
		if ast.IsPropertyAssignment(candidate) && isEmptyValue(candidate.Initializer(), typeChecker) {
			continue
		}
		if candidate.Name() == nil {
			continue
		}
		candidateName, known := queryloopstransaction.PropertyKey(candidate.Name())
		if !known || candidateName == key {
			return true
		}
	}
	return false
}

func sqlText(argument *ast.Node) (string, bool) {
	if argument != nil && ast.IsStringLiteralLike(argument) {
		return argument.Text(), true
	}
	return "", false
}

// The SQL a postgres.js template runs, with each interpolation as a placeholder.
func templateSql(node *ast.Node) string {
	template := node.AsTaggedTemplateExpression().Template
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		return template.Text()
	}
	expression := template.AsTemplateExpression()
	var sql strings.Builder
	sql.WriteString(expression.Head.Text())
	for _, span := range expression.TemplateSpans.Nodes {
		sql.WriteString("$1")
		sql.WriteString(span.AsTemplateSpan().Literal.Text())
	}
	return sql.String()
}

var sqlWhitespace = jsre.MustCompile(`\s+`, "")

func templateWrite(node *ast.Node, typeChecker *checker.Checker) *libraryWrite {
	library := queryloopstransaction.LibraryOf(node, typeChecker)
	if library == nil || library.Name != "postgres.js" {
		return nil
	}
	sql := templateSql(node)
	if !queryloopstransaction.IsWriteSql(sql, false) {
		return nil
	}
	tag := tsx.Unreparse(node.AsTaggedTemplateExpression().Tag)
	label := tsx.Text(ast.GetSourceFileOfNode(tag), tag) + "`" + sqlWhitespace.Split(jskit.Trim(sql))[0] + " ...`"
	return &libraryWrite{library, true, label}
}

// The library write an awaited chain runs, if every step that could bind it is visible.
func chainWrite(node *ast.Node, typeChecker *checker.Checker) *libraryWrite {
	calls := chainCalls(node)
	// Final steps that only render the statement, so nothing runs on the connection.
	outerName, _ := queryloopstransaction.MethodName(node)
	switch outerName {
	case "compile", "toSQL", "toQuery", "toString":
		return nil
	}
	// The first binding step in this outermost-first list is the final one in execution order.
	if index := slices.IndexFunc(calls, bindingStep); index >= 0 && !isEmptyValue(astkit.Argument(calls[index], 0), typeChecker) {
		return nil
	}
	for _, call := range calls {
		name, known := queryloopstransaction.MethodName(call)
		if !known {
			continue
		}
		library := queryloopstransaction.LibraryOf(call, typeChecker)
		if name == "" || library == nil {
			continue
		}
		if library.Name == "pg" || library.Name == "mysql2" {
			sql, literal := sqlText(astkit.Argument(call, 0))
			mysql := library.Name == "mysql2"
			if (name != "query" && !(mysql && name == "execute")) || !literal || !queryloopstransaction.IsWriteSql(sql, mysql) {
				return nil
			}
			target := transactionUnwrap(call.Expression())
			return &libraryWrite{library, false, tsx.Text(ast.GetSourceFileOfNode(target), target) + "()"}
		}
		optionsIndex, known := writeMethod(library.Name, name)
		if !known {
			continue
		}
		if optionsIndex >= 0 && hasOptionsBinding(call, optionsIndex, typeChecker) {
			return nil
		}
		// An Objection query is bound by the transaction passed to Model.query(trx).
		if library.Name == "Objection" && !slices.ContainsFunc(calls, func(step *ast.Node) bool {
			method, _ := queryloopstransaction.MethodName(step)
			return method == "query" && len(tsx.Arguments(step)) == 0
		}) {
			return nil
		}
		sameHandle := library.Name == "Knex" || library.Name == "Drizzle" || library.Name == "Kysely" || library.Name == "postgres.js"
		target := transactionUnwrap(call.Expression())
		return &libraryWrite{library, sameHandle, tsx.Text(ast.GetSourceFileOfNode(target), target) + "()"}
	}
	return nil
}

// The declaration a chain's root identifier binds to, as a stable key.
func rootBinding(expression *ast.Node, typeChecker *checker.Checker) string {
	root := transactionUnwrap(expression)
	for ast.IsCallExpression(root) || ast.IsPropertyAccessExpression(root) || ast.IsElementAccessExpression(root) || ast.IsTaggedTemplateExpression(root) {
		if ast.IsTaggedTemplateExpression(root) {
			root = transactionUnwrap(root.AsTaggedTemplateExpression().Tag)
		} else {
			root = transactionUnwrap(root.Expression())
		}
	}
	if root.Kind == ast.KindThisKeyword {
		return "this"
	}
	if !ast.IsIdentifier(root) {
		return ""
	}
	symbol := typeChecker.GetSymbolAtLocation(root)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return ""
	}
	declaration := symbol.Declarations[0]
	file := ast.GetSourceFileOfNode(declaration)
	return file.FileName() + ":" + jskit.NumberToString(float64(tsx.UTF16Offset(file.Text(), declaration.Pos())))
}

// Equal handle text is not enough: const db = tx inside the callback names the transaction db.
func sameRootBinding(write, opener *ast.Node, typeChecker *checker.Checker) bool {
	binding := rootBinding(write, typeChecker)
	return binding != "" && binding == rootBinding(opener, typeChecker)
}

func isClassReference(expression *ast.Node, typeChecker *checker.Checker) bool {
	root := transactionUnwrap(expression)
	for ast.IsPropertyAccessExpression(root) || ast.IsCallExpression(root) {
		root = transactionUnwrap(root.Expression())
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(root)
	return symbol != nil && len(symbol.Declarations) > 0 && ast.IsClassDeclaration(symbol.Declarations[0])
}

// A transaction is bound to its callback parameters, its unmanaged client, or its session.
func transactionBindings(chain []enclosingTransaction, typeChecker *checker.Checker) map[*ast.Symbol]bool {
	bindings := make(map[*ast.Symbol]bool)
	for _, transaction := range chain {
		if transaction.ClientBinding != nil {
			bindings[transaction.ClientBinding] = true
		}
		if transaction.Callback != nil {
			addParameterBindings(bindings, transaction.Callback, typeChecker)
		}
		opener := transaction.Opener
		callee := transactionUnwrap(opener.Expression())
		method, _ := queryloopstransaction.MethodName(opener)
		if method != "withTransaction" || !ast.IsPropertyAccessExpression(callee) {
			continue
		}
		session := transactionUnwrap(callee.Expression())
		if ast.IsIdentifier(session) {
			if binding := sharedmisc.SymbolOf(session, typeChecker); binding != nil {
				bindings[binding] = true
			}
		}
	}
	return bindings
}

func addParameterBindings(bindings map[*ast.Symbol]bool, callback *ast.Node, typeChecker *checker.Checker) {
	for _, parameter := range tsx.Parameters(callback) {
		if !ast.IsIdentifier(parameter.Name()) {
			continue
		}
		if binding := sharedmisc.SymbolOf(parameter.Name(), typeChecker); binding != nil {
			bindings[binding] = true
		}
	}
}

func libraryTransactionEscapeMessage(write *libraryWrite, transactionLibrary *queryloopstransaction.TransactionLibrary, client *string) string {
	handle := "the transaction"
	if client != nil && *client != "" {
		handle = "the transaction's `" + *client + "`"
	}
	return "Awaiting `" + write.label + "` inside a " + transactionLibrary.Name + " transaction writes through " + write.library.Name + " without " + handle + ", so it runs outside the transaction on another pooled connection or session. It is not rolled back when the transaction fails, it can wait on rows the transaction has locked, and each request holds two connections. " + libraryFix(write.library.Name)
}

// Where the node sits in the caller: a named callback body runs at the transaction call that passes
// it, not at the body's declaration position, so its parents are checked at that invocation. An
// inline callback is part of the opening call, so its own position already orders it in the caller.
func coverageNode(innermost enclosingTransaction, node *ast.Node) *ast.Node {
	callback, opener := innermost.Callback, innermost.Opener
	if callback == nil {
		return node
	}
	file := ast.GetSourceFileOfNode(opener)
	if file == ast.GetSourceFileOfNode(callback) && tsx.Start(file, opener) <= tsx.Start(file, callback) && callback.End() <= opener.End() {
		return node
	}
	return opener
}

// The transaction paths around a node and the ones they nest in as savepoints, innermost first. A
// transaction whose unmanaged range already ended before the node does not nest it: committing an
// alias ends the transaction it captured, not a later one that the same binding was assigned.
func transactionChains(innermost enclosingTransaction, node *ast.Node, typeChecker *checker.Checker) [][]enclosingTransaction {
	var chains [][]enclosingTransaction
	var extend func([]enclosingTransaction, map[*ast.Node]bool, *ast.Node)
	extend = func(chain []enclosingTransaction, visited map[*ast.Node]bool, child *ast.Node) {
		current := chain[len(chain)-1]
		covered := coverageNode(current, child)
		var parents []enclosingTransaction
		for _, parent := range evidencefrontendseo.EnclosingTransactions(current.Opener, typeChecker) {
			if !visited[parent.Opener] && stillCovers(covered, parent) {
				parents = append(parents, parent)
			}
		}
		if len(parents) == 0 {
			chains = append(chains, chain)
			return
		}
		for _, parent := range parents {
			nextVisited := maps.Clone(visited)
			nextVisited[parent.Opener] = true
			extend(append(slices.Clone(chain), parent), nextVisited, covered)
		}
	}
	extend([]enclosingTransaction{innermost}, map[*ast.Node]bool{innermost.Opener: true}, node)
	return chains
}

// An unmanaged range holds the node only while it is open: not after its end, and not in a stretch
// that a commit on another branch already closed.
func stillCovers(node *ast.Node, transaction enclosingTransaction) bool {
	span := transaction.Span
	if span == nil {
		return true
	}
	file := ast.GetSourceFileOfNode(node)
	if file != ast.GetSourceFileOfNode(transaction.Opener) {
		return false
	}
	position := tsx.Start(file, node)
	return span.Start <= position && node.End() <= span.End && !slices.ContainsFunc(span.Committed, func(committed evidencefrontendseo.TransactionRange) bool {
		return committed.From <= position && node.End() <= committed.To
	})
}

// A builder write runs on the handle of one of the transactions it sits in, not on that transaction.
func runsOnOpenerHandle(node *ast.Node, chain []enclosingTransaction, typeChecker *checker.Checker) bool {
	writeHandles := queryloopstransaction.HandleTexts(node)
	for _, transaction := range chain {
		openerHandles := queryloopstransaction.HandleTexts(transaction.Opener)
		if slices.ContainsFunc(writeHandles, func(text string) bool { return slices.Contains(openerHandles, text) }) && sameRootBinding(node, transaction.Opener, typeChecker) {
			return true
		}
	}
	return false
}

// Recording a Sequelize transaction's string ID in a row does not pass its client.
// Leave spreads, computed keys, wrappers and other references to the usual binding check.
func recordsTransactionID(call, row *ast.Node, bindings map[*ast.Symbol]bool, typeChecker *checker.Checker) bool {
	method, _ := queryloopstransaction.MethodName(call)
	if (method != "create" && method != "update" && method != "upsert") || !ast.IsObjectLiteralExpression(row) {
		return false
	}
	found := false
	for _, property := range row.Properties() {
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		value := transactionUnwrap(property.Initializer())
		if !evidencefrontendseo.Mentions(value, bindings, typeChecker) {
			continue
		}
		if !ast.IsPropertyAccessExpression(value) || value.Name().Text() != "id" ||
			!ast.IsIdentifier(value.Expression()) || typeChecker.GetTypeAtLocation(value).Flags()&checker.TypeFlagsStringLike == 0 {
			return false
		}
		found = true
	}
	return found
}

// Overridden binding steps (such as .session(session).session(null)) do not bind the write.
func mentionsActiveBinding(node *ast.Node, library string, bindings map[*ast.Symbol]bool, typeChecker *checker.Checker) bool {
	if ast.IsTaggedTemplateExpression(node) {
		return evidencefrontendseo.Mentions(node, bindings, typeChecker)
	}
	for _, call := range chainCalls(node) {
		if bindingStep(call) {
			continue
		}
		for index, argument := range tsx.Arguments(call) {
			if !evidencefrontendseo.Mentions(tsx.Unreparse(argument), bindings, typeChecker) {
				continue
			}
			if index == 0 && call == node && library == "Sequelize" &&
				recordsTransactionID(call, transactionUnwrap(argument), bindings, typeChecker) {
				continue
			}
			return true
		}
	}
	return evidencefrontendseo.Mentions(rootExpression(node), bindings, typeChecker)
}

func rootExpression(expression *ast.Node) *ast.Node {
	root := transactionUnwrap(expression)
	for ast.IsCallExpression(root) || ast.IsPropertyAccessExpression(root) || ast.IsElementAccessExpression(root) {
		root = transactionUnwrap(root.Expression())
	}
	return root
}

// Sequelize fills an absent or undefined transaction from CLS. An explicit
// null opts out, even when the surrounding transaction supplies a client.
func disablesSequelizeCLS(call *ast.Node, typeChecker *checker.Checker) bool {
	method, _ := queryloopstransaction.MethodName(call)
	index, known := writeMethod("Sequelize", method)
	if !known || slices.ContainsFunc(tsx.Arguments(call), ast.IsSpreadElement) {
		return false
	}
	if library := queryloopstransaction.LibraryOf(call, typeChecker); library == nil || library.Name != "Sequelize" {
		return false
	}
	options := astkit.Argument(call, index)
	if options == nil {
		return false
	}
	literal := transactionUnwrap(options)
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	property, unknown := coresyntaxast.EffectiveProperty(literal, "transaction", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	return !unknown && property != nil && property.Parent == literal && ast.IsPropertyAssignment(property) &&
		transactionUnwrap(property.Initializer()).Kind == ast.KindNullKeyword
}

func escapesOnChain(node *ast.Node, write *libraryWrite, rawChain []enclosingTransaction, context *rule.Context) bool {
	typeChecker := context.Checker
	var chain []enclosingTransaction
	for _, enclosing := range rawChain {
		if library := queryloopstransaction.LibraryOf(enclosing.Opener, typeChecker); library != nil && library.Family == write.library.Family {
			chain = append(chain, enclosing)
		}
	}
	bindings := transactionBindings(chain, typeChecker)
	if len(bindings) > 0 && mentionsActiveBinding(node, write.library.Name, bindings, typeChecker) {
		return false
	}
	if write.sameHandle {
		if !runsOnOpenerHandle(node, chain, typeChecker) {
			return false
		}
	} else if !evidencefrontendseo.IsSharedReceiver(node, typeChecker) && !isClassReference(node, typeChecker) {
		return false
	}
	// The package default's setting does not route a separate Mongoose instance's writes.
	if write.library.Name == "Mongoose" {
		expressions := []*ast.Node{node}
		for _, transaction := range chain {
			expressions = append(expressions, transaction.Opener)
		}
		if queryloopstransaction.UsesSeparateMongooseInstance(expressions, typeChecker) {
			return true
		}
	}
	return !queryloopstransaction.IsContextRouted(write.library.Name, context, ast.GetSourceFileOfNode(node)) ||
		(write.library.Name == "Sequelize" && disablesSequelizeCLS(node, typeChecker))
}

func escapingTransaction(node *ast.Node, write *libraryWrite, transactions []enclosingTransaction, context *rule.Context) (enclosingTransaction, *queryloopstransaction.TransactionLibrary) {
	typeChecker := context.Checker
	for _, transaction := range transactions {
		if transaction.BeforeHandlerRollback {
			continue
		}
		library := queryloopstransaction.LibraryOf(transaction.Opener, typeChecker)
		if library == nil || write.library.Family != library.Family {
			continue
		}
		for _, chain := range transactionChains(transaction, node, typeChecker) {
			if escapesOnChain(node, write, chain, context) {
				return transaction, library
			}
		}
	}
	return enclosingTransaction{}, nil
}

func CheckLibraryTransactionEscape(node *ast.Node, context *rule.Context) {
	if sharedmisc.TestPathKindInProjectOf(context, ast.GetSourceFileOfNode(node).FileName(), func(file string) string { return requestnode.TestRelativePath(context.FS(), file) }) != sharedmisc.TestPathNone {
		return
	}
	// Most awaited calls run outside a transaction, so that is ruled out before resolving the chain.
	// A write in a catch or finally block before the rollback is often meant to outlive it.
	transactions := evidencefrontendseo.AwaitedTransactions(node, context.Checker)
	if len(transactions) == 0 {
		return
	}
	var write *libraryWrite
	var reportNode *ast.Node
	if ast.IsTaggedTemplateExpression(node) {
		write = templateWrite(node, context.Checker)
		reportNode = tsx.Unreparse(node.AsTaggedTemplateExpression().Tag)
	} else {
		write = chainWrite(node, context.Checker)
		reportNode = tsx.Unreparse(node.Expression())
	}
	if write == nil {
		return
	}
	transaction, library := escapingTransaction(node, write, transactions, context)
	if library == nil {
		return
	}
	context.Report(reportNode, libraryTransactionEscapeRuleID, libraryTransactionEscapeMessage(write, library, transaction.Client), "", nil)
}
