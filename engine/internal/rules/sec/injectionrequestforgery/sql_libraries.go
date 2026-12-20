// Port of lib/security/injection/sql-libraries.ts.
// SQL-text sinks of the libraries whose unsafe APIs are few and named: postgres.js `sql.unsafe`,
// SQLite clients (better-sqlite3, sqlite3, sqlite and node:sqlite), Kysely `sql.raw` and its
// identifier helpers, MikroORM raw SQL, and Objection `raw`. Each sink needs import or type evidence
// for its package; tagged templates such as postgres.js `sql\`...\` bind their values and are never
// sinks. `sql.ts` decides whether the text is dynamic.
package injectionrequestforgery

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// SqlTextTarget is one SQL-text argument and its rule. `TracedOnly` sinks report only request-derived text.
type SqlTextTarget struct {
	RuleID     string
	Text       *ast.Node
	TracedOnly bool
}

const maxChainDepth = 4

var sqliteModules = map[string]bool{"better-sqlite3": true, "sqlite3": true, "sqlite": true}

// better-sqlite3 and node:sqlite take SQL text only on the database; sqlite3 and the `sqlite`
// wrapper also run text directly. A statement's `run`, `get` and `all` take bound values instead.
var sqliteTextMethods = []string{"prepare", "exec"}
var sqliteDirectMethods = []string{"run", "get", "all", "each"}
var sqliteDatabaseTypes = map[string]bool{"Database": true, "DatabaseSync": true}

// Kysely helpers that place their argument in the query unbound: identifiers and literals.
var kyselyUnboundHelpers = []string{"lit", "ref", "id", "table"}

// MikroORM's `orderBy` takes an object map, so only the conditions accept SQL text.
var mikroBuilderConditions = []string{"where", "andWhere", "orWhere", "having", "andHaving", "orHaving"}
var mikroBuilderFactories = map[string]bool{"createQueryBuilder": true, "qb": true}

// stringSet is `new Set([...])`, read for membership only.
func stringSet(groups ...[]string) map[string]bool {
	set := map[string]bool{}
	for _, group := range groups {
		for _, member := range group {
			set[member] = true
		}
	}
	return set
}

var sqliteTextMethodSet = stringSet(sqliteTextMethods)
var sqliteDirectMethodSet = stringSet(sqliteDirectMethods)
var kyselyUnboundHelperSet = stringSet(kyselyUnboundHelpers)
var mikroBuilderConditionSet = stringSet(mikroBuilderConditions)

var librarySqlMethods = stringSet([]string{"unsafe"}, sqliteTextMethods, sqliteDirectMethods, kyselyUnboundHelpers, mikroBuilderConditions)

var libraryMessages = map[string]func(suffix string) string{
	"pg-dynamic-query-text": func(suffix string) string {
		return "This postgres.js `unsafe` call builds SQL text from a runtime value" + suffix + ". Use the `sql` tagged template so values are bound, and pass identifiers to `sql(name)` from a fixed allowlist."
	},
	"sqlite-dynamic-query-text": func(suffix string) string {
		return "This SQLite query builds SQL text from a runtime value" + suffix + ". Use `?` or named parameters and pass the values separately; choose identifiers from a fixed allowlist."
	},
	"kysely-sql-raw-dynamic": func(suffix string) string {
		return "This Kysely `sql` helper puts a runtime value" + suffix + " into the query without binding it. Use the `sql` template tag for values, and pick names for `sql.ref`, `sql.id` or `sql.table` from a fixed allowlist."
	},
	"mikro-orm-dynamic-query-text": func(suffix string) string {
		return "This MikroORM query builds SQL text from a runtime value" + suffix + ". Use `?` placeholders with a params array or the `sql` tag; choose identifiers from a fixed allowlist."
	},
}

// skipOuterExpressions is ts.skipOuterExpressions(node) with its default kinds; nil stays nil. Shared by the files of
// this package.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// strip is `stripExpression as strip` of bindings.ts. Shared by the files of this package.
func strip(node *ast.Node) *ast.Node {
	return securitybindings.StripExpression(node)
}

// argumentAt is `call.arguments[index]`, nil where the TypeScript reads undefined. Shared by the files of this package.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < len(arguments) {
		return arguments[index]
	}
	return nil
}

