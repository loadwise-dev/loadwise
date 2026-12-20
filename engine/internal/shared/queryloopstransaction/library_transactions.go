// Port of lib/performance/query-loops/library-transactions.ts.
package queryloopstransaction

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// TransactionLibrary is the database library a declaration belongs to, and the connection family its transactions share.
type TransactionLibrary struct {
	Name   string
	Family string
}

// TransactionOpenerResult is the TransactionOpener interface of the TS (renamed: the function of that name takes the Go name): a transaction opened with a callback, and the callback that runs inside it.
type TransactionOpenerResult struct {
	Library  TransactionLibrary
	Callback TransactionCallback
}

// packageLibrary is one entry of PACKAGE_LIBRARIES.
type packageLibrary struct {
	prefix  string
	library TransactionLibrary
}

// Objection runs its queries on Knex connections, so a Knex transaction binds Objection queries too.
var packageLibraries = []packageLibrary{
	{"knex/", TransactionLibrary{Name: "Knex", Family: "knex"}},
	{"objection/", TransactionLibrary{Name: "Objection", Family: "knex"}},
	{"drizzle-orm/", TransactionLibrary{Name: "Drizzle", Family: "drizzle"}},
	{"kysely/", TransactionLibrary{Name: "Kysely", Family: "kysely"}},
	{"sequelize/", TransactionLibrary{Name: "Sequelize", Family: "sequelize"}},
	{"sequelize-typescript/", TransactionLibrary{Name: "Sequelize", Family: "sequelize"}},
	{"mongoose/", TransactionLibrary{Name: "Mongoose", Family: "mongo"}},
	{"mongodb/", TransactionLibrary{Name: "MongoDB", Family: "mongo"}},
	{"pg/", TransactionLibrary{Name: "pg", Family: "pg"}},
	{"@types/pg/", TransactionLibrary{Name: "pg", Family: "pg"}},
	{"pg-pool/", TransactionLibrary{Name: "pg", Family: "pg"}},
	{"@types/pg-pool/", TransactionLibrary{Name: "pg", Family: "pg"}},
	{"mysql2/", TransactionLibrary{Name: "mysql2", Family: "mysql2"}},
	{"postgres/", TransactionLibrary{Name: "postgres.js", Family: "postgres"}},
	{"@mikro-orm/", TransactionLibrary{Name: "MikroORM", Family: "mikro-orm"}},
	{"@prisma/", TransactionLibrary{Name: "Prisma", Family: "prisma"}},
	{".prisma/", TransactionLibrary{Name: "Prisma", Family: "prisma"}},
}

var prismaLibrary = TransactionLibrary{Name: "Prisma", Family: "prisma"}

// The method that opens a callback transaction, with the libraries that declare it.
var openerFamilies = map[string][]string{
	"transaction":     {"knex", "drizzle", "sequelize", "mongo"},
	"execute":         {"kysely"},
	"begin":           {"postgres"},
	"withTransaction": {"mongo"},
	"transactional":   {"mikro-orm"},
	"$transaction":    {"prisma"},
}

// objectPrototypeProperties are the names `OPENER_FAMILIES[name]` finds on Object.prototype: a plain object literal
// answers them with a function (or the prototype itself), which is truthy and has no `includes` method.
var objectPrototypeProperties = map[string]bool{
	"constructor": true, "toString": true, "toLocaleString": true, "valueOf": true, "hasOwnProperty": true,
	"isPrototypeOf": true, "propertyIsEnumerable": true, "__proto__": true, "__defineGetter__": true,
	"__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

// `transaction()` without a callback returns a transaction the caller must commit.
var unmanagedStartFamilies = map[string]bool{"knex": true, "sequelize": true}
var commitFamilies = map[string]bool{"knex": true, "sequelize": true, "mysql2": true}

func resolvedDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	signature := typeChecker.GetResolvedSignature(node)
	if signature == nil {
		return nil
	}
	return signature.Declaration()
}

