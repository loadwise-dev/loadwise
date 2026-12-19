// Port of lib/performance/query-loops/guard-query-libraries.ts.
// guard-query-per-request queries for MikroORM, Knex, Kysely, Objection, mysql2 and the MongoDB
// driver, recognized by where the called method is declared.
package collectionslist

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/ormresolverslibrary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// execution is when a matched call actually reaches the database.
type execution string

const (
	executionCall         execution = "call"
	executionAwaitedChain execution = "awaited-chain"
	executionReadCursor   execution = "read-cursor"
)

// libraryQueries are the methods of one library that run a query.
type libraryQueries struct {
	packages []string
	methods  map[string]bool
	// 'call' runs on the call itself; builder chains run when awaited or returned; cursors run when read.
	execution execution
	// A stricter ownership test than the package, when the package also declares in-memory methods; nil when absent.
	owns func(access *ast.Node, checker *checker.Checker) bool
}

var knexPackages = []string{"knex"}
var awaitableBuilders = []string{"knex", "objection"}

// Cursor methods that fetch documents.
var cursorReads = map[string]bool{"toArray": true, "next": true, "tryNext": true, "hasNext": true, "forEach": true}

// stringSet is `new Set([...])` used for membership only.
func stringSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// libraries is LIBRARIES; the list is read-only after package initialisation.
var libraries = []libraryQueries{
	{
		packages: []string{},
		owns: func(access *ast.Node, typeChecker *checker.Checker) bool {
			return ormresolverslibrary.IsMikroOrmQueryMethod(access, typeChecker) &&
				!(access.Name().Text() == "count" && ormresolverslibrary.IsMikroOrmQueryBuilderMethod(access, typeChecker))
		},
		methods: stringSet(
			"find",
			"findOne",
			"findOneOrFail",
			"findAll",
			"findAndCount",
			"findByCursor",
			"count",
			"execute",
			"getResult",
			"getResultList",
			"getSingleResult",
			"getCount",
		),
		execution: executionCall,
	},
	{
		packages:  []string{},
		owns:      ormresolverslibrary.IsMikroOrmQueryBuilderMethod,
		methods:   stringSet("count"),
		execution: executionAwaitedChain,
	},
	{
		packages:  []string{"mongodb"},
		methods:   stringSet("findOne", "countDocuments", "estimatedDocumentCount", "distinct"),
		execution: executionCall,
	},
	{packages: []string{"mongodb"}, methods: stringSet("find", "aggregate"), execution: executionReadCursor},
	{packages: []string{"mysql2"}, methods: stringSet("query", "execute"), execution: executionCall},
	{
		packages:  []string{"kysely"},
		methods:   stringSet("execute", "executeTakeFirst", "executeTakeFirstOrThrow"),
		execution: executionCall,
	},
	{
		packages: awaitableBuilders,
		methods: stringSet(
			"query",
			"table",
			"first",
			"select",
			"where",
			"andWhere",
			"whereIn",
			"whereRaw",
			"whereNull",
			"whereNotNull",
			"pluck",
			"count",
			"countDistinct",
			"page",
			"range",
			"limit",
			"offset",
			"orderBy",
			"findById",
			"findByIds",
			"findOne",
			"withGraphFetched",
			"withGraphJoined",
			"resultSize",
		),
		execution: executionAwaitedChain,
	},
}

// LIBRARY_QUERY_NAMES is the method names of every library that runs a query, plus `then`. Membership only: it is
// built once by the package initialisation and never written afterwards.
var LIBRARY_QUERY_NAMES = libraryQueryNames()

func libraryQueryNames() map[string]bool {
	names := stringSet("then")
	for _, library := range libraries {
		for method := range library.methods {
			names[method] = true
		}
	}
	return names
}

// InvokesPromiseCallback is invokesPromiseCallback of guard-query-libraries.ts.
func InvokesPromiseCallback(consumer *ast.Node, checker *checker.Checker) bool {
	then := skipOuterExpressions(tsx.Unreparse(consumer.Expression()))
	if !ast.IsPropertyAccessExpression(then) || then.Name().Text() != "then" {
		return false
	}
	receiver := skipOuterExpressions(tsx.Unreparse(then.Expression()))
	if !ast.IsCallExpression(receiver) || len(tsx.Arguments(receiver)) != 0 {
		return false
	}
	resolve := skipOuterExpressions(tsx.Unreparse(receiver.Expression()))
	return ast.IsPropertyAccessExpression(resolve) &&
		resolve.Name().Text() == "resolve" &&
		coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(resolve.Expression()), "Promise", checker)
}

func callbackUseConsumesResult(useExpr *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	outer := coresyntaxast.OuterParentheses(useExpr)
	parent := tsx.Parent(outer)
	if !ast.IsCallExpression(parent) {
		return false
	}
	if tsx.Unreparse(parent.Expression()) == outer {
		return runsChain(parent, typeChecker, visited)
	}
	arguments := tsx.Arguments(parent)
	return len(arguments) > 0 && tsx.Unreparse(arguments[0]) == outer && InvokesPromiseCallback(parent, typeChecker)
}

