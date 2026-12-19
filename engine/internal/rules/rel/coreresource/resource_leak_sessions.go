// Port of lib/reliability/resource-leak-sessions.ts.

// Database connections held by something other than a pool checkout, for `db-pool-client-not-released`: unmanaged
// transactions (Knex, Sequelize, Kysely), postgres.js reserved connections and MongoDB sessions. Each holds a pooled
// connection or server session until its owner ends it, so the leak analysis in resource-leaks.ts applies unchanged.
package coreresource

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/rel"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	sharedresource "github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// sessionCheckoutInfo is the TS interface `SessionCheckout`.
type sessionCheckoutInfo struct {
	releaseMethods *jskit.Set[string]
	what           string
	consequence    string
	remedy         string
	// What to do when the release can be skipped by an early return or error.
	bypassRemedy string
	// A use that keeps ownership with this code, such as passing the transaction in query options.
	borrows func(reference *ast.Node, container *ast.Node) bool
}

// transactionEnd of resource-leak-sessions.ts (pg-integrity.ts declares its own `transactionEnd`).
func resourceLeakSessionsTransactionEnd() *jskit.Set[string] {
	return jskit.NewSet("commit", "rollback")
}

// transactionMessage is the object the TS spreads into each transaction checkout; the callers add `what` and `borrows`.
func transactionMessage() sessionCheckoutInfo {
	return sessionCheckoutInfo{
		releaseMethods: resourceLeakSessionsTransactionEnd(),
		consequence:    "its connection stays checked out with the transaction open and the pool can run out of connections",
		remedy:         "Commit it on success and roll it back in a catch or finally block.",
		bypassRemedy:   "Roll it back in a catch or finally block so every path ends the transaction.",
	}
}

// The call a checkout is made with: `await knex.transaction()` gives `knex.transaction()`. Nil where the TS returns
// undefined.
func checkoutCall(initializer *ast.Node) *ast.Node {
	target := initializer
	if ast.IsAwaitExpression(initializer) {
		target = tsx.Unreparse(initializer.Expression())
	}
	call := sharedmisc.UnwrapExpression(target)
	if ast.IsCallExpression(call) {
		return call
	}
	return nil
}

// DeclaredIn: `call` is a CallExpression or NewExpression.
func DeclaredIn(call *ast.Node, typeChecker *checker.Checker, packages []string) bool {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	path, ok := coresyntaxast.ModulePathOf(signature.Declaration())
	return ok && slices.ContainsFunc(packages, func(name string) bool { return strings.HasPrefix(path, name+"/") })
}

// `transaction()` and `transaction({ isolationLevel })` start an unmanaged transaction; a callback makes it managed.
func startsUnmanagedTransaction(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return true
	}
	return len(arguments) == 1 && ast.IsObjectLiteralExpression(sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0])))
}

func outerReference(reference *ast.Node) *ast.Node {
	node := reference
	for ast.IsParenthesizedExpression(tsx.Parent(node)) || ast.IsNonNullExpression(tsx.Parent(node)) {
		node = tsx.Parent(node)
	}
	return node
}

// isArgumentOf is `call.arguments.some((argument) => argument === node)`.
func isArgumentOf(call *ast.Node, node *ast.Node) bool {
	return anyNode(tsx.Arguments(call), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == node })
}

// `trx('users')` and “reserved`select 1` “ query through the connection without giving it away.
func queriesThrough(reference *ast.Node) bool {
	node := outerReference(reference)
	parent := tsx.Parent(node)
	return (ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == node) ||
		(ast.IsTaggedTemplateExpression(parent) && tsx.Unreparse(parent.AsTaggedTemplateExpression().Tag) == node)
}