func libraryOfDeclaration(declaration *ast.Node) *TransactionLibrary {
	if declaration == nil {
		return nil
	}
	if ormprisma.IsGeneratedPrismaFile(sourceFileOf(declaration)) {
		library := prismaLibrary
		return &library
	}
	modulePath, ok := coresyntaxast.ModulePathOf(declaration)
	if !ok {
		return nil
	}
	for _, entry := range packageLibraries {
		if strings.HasPrefix(modulePath, entry.prefix) {
			library := entry.library
			return &library
		}
	}
	return nil
}

// LibraryOf is libraryOf of library-transactions.ts (nil when undefined): the library that declares what a call or
// tagged template resolves to.
func LibraryOf(node *ast.Node, typeChecker *checker.Checker) *TransactionLibrary {
	return libraryOfDeclaration(resolvedDeclaration(node, typeChecker))
}

// MethodName is methodName of library-transactions.ts (ok is false when undefined).
func MethodName(call *ast.Node) (string, bool) {
	callee := skipOuterExpressions(expressionOf(call))
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	return "", false
}

// Kysely's `execute` opens a transaction only on the builder that `db.transaction()` returns.
func isKyselyTransactionBuilder(declaration *ast.Node) bool {
	if declaration == nil {
		return false
	}
	owner := parentOf(declaration)
	return owner != nil && ast.IsClassDeclaration(owner) && owner.Name() != nil && owner.Name().Text() == "TransactionBuilder"
}

// A generator function called as a transaction callback returns an unstarted iterator, and the
// libraries that take a callback await that value instead of iterating it: the body never runs, so
// its work is not transaction work. Ordinary and async callbacks do run their bodies.
func isGeneratorCallback(callback TransactionCallback) bool {
	return (ast.IsFunctionDeclaration(callback) || ast.IsFunctionExpression(callback)) && callback.BodyData().AsteriskToken != nil
}

func callbackOf(argument *ast.Node, typeChecker *checker.Checker) TransactionCallback {
	var callback TransactionCallback
	if ast.IsArrowFunction(argument) || ast.IsFunctionExpression(argument) {
		callback = argument
	} else {
		callback = namedFunction(argument, typeChecker)
	}
	if callback != nil && !isGeneratorCallback(callback) {
		return callback
	}
	return nil
}