// libraryModule is `library?.module` with "" for undefined. Shared by the files of this package.
func libraryModule(library *model.LibraryCall) string {
	if library == nil || library.Module == nil {
		return ""
	}
	return *library.Module
}

// libraryExported is `library?.exported` with "" for undefined. Shared by the files of this package.
func libraryExported(library *model.LibraryCall) string {
	if library == nil || library.Exported == nil {
		return ""
	}
	return *library.Exported
}

// bindingMatches is `binding?.module === module && binding.exported === exported`.
func bindingMatches(binding *model.ModuleBinding, module string, exported string) bool {
	return binding != nil && binding.Module == module && binding.Exported != nil && *binding.Exported == exported
}

func receiverOf(call *ast.Node) *ast.Node {
	callee := skipOuterExpressions(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return tsx.Unreparse(callee.Expression())
	}
	return nil
}

func isMikroModule(module string) bool {
	return strings.HasPrefix(module, "@mikro-orm/")
}

// `sql.unsafe(text)` on a client from `postgres(...)`, typed from the `postgres` package or created
// by its factory.
func postgresJsTargets(call *ast.Node, method string, library *model.LibraryCall, context *model.SecurityRuleContext) []SqlTextTarget {
	if method != "unsafe" {
		return []SqlTextTarget{}
	}
	recognised := libraryModule(library) == "postgres" ||
		injection.CreatedBy(receiverOf(call), func(created *ast.Node) bool {
			return ast.IsCallExpression(created) && libraryModule(context.LibraryCall(created)) == "postgres"
		}, context.Checker, 0)
	if recognised {
		return []SqlTextTarget{{RuleID: "pg-dynamic-query-text", Text: argumentAt(call, 0)}}
	}
	return []SqlTextTarget{}
}

// The SQLite package a database handle comes from: its declared `Database` type, or the
// `new Database(...)` or `open(...)` that created it. A statement handle is not a database. "" is undefined.
func sqliteDatabaseModule(call *ast.Node, library *model.LibraryCall, context *model.SecurityRuleContext) string {
	if module := libraryModule(library); module != "" && sqliteModules[module] {
		// better-sqlite3's default export is its `Database` class, so `db: Database` names it.
		isDatabase := sqliteDatabaseTypes[libraryExported(library)] ||
			(module == "better-sqlite3" && libraryExported(library) == "default")
		if isDatabase {
			return module
		}
		return ""
	}
	module := ""
	isDatabaseFactory := func(created *ast.Node) bool {
		factory := context.LibraryCall(created)
		factoryModule := libraryModule(factory)
		if factoryModule == "" || !sqliteModules[factoryModule] {
			return false
		}
		opensDatabase := ast.IsNewExpression(created) || (factoryModule == "sqlite" && injection.CalledExport(factory) == "open")
		if opensDatabase {
			module = factoryModule
		}
		return opensDatabase
	}
	if injection.CreatedBy(receiverOf(call), isDatabaseFactory, context.Checker, 0) {
		return module
	}
	return ""
}

func sqliteTargets(call *ast.Node, method string, library *model.LibraryCall, context *model.SecurityRuleContext) []SqlTextTarget {
	if method == "" || !(sqliteTextMethodSet[method] || sqliteDirectMethodSet[method]) {
		return []SqlTextTarget{}
	}
	module := sqliteDatabaseModule(call, library, context)
	if module == "" {
		return []SqlTextTarget{}
	}
	if sqliteDirectMethodSet[method] && module == "better-sqlite3" {
		return []SqlTextTarget{}
	}
	return []SqlTextTarget{{RuleID: "sqlite-dynamic-query-text", Text: argumentAt(call, 0)}}
}

// `sql.raw(text)` and `CompiledQuery.raw(text)` run text as written; `sql.lit`, `sql.ref`, `sql.id`
// and `sql.table` quote their argument, so only a request value reaching them is reported.
func kyselyTargets(method string, library *model.LibraryCall, call *ast.Node) []SqlTextTarget {
	if libraryModule(library) != "kysely" || method == "" {
		return []SqlTextTarget{}
	}
	exported := libraryExported(library)
	if method == "raw" && (exported == "sql" || exported == "CompiledQuery") {
		return []SqlTextTarget{{RuleID: "kysely-sql-raw-dynamic", Text: argumentAt(call, 0)}}
	}
	if exported == "sql" && kyselyUnboundHelperSet[method] {
		return []SqlTextTarget{{RuleID: "kysely-sql-raw-dynamic", Text: argumentAt(call, 0), TracedOnly: true}}
	}
	return []SqlTextTarget{}
}