// `{ transaction: t }` or `{ session }` in a call's options, or `.transacting(trx)` / `.session(session)`.
func passedAsOption(
	reference *ast.Node,
	optionNames map[string]bool,
	methods map[string]bool,
	typeChecker *checker.Checker,
	packages []string,
) bool {
	node := outerReference(reference)
	parent := tsx.Parent(node)
	if ast.IsCallExpression(parent) && isArgumentOf(parent, node) {
		method, hasMethod := coresyntaxast.CalleeName(parent, nil)
		return hasMethod && methods[method] && ast.IsPropertyAccessExpression(tsx.Unreparse(parent.Expression()))
	}
	var property *ast.Node
	if ast.IsShorthandPropertyAssignment(parent) || (ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == node) {
		property = parent
	}
	if property == nil || !ast.IsIdentifier(property.Name()) || !optionNames[property.Name().Text()] {
		return false
	}
	options := tsx.Parent(property)
	call := tsx.Parent(options)
	return ast.IsCallExpression(call) &&
		anyNode(tsx.Arguments(call), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == options }) &&
		ast.IsPropertyAccessExpression(sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))) &&
		DeclaredIn(call, typeChecker, packages)
}

// A use inside a nested function belongs to whoever runs that function, except a callback the session runs itself
// (`session.withTransaction(async () => ...)`), which finishes before that call settles.
func runsInPlace(reference *ast.Node, container *ast.Node, ownCallbacks map[string]bool) bool {
	for current := tsx.Parent(reference); current != nil && current != container; current = tsx.Parent(current) {
		if !ast.IsFunctionLike(current) {
			continue
		}
		callback := outerReference(current)
		call := tsx.Parent(callback)
		if !ast.IsCallExpression(call) || !isArgumentOf(call, callback) {
			return false
		}
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
		if !ast.IsPropertyAccessExpression(callee) || !ownCallbacks[callee.Name().Text()] {
			return false
		}
		receiver := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
		if !ast.IsIdentifier(receiver) || receiver.Text() != reference.Text() {
			return false
		}
	}
	return true
}

// borrowing's `ownCallbacks` default is an empty set.
func borrowing(isBorrow func(reference *ast.Node) bool, ownCallbacks map[string]bool) func(reference *ast.Node, container *ast.Node) bool {
	return func(reference *ast.Node, container *ast.Node) bool {
		return runsInPlace(reference, container, ownCallbacks) && isBorrow(reference)
	}
}

var knexPackages = []string{"knex"}
var sequelizePackages = []string{"sequelize", "@sequelize/core"}
var mongoPackages = []string{"mongodb", "mongoose"}
var noOptions = map[string]bool{}
var knexMethods = map[string]bool{"transacting": true}
var sequelizeOptions = map[string]bool{"transaction": true}
var sessionOptions = map[string]bool{"session": true}
var sessionMethods = map[string]bool{"session": true, "$session": true}
var sessionCallbacks = map[string]bool{"withTransaction": true}

// noMethods of resource-leak-sessions.ts (resource-leak-acquisitions.ts declares its own `noMethods`).
var resourceLeakSessionsNoMethods = map[string]bool{}

// The checkout functions return nil where the TS returns undefined.
func knexTransaction(call *ast.Node, typeChecker *checker.Checker) *sessionCheckoutInfo {
	if !startsUnmanagedTransaction(call) || !DeclaredIn(call, typeChecker, knexPackages) {
		return nil
	}
	checkout := transactionMessage()
	checkout.what = "an unmanaged Knex transaction"
	checkout.borrows = borrowing(func(reference *ast.Node) bool {
		return queriesThrough(reference) || passedAsOption(reference, noOptions, knexMethods, typeChecker, knexPackages)
	}, map[string]bool{})
	return &checkout
}

func sequelizeTransaction(call *ast.Node, typeChecker *checker.Checker) *sessionCheckoutInfo {
	if !startsUnmanagedTransaction(call) || !DeclaredIn(call, typeChecker, sequelizePackages) {
		return nil
	}
	checkout := transactionMessage()
	checkout.what = "an unmanaged Sequelize transaction"
	checkout.borrows = borrowing(func(reference *ast.Node) bool {
		return passedAsOption(reference, sequelizeOptions, resourceLeakSessionsNoMethods, typeChecker, sequelizePackages)
	}, map[string]bool{})
	return &checkout
}

