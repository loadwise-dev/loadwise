package ormcartesian2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The statement holding an awaited value and the names it binds.
type awaitStatement struct {
	statement *ast.Node
	names     *jskit.Set[string]
}

// The `if (...) return/throw` that follows an awaited statement.
type earlyExitGuard struct {
	awaitStatement *ast.Node
	guard          *ast.Node
}

const earlyExitRuleID = "await-before-early-exit"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "async/await-before-early-exit#check", Unit: "R-perf-orm-cartesian-2",
		Rules: []string{earlyExitRuleID}, Node: Check,
	})
}

// Reads only: a write, lock or auth call may be the very thing the guard after it relies on. The
// OrThrow and OrFail variants are left out because their exception is an outcome the guard order
// can change.
var readMethods = jskit.NewSet(
	"findunique", "findfirst", "findmany", "count", "aggregate", "groupby", "find", "findby", "findone",
	"findoneby", "findonebyid", "findandcount", "findandcountby", "countby", "exist", "exists", "existsby",
	"getone", "getmany", "getmanyandcount", "getrawone", "getrawmany", "getcount", "findall", "findbypk",
	"findandcountall", "findbyid", "countdocuments", "get", "mget", "hget", "hgetall", "hmget", "smembers",
	"sismember", "zrange", "zscore", "lrange", "ttl",
)

// Raw SQL text (pg) can be a write, and queues start work, so neither counts as a read.
var readFamilies = jskit.NewSet("prisma", "typeorm", "drizzle", "sequelize", "mongoose", "redis")
var httpReadMethods = jskit.NewSet("get", "head", "options")
var volatileMemberNames = jskit.NewSet("aborted", "cancelled", "canceled", "current", "destroyed", "closed", "disposed", "throwIfAborted")
var volatileStateCheck = jsre.MustCompile("^is(?:Mounted|Unmounted|Cancell?ed|Aborted|Closed)$", "")

func isOrmRead(call *ast.Node, context *rule.Context) bool {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	method := callee.Name().Text()
	if !readMethods.Has(jskit.ToLowerCase(method)) {
		return false
	}
	declaration := ormormloop.SignatureDeclaration(call, context.Checker)
	if declaration == nil {
		return false
	}
	family, _ := ormormloop.OperationFamilyWithFileSystem(context.FS(), method, declaration)
	return readFamilies.Has(family)
}

func hasNoMethodOption(options *ast.Node) bool {
	if options == nil {
		return true
	}
	literal := coresyntaxast.SkipParentheses(options)
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	for _, property := range literal.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return false
		}
		if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); !ok || name == "method" {
			return false
		}
	}
	return true
}

var earlyExitPackageType = rule.NewKey[func(*ast.Node, []string, []string) bool]("R-perf-orm-cartesian-2.earlyExitPackageType")

func hasProjectDeclaration(symbol *ast.Symbol) bool {
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return true
		}
	}
	return false
}