// The receiver chain starts at a MikroORM `createQueryBuilder(...)` or `qb(...)`, in the same chain or
// through a local `const qb = ...`.
func isMikroBuilderChain(expression *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	node := skipOuterExpressions(expression)
	for ast.IsCallExpression(node) || ast.IsPropertyAccessExpression(node) {
		if ast.IsCallExpression(node) && mikroBuilderFactories[injection.MethodName(node)] {
			return isMikroModule(libraryModule(context.LibraryCall(node)))
		}
		node = skipOuterExpressions(node.Expression())
	}
	if !ast.IsIdentifier(node) || depth >= maxChainDepth {
		return false
	}
	initializer := injection.InitializerOf(node, context.Checker)
	return initializer != nil && isMikroBuilderChain(initializer, context, depth+1)
}

// A condition given as text: an object condition binds its values.
func isTextArgument(argument *ast.Node, typeChecker *checker.Checker) bool {
	if argument == nil {
		return false
	}
	node := skipOuterExpressions(argument)
	if ast.IsStringLiteralLike(node) || ast.IsTemplateExpression(node) {
		return true
	}
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		return true
	}
	return typeChecker.GetTypeAtLocation(node).Flags()&checker.TypeFlagsStringLike != 0
}

// `em.execute(text)` and `em.getConnection().execute(text)`; a query builder's `execute('all')`
// takes a result mode, not SQL.
func isMikroExecute(call *ast.Node, library *model.LibraryCall) bool {
	if !isMikroModule(libraryModule(library)) {
		return false
	}
	receiver := receiverOf(call)
	node := skipOuterExpressions(receiver)
	if node == nil {
		return false
	}
	if ast.IsCallExpression(node) {
		return injection.MethodName(node) == "getConnection"
	}
	exported := libraryExported(library)
	return strings.HasSuffix(exported, "EntityManager") || strings.HasSuffix(exported, "Connection")
}

func mikroTargets(call *ast.Node, method string, library *model.LibraryCall, context *model.SecurityRuleContext) []SqlTextTarget {
	target := func(text *ast.Node) []SqlTextTarget {
		return []SqlTextTarget{{RuleID: "mikro-orm-dynamic-query-text", Text: text}}
	}
	first := argumentAt(call, 0)
	if isMikroModule(libraryModule(library)) && injection.CalledExport(library) == "raw" {
		return target(first)
	}
	if method == "execute" && isMikroExecute(call, library) {
		return target(first)
	}
	if method == "" || !mikroBuilderConditionSet[method] || !isTextArgument(first, context.Checker) {
		return []SqlTextTarget{}
	}
	receiver := receiverOf(call)
	fromBuilder := (isMikroModule(libraryModule(library)) && strings.HasSuffix(libraryExported(library), "QueryBuilder")) ||
		(receiver != nil && isMikroBuilderChain(receiver, context, 0))
	if fromBuilder {
		return target(first)
	}
	return []SqlTextTarget{}
}

// Objection's `raw(text)` export and `Model.raw(text)` hand the text to Knex.
func objectionTargets(library *model.LibraryCall, call *ast.Node) []SqlTextTarget {
	if libraryModule(library) != "objection" || injection.CalledExport(library) != "raw" {
		return []SqlTextTarget{}
	}
	return []SqlTextTarget{{RuleID: "knex-raw-dynamic-text", Text: argumentAt(call, 0)}}
}

// libraryTextTargets: method is "" where the TypeScript passes undefined.
func libraryTextTargets(call *ast.Node, method string, library *model.LibraryCall, context *model.SecurityRuleContext) []SqlTextTarget {
	// The TypeScript builds the whole array of candidates before it looks at one.
	candidates := [][]SqlTextTarget{
		postgresJsTargets(call, method, library, context),
		sqliteTargets(call, method, library, context),
		kyselyTargets(method, library, call),
		mikroTargets(call, method, library, context),
		objectionTargets(library, call),
	}
	for _, targets := range candidates {
		if len(targets) > 0 {
			return targets
		}
	}
	return []SqlTextTarget{}
}