// transactionExecution returns nil where the TS returns undefined.
func transactionExecution(call *ast.Node) *ast.Node {
	if !ast.IsCallExpression(call) {
		return nil
	}
	name, _ := coresyntaxast.CalleeName(call, nil)
	if !resourceLeakSessionsTransactionEnd().Has(name) {
		return nil
	}
	execute := tsx.Parent(outerReference(call))
	if !ast.IsPropertyAccessExpression(execute) || execute.Name().Text() != "execute" {
		return nil
	}
	if executeCall := tsx.Parent(execute); ast.IsCallExpression(executeCall) && tsx.Unreparse(executeCall.Expression()) == execute {
		return executeCall
	}
	return nil
}

// Kysely's `trx.commit()` and `trx.rollback()` only build the statement; without `.execute()` nothing ends the
// transaction, so such a call is an ordinary use rather than a release.
func unexecutedEnd(reference *ast.Node) bool {
	access := tsx.Parent(outerReference(reference))
	if !ast.IsPropertyAccessExpression(access) || !resourceLeakSessionsTransactionEnd().Has(access.Name().Text()) {
		return false
	}
	call := tsx.Parent(access)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
		return false
	}
	return transactionExecution(call) == nil
}

// `await db.startTransaction().execute()` is a Kysely controlled transaction.
func kyselyTransaction(call *ast.Node, typeChecker *checker.Checker) *sessionCheckoutInfo {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "execute" || len(tsx.Arguments(call)) > 0 {
		return nil
	}
	start := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
	for ast.IsCallExpression(start) &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(start.Expression())) &&
		slices.Contains([]string{"setIsolationLevel", "setAccessMode"}, tsx.Unreparse(start.Expression()).Name().Text()) &&
		len(tsx.Arguments(start)) == 1 {
		start = sharedmisc.UnwrapExpression(tsx.Unreparse(tsx.Unreparse(start.Expression()).Expression()))
	}
	if !ast.IsCallExpression(start) {
		return nil
	}
	startName, _ := coresyntaxast.CalleeName(start, nil)
	if startName != "startTransaction" || len(tsx.Arguments(start)) > 0 {
		return nil
	}
	if !DeclaredIn(start, typeChecker, []string{"kysely"}) {
		return nil
	}
	checkout := transactionMessage()
	checkout.what = "a Kysely controlled transaction"
	checkout.remedy = "Run `commit().execute()` on success and `rollback().execute()` in a catch or finally block."
	checkout.borrows = func(reference *ast.Node, _container *ast.Node) bool { return unexecutedEnd(reference) }
	return &checkout
}

func reservedConnection(call *ast.Node, typeChecker *checker.Checker) *sessionCheckoutInfo {
	name, _ := coresyntaxast.CalleeName(call, nil)
	if name != "reserve" || len(tsx.Arguments(call)) > 0 || !DeclaredIn(call, typeChecker, []string{"postgres"}) {
		return nil
	}
	return &sessionCheckoutInfo{
		releaseMethods: jskit.NewSet("release"),
		what:           "a postgres.js reserved connection",
		consequence:    "the connection never returns to the pool and the pool can run out of connections",
		remedy:         "Call `release()` in a finally block, or declare it with `using`.",
		bypassRemedy:   "Cover the whole reservation with a finally block.",
		borrows:        borrowing(queriesThrough, map[string]bool{}),
	}
}

func mongoSession(call *ast.Node, typeChecker *checker.Checker) *sessionCheckoutInfo {
	name, _ := coresyntaxast.CalleeName(call, nil)
	if name != "startSession" || !DeclaredIn(call, typeChecker, mongoPackages) {
		return nil
	}
	return &sessionCheckoutInfo{
		releaseMethods: jskit.NewSet("endSession"),
		what:           "a MongoDB session",
		consequence:    "the server session stays open, holding any open transaction until it times out",
		remedy:         "Call `endSession()` in a finally block.",
		bypassRemedy:   "Call `endSession()` in a finally block that covers the whole session.",
		borrows: borrowing(
			func(reference *ast.Node) bool {
				return passedAsOption(reference, sessionOptions, sessionMethods, typeChecker, mongoPackages)
			},
			sessionCallbacks,
		),
	}
}