// `fetch(url)` and `axios.get(url)`: the plain HTTP reads, never a POST whose effect a guard may
// depend on.
func isHttpRead(call *ast.Node, context *rule.Context) bool {
	callee := coresyntaxast.SkipParentheses(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(callee) && callee.Text() == "fetch" {
		// The global fetch has no project declaration; a function the project named `fetch` does.
		if symbol := context.Checker.GetSymbolAtLocation(callee); symbol != nil && hasProjectDeclaration(symbol) {
			return false
		}
		arguments := tsx.Arguments(call)
		// A Request can carry a write even when fetch itself supplies no method.
		return (len(arguments) < 2 || hasNoMethodOption(tsx.Unreparse(arguments[1]))) &&
			evidencefrontendseo.IsGetRequest(arguments, context.Checker)
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(receiver) || receiver.Text() != "axios" || !httpReadMethods.Has(callee.Name().Text()) {
		return false
	}
	isPackageType := earlyExitPackageType.InFile(context, func() func(*ast.Node, []string, []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return isPackageType(receiver, []string{"axios"}, []string{"AxiosStatic"})
}

func isExit(statement *ast.Node) bool {
	return ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement)
}

func exitsEarly(statement *ast.Node) bool {
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		return len(statements) > 0 && isExit(statements[len(statements)-1])
	}
	return isExit(statement)
}

func mentionsAny(root *ast.Node, names *jskit.Set[string]) bool {
	if ast.IsIdentifier(root) && names.Has(root.Text()) {
		return true
	}
	return tsx.ForEachChildUntil(root, func(child *ast.Node) bool { return mentionsAny(child, names) })
}

func isVolatileName(name string) bool {
	return volatileMemberNames.Has(name) || volatileStateCheck.Test(name)
}

// `signal.aborted`, `ref.current`, `this.destroyed` or `isMounted()` read state the pending call
// can outlive, so the guard is a cancellation check that has to run after the await.
func readsVolatileState(root *ast.Node) bool {
	if ast.IsPropertyAccessExpression(root) && isVolatileName(root.Name().Text()) {
		return true
	}
	if ast.IsCallExpression(root) {
		callee := coresyntaxast.SkipParentheses(tsx.Unreparse(root.Expression()))
		if ast.IsIdentifier(callee) && volatileStateCheck.Test(callee.Text()) {
			return true
		}
	}
	return tsx.ForEachChildUntil(root, readsVolatileState)
}

// A `let` or `var` the code assigns anywhere in its scope, such as a cleanup closure setting
// `cancelled = true`, can change while the call is pending.
func isReassignedBinding(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	declaration := symbol.ValueDeclaration
	if coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
		return false
	}
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	return scope != nil && collections.WrittenBindings(scope, typeChecker).Reassigned.Has(symbol)
}

func readsReassignedBinding(root *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(root) && isReassignedBinding(root, typeChecker) {
		return true
	}
	return tsx.ForEachChildUntil(root, func(child *ast.Node) bool { return readsReassignedBinding(child, typeChecker) })
}

func containsAwait(root *ast.Node) bool {
	return ast.IsAwaitExpression(root) || ast.IsYieldExpression(root) || tsx.ForEachChildUntil(root, containsAwait)
}

func boundNames(name *ast.Node, names *jskit.Set[string]) *jskit.Set[string] {
	if ast.IsIdentifier(name) {
		names.Add(name.Text())
	} else {
		for _, element := range name.Elements() {
			if ast.IsBindingElement(element) && element.Name() != nil {
				boundNames(element.Name(), names)
			}
		}
	}
	return names
}

// The statement that holds the awaited value and the names it binds: `await read();`, `const x =
// await read();` or `x = await read();`. Anything else may use the value in ways this rule does not
// follow.
func awaitStatementOf(awaited *ast.Node) *awaitStatement {
	expression := sharedmisc.OutermostExpression(awaited)
	parent := tsx.Parent(expression)
	if ast.IsExpressionStatement(parent) {
		return &awaitStatement{parent, jskit.NewSet[string]()}
	}
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == expression {
		list := tsx.Parent(parent)
		if ast.IsVariableDeclarationList(list) && len(list.AsVariableDeclarationList().Declarations.Nodes) == 1 &&
			ast.IsVariableStatement(tsx.Parent(list)) {
			return &awaitStatement{tsx.Parent(list), boundNames(parent.Name(), jskit.NewSet[string]())}
		}
		return nil
	}
	if ast.IsBinaryExpression(parent) {
		assignment := parent.AsBinaryExpression()
		left := tsx.Unreparse(assignment.Left)
		if assignment.OperatorToken.Kind == ast.KindEqualsToken && tsx.Unreparse(assignment.Right) == expression &&
			ast.IsIdentifier(left) && ast.IsExpressionStatement(tsx.Parent(parent)) {
			return &awaitStatement{tsx.Parent(parent), jskit.NewSet(left.Text())}
		}
	}
	return nil
}

// The `if (...) return/throw` right after `awaited`'s statement when it does not use anything the
// await produced.
func guardAfterAwait(awaited *ast.Node) *earlyExitGuard {
	found := awaitStatementOf(awaited)
	if found == nil || !ast.IsBlock(tsx.Parent(found.statement)) {
		return nil
	}
	siblings := tsx.Statements(tsx.Parent(found.statement))
	next := slices.Index(siblings, found.statement) + 1
	if next >= len(siblings) || !ast.IsIfStatement(siblings[next]) {
		return nil
	}
	guard := siblings[next]
	condition := guard.AsIfStatement()
	if condition.ElseStatement != nil || !exitsEarly(condition.ThenStatement) {
		return nil
	}
	if mentionsAny(guard, found.names) || containsAwait(guard) || readsVolatileState(tsx.Unreparse(condition.Expression)) {
		return nil
	}
	return &earlyExitGuard{found.statement, guard}
}

func Check(context *rule.Context, call *ast.Node) {
	awaited := queryloopsquery.AwaitedResult(call)
	if awaited == nil || !(isOrmRead(call, context) || isHttpRead(call, context)) {
		return
	}
	match := guardAfterAwait(awaited)
	if match == nil || readsReassignedBinding(tsx.Unreparse(match.guard.AsIfStatement().Expression), context.Checker) {
		return
	}
	context.Report(awaited, earlyExitRuleID,
		"The guard right after this await returns or throws without using what the call read, so a request the guard rejects still pays the round trip. "+
			"Run the guard first and await the call after it. Keep the order when the call is there for its error or its timing, since a missing row would no longer be reported ahead of the guard.",
		"", nil)
}