// TransactionOpener is transactionOpener of library-transactions.ts (nil when undefined).
//
// The library and callback of a transaction opened with a callback: Knex, Objection, Drizzle and
// Sequelize `transaction(cb)`, Kysely `transaction().execute(cb)`, postgres.js `begin(cb)`, Mongoose
// `connection.transaction(cb)`, `session.withTransaction(cb)`, MikroORM `transactional(cb)` and
// Prisma `$transaction(cb)`.
func TransactionOpener(call *ast.Node, typeChecker *checker.Checker) *TransactionOpenerResult {
	name, hasName := MethodName(call)
	if !hasName {
		return nil
	}
	families, isOpener := openerFamilies[name]
	inherited := !isOpener && objectPrototypeProperties[name]
	if !isOpener && !inherited {
		return nil
	}
	// An inline callback, or a local function passed by name; a generator body never runs.
	var callback TransactionCallback
	for _, argument := range argumentsOf(call) {
		callback = callbackOf(argument, typeChecker)
		if callback != nil {
			break
		}
	}
	if callback == nil {
		return nil
	}
	declaration := resolvedDeclaration(call, typeChecker)
	library := libraryOfDeclaration(declaration)
	if library == nil {
		return nil
	}
	if inherited {
		// `families.includes` is not a function on what Object.prototype supplies: TypeScript throws here.
		panic("TypeError: families.includes is not a function")
	}
	if !containsString(families, library.Family) {
		return nil
	}
	if name == "execute" && !isKyselyTransactionBuilder(declaration) {
		return nil
	}
	return &TransactionOpenerResult{Library: *library, Callback: callback}
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// IsLibraryTransactionCall is isLibraryTransactionCall of library-transactions.ts: whether a call opens one of the
// library transactions above with a callback.
func IsLibraryTransactionCall(call *ast.Node, typeChecker *checker.Checker) bool {
	return TransactionOpener(call, typeChecker) != nil
}

func awaitedClientBinding(call *ast.Node) *ast.Node {
	current := call
	for is(parentOf(current), ast.KindParenthesizedExpression) {
		current = parentOf(current)
	}
	awaited := parentOf(current)
	if !is(awaited, ast.KindAwaitExpression) {
		return nil
	}
	target := parentOf(awaited)
	if is(target, ast.KindVariableDeclaration) {
		if ast.IsIdentifier(target.Name()) {
			return target.Name()
		}
		return nil
	}
	if !is(target, ast.KindBinaryExpression) || target.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	binary := target.AsBinaryExpression()
	if tsx.Unreparse(binary.Right) == awaited && ast.IsIdentifier(binary.Left) {
		return binary.Left
	}
	return nil
}

// IdentifierReceiver is identifierReceiver of library-transactions.ts (nil when undefined).
func IdentifierReceiver(call *ast.Node) *ast.Node {
	callee := skipOuterExpressions(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := skipOuterExpressions(expressionOf(callee))
	if ast.IsIdentifier(receiver) {
		return receiver
	}
	return nil
}

// libraryTransactionStart is the client binding of an unmanaged transaction this node starts: `const trx = await
// knex.transaction()`, `t = await sequelize.transaction()` on a declared `t`, or mysql2
// `conn.beginTransaction()`.
func libraryTransactionStart(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(node) {
		return nil
	}
	name, _ := MethodName(node)
	if name != "transaction" && name != "beginTransaction" {
		return nil
	}
	arguments := argumentsOf(node)
	// Knex and Sequelize take transaction options; a function argument makes it a managed transaction.
	for _, argument := range arguments {
		if ast.IsFunctionLike(argument) {
			return nil
		}
	}
	if name == "beginTransaction" && len(arguments) > 0 {
		return nil
	}
	library := LibraryOf(node, typeChecker)
	if name == "beginTransaction" {
		if library != nil && library.Family == "mysql2" {
			return IdentifierReceiver(node)
		}
		return nil
	}
	if library != nil && unmanagedStartFamilies[library.Family] {
		return awaitedClientBinding(node)
	}
	return nil
}

// libraryTransactionEnd is the client binding an unmanaged Knex, Sequelize or mysql2 transaction commits or rolls back on.
func libraryTransactionEnd(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(node) {
		return nil
	}
	name, _ := MethodName(node)
	if name != "commit" && name != "rollback" {
		return nil
	}
	library := LibraryOf(node, typeChecker)
	if library != nil && commitFamilies[library.Family] {
		return IdentifierReceiver(node)
	}
	return nil
}

// HandleTexts is handleTexts of library-transactions.ts.
//
// What the first call of a chain is invoked on, as written: `db.insert` and `db` for
// `db.insert(t).values(x)`, `this.knex` and `this` for `this.knex('users').insert(row)`, `sql` for
// a postgres.js tagged template. Two chains on one handle share at least one entry.
func HandleTexts(expression *ast.Node) []string {
	var innermostCallee *ast.Node
	current := skipOuterExpressions(expression)
	for {
		if ast.IsCallExpression(current) {
			innermostCallee = skipOuterExpressions(expressionOf(current))
		} else if ast.IsTaggedTemplateExpression(current) {
			innermostCallee = skipOuterExpressions(tsx.Unreparse(current.AsTaggedTemplateExpression().Tag))
		} else if !ast.IsPropertyAccessExpression(current) && !ast.IsElementAccessExpression(current) {
			break
		}
		if ast.IsTaggedTemplateExpression(current) {
			current = skipOuterExpressions(tsx.Unreparse(current.AsTaggedTemplateExpression().Tag))
		} else {
			current = skipOuterExpressions(expressionOf(current))
		}
	}
	if innermostCallee == nil {
		return []string{}
	}
	texts := []string{nodeText(innermostCallee)}
	if ast.IsPropertyAccessExpression(innermostCallee) {
		texts = append(texts, nodeText(skipOuterExpressions(expressionOf(innermostCallee))))
	}
	return texts
}