// The connection-holding object a local is initialized with, or nil when it is something else. Only a MongoDB
// session is started synchronously; the others are awaited.
func sessionCheckout(initializer *ast.Node, typeChecker *checker.Checker) *sessionCheckoutInfo {
	call := checkoutCall(initializer)
	if call == nil {
		return nil
	}
	method, _ := coresyntaxast.CalleeName(call, nil)
	if method == "startSession" {
		return mongoSession(call, typeChecker)
	}
	if !ast.IsAwaitExpression(initializer) {
		return nil
	}
	if method == "transaction" {
		if knex := knexTransaction(call, typeChecker); knex != nil {
			return knex
		}
		return sequelizeTransaction(call, typeChecker)
	}
	if method == "reserve" {
		return reservedConnection(call, typeChecker)
	}
	if method == "execute" {
		return kyselyTransaction(call, typeChecker)
	}
	return nil
}

var callbackPools = []string{"mysql2", "mysql", "@types/mysql"}
var callbackReleases = map[string]bool{"release": true, "destroy": true}

func releasesOrTransfers(reference *ast.Node) bool {
	outer := sharedmisc.OutermostExpression(reference)
	access := tsx.Parent(outer)
	if sharedresource.InspectsOnly(outer) || ast.IsVoidExpression(access) {
		return false
	}
	if ast.IsBinaryExpression(access) &&
		tsx.Unreparse(access.AsBinaryExpression().Left) == outer &&
		access.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		return false
	}
	if !sharedresource.IsAccess(access) || tsx.Unreparse(access.Expression()) != outer {
		return true
	}
	method := sharedmisc.OutermostExpression(access)
	call := tsx.Parent(method)
	name, hasName := coresyntaxast.StaticMemberName(access)
	return ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == method && (!hasName || callbackReleases[name])
}

// Whether the callback gives the connection back or passes it on. A release anywhere counts, even in a nested query
// callback. Reading a property or checking for a missing connection keeps ownership here.
func connectionKept(connection *ast.Node, body *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(connection)
	kept := false
	relmisc.WalkNodes(body, func(node *ast.Node) bool {
		if kept || !ast.IsIdentifier(node) || node.Text() != connection.Text() {
			return kept
		}
		var referenced *ast.Symbol
		if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
			referenced = typeChecker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			referenced = typeChecker.GetSymbolAtLocation(node)
		}
		if symbol == nil || referenced != symbol {
			return false
		}
		kept = releasesOrTransfers(node)
		return kept
	}, nil)
	return kept
}

// The connection parameter of a `getConnection((error, connection) => ...)` callback and the body it is used in.
// Nil connection where the TS returns undefined.
func checkedOutConnection(call *ast.Node) (connection *ast.Node, body *ast.Node) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil, nil
	}
	callback := arguments[len(arguments)-1]
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return nil, nil
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) < 2 {
		return nil, nil
	}
	name := parameters[1].Name()
	if name != nil && ast.IsIdentifier(name) {
		return name, callback.Body()
	}
	return nil, nil
}

// `pool.getConnection((error, connection) => { ... })` from mysql2 or mysql, where the callback never releases the
// connection or passes it on.
// CheckCallbackCheckouts is `checkCallbackCheckouts`; the TS (sourceFile, file, checker, findings) arguments are context.File, rel.RelativeFile(context), context.Checker and context.Emit.
func CheckCallbackCheckouts(context *rule.Context) {
	if !strings.Contains(context.Text, "getConnection") {
		return
	}
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		if name, _ := coresyntaxast.CalleeName(node, nil); name != "getConnection" {
			return false
		}
		connection, body := checkedOutConnection(node)
		if connection == nil || !DeclaredIn(node, context.Checker, callbackPools) {
			return false
		}
		if connectionKept(connection, body, context.Checker) {
			return false
		}
		name := connection.Text()
		context.Emit(sharedresource.FindingAt(
			context.File,
			rel.RelativeFile(context),
			connection,
			"db-pool-client-not-released",
			"`"+name+"` is a checked-out database connection and `"+name+".release()` is never called, so the checkout stays occupied and the pool can run out of connections. Release it when the work ends, on error paths too.",
		))
		return false
	}, nil)
}