func storedCallbackConsumesResult(consumer *ast.Node, callback *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	if ast.IsVariableDeclaration(consumer) && tsx.Unreparse(consumer.Initializer()) == callback && ast.IsIdentifier(consumer.Name()) {
		for _, reference := range requestnode.BindingUses(consumer, typeChecker) {
			if callbackUseConsumesResult(reference, typeChecker, visited) {
				return true
			}
		}
		return false
	}
	if ast.IsPropertyAssignment(consumer) && tsx.Unreparse(consumer.Initializer()) == callback {
		key, hasKey := perfanalysis.PropertyName(consumer)
		object := tsx.Parent(consumer)
		var declaration *ast.Node
		if hasKey && key != "" && ast.IsObjectLiteralExpression(object) {
			declaration = tsx.Parent(coresyntaxast.OuterParentheses(object))
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
			return false
		}
		for _, reference := range requestnode.BindingUses(declaration, typeChecker) {
			parent := tsx.Parent(coresyntaxast.OuterParentheses(reference))
			if ast.IsPropertyAccessExpression(parent) &&
				parent.Name().Text() == key &&
				callbackUseConsumesResult(parent, typeChecker, visited) {
				return true
			}
		}
		return false
	}
	if ast.IsArrayLiteralExpression(consumer) && ast.IsExpression(callback) {
		index := -1
		for position, element := range consumer.Elements() {
			if element == callback {
				index = position
				break
			}
		}
		var declaration *ast.Node
		if index >= 0 {
			declaration = tsx.Parent(coresyntaxast.OuterParentheses(consumer))
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
			return false
		}
		for _, reference := range requestnode.BindingUses(declaration, typeChecker) {
			parent := tsx.Parent(coresyntaxast.OuterParentheses(reference))
			if !ast.IsElementAccessExpression(parent) {
				continue
			}
			argument := parent.AsElementAccessExpression().ArgumentExpression
			if !ast.IsNumericLiteral(argument) {
				continue
			}
			number, ok := jskit.ToNumber(argument.Text())
			if ok && number == float64(index) && callbackUseConsumesResult(parent, typeChecker, visited) {
				return true
			}
		}
		return false
	}
	return false
}

// runsChain: a builder runs when the whole chain is awaited or returned, so `knex('users').where(...)` stays
// quiet when `.first()` follows or when the builder is only stored. A nil visited is the omitted argument.
func runsChain(call *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	if visited == nil {
		visited = map[*ast.Node]bool{}
	}
	if visited[call] {
		return false
	}
	visited[call] = true
	value := coresyntaxast.OuterParentheses(call)
	user := tsx.Parent(value)
	if ast.IsAwaitExpression(user) || ast.IsReturnStatement(user) || coresyntaxast.AwaitedPromiseGroupInput(call, typeChecker) {
		return true
	}
	if !ast.IsArrowFunction(user) || user.Body() != value {
		return perfanalysis.StoredQueryRuns(call, typeChecker, func(reference *ast.Node) bool {
			use := coresyntaxast.OuterParentheses(reference)
			consumer := tsx.Parent(use)
			var thenOuter *ast.Node
			if ast.IsPropertyAccessExpression(consumer) && tsx.Unreparse(consumer.Expression()) == use && consumer.Name().Text() == "then" {
				thenOuter = coresyntaxast.OuterParentheses(consumer)
			}
			return ast.IsAwaitExpression(consumer) ||
				ast.IsReturnStatement(consumer) ||
				coresyntaxast.AwaitedPromiseGroupInput(use, typeChecker) ||
				(thenOuter != nil && ast.IsCallExpression(tsx.Parent(thenOuter)) && tsx.Unreparse(tsx.Parent(thenOuter).Expression()) == thenOuter)
		})
	}
	callback := coresyntaxast.OuterParentheses(user)
	consumer := tsx.Parent(callback)
	if ast.IsReturnStatement(consumer) {
		return false
	}
	if !ast.IsCallExpression(consumer) {
		return storedCallbackConsumesResult(consumer, callback, typeChecker, visited)
	}
	if tsx.Unreparse(consumer.Expression()) == callback {
		return runsChain(consumer, typeChecker, visited)
	}
	arguments := tsx.Arguments(consumer)
	isArgument := false
	for _, argument := range arguments {
		if tsx.Unreparse(argument) == callback {
			isArgument = true
			break
		}
	}
	if !isArgument {
		return true
	}
	return tsx.Unreparse(arguments[0]) == callback && InvokesPromiseCallback(consumer, typeChecker)
}

func executes(call *ast.Node, execution execution, typeChecker *checker.Checker) bool {
	if execution == executionAwaitedChain {
		return runsChain(call, typeChecker, nil)
	}
	if execution == executionReadCursor {
		return perfanalysis.MongoCursorRuns(call, typeChecker, cursorReads)
	}
	return true
}

// packageTypeTestKey holds `context.isPackageType` of the performance rule context, created once per file.
var packageTypeTestKey = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("H-perf-collections-list.packageTypeTest")

// IsLibraryQuery is isLibraryQuery of guard-query-libraries.ts.
func IsLibraryQuery(call *ast.Node, context *rule.Context) bool {
	isPackageType := packageTypeTestKey.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	access := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(access) {
		return runsChain(call, context.Checker, nil) && isPackageType(access, knexPackages, []string{"Knex"})
	}
	if !ast.IsPropertyAccessExpression(access) {
		return false
	}
	name := access.Name().Text()
	if name == "then" {
		return isPackageType(tsx.Unreparse(access.Expression()), awaitableBuilders, []string{"QueryBuilder"})
	}
	for _, library := range libraries {
		if !library.methods[name] {
			continue
		}
		var owned bool
		if library.owns != nil {
			owned = library.owns(access, context.Checker)
		} else {
			owned = perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, library.packages)
		}
		if owned && executes(call, library.execution, context.Checker) {
			return true
		}
	}
	return false
}
