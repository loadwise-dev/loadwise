// Whether a route a rule reported is covered by a rate limiter, CSRF protection or authentication
// check that `security.models` declares. The rules keep their own recognition; this accepts a
// declared function only where it runs before the route's own work on every path: registered as
// middleware ahead of the handler, wrapped around it, set as a guard, or called by the handler
// before anything other than reading the request. A call after other work, or in a branch, protects
// only some requests and does not count, and neither does a check that returns a promise nobody
// waits for. A mount for every route elsewhere in the project counts
// too, with wording that asks for its order to be confirmed.
package authcryptosecrets

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// AppliedModel is a use of a declared function that applies it to a route.
type AppliedModel struct {
	Model coreproject.DeclaredModel
	At    *ast.Node
}

// CoveredRule is one entry of coveredRules.
type CoveredRule struct {
	Group authcryptoplaintext.ModelGroup
	// Role is how the finding's reason names what the declaration provides.
	Role string
}

// Coverage is the declared protection that applies to a route.
type Coverage struct {
	AppliedModel
	Role string
	// Mounted is true when applied where middleware is mounted rather than in the route itself.
	Mounted bool
}

// CoverageInputs is the `inputs` object of declaredCoverage.
type CoverageInputs struct {
	Models  coreproject.ProjectModels
	Program *compiler.Program
}

// coverageSearch is `CoverageSearch`.
type coverageSearch struct {
	group   authcryptoplaintext.ModelGroup
	models  coreproject.ProjectModels
	checker *checker.Checker
}

var CoveredRules = newCoveredRules()

func newCoveredRules() *jskit.Map[string, CoveredRule] {
	rules := jskit.NewMap[string, CoveredRule]()
	rules.Set("auth-route-without-rate-limit", CoveredRule{Group: authcryptoplaintext.ModelGroupRateLimiters, Role: "a rate limiter"})
	rules.Set("express-cookie-auth-missing-csrf", CoveredRule{Group: authcryptoplaintext.ModelGroupCsrfProtections, Role: "a CSRF protection"})
	rules.Set("server-action-missing-auth", CoveredRule{Group: authcryptoplaintext.ModelGroupAuthChecks, Role: "an authentication check"})
	return rules
}

var (
	// Calls that put middleware, a hook, a plugin or a guard in front of routes.
	mountMethods = map[string]bool{"use": true, "register": true, "addHook": true, "middleware": true, "apply": true, "useGlobalGuards": true}
	// Paths that stand for every route.
	rootPaths = map[string]bool{"": true, "/": true, "*": true, "/*": true}
	// Nest decorators whose arguments run before the handler.
	guardDecorators = map[string]bool{"UseGuards": true, "UseInterceptors": true, "UsePipes": true}
	// Nest provider tokens that apply a class to every route, and the keys that name the class.
	globalProviderTokens = map[string]bool{"APP_GUARD": true, "APP_INTERCEPTOR": true}
	providerValueKeys    = map[string]bool{"useClass": true, "useExisting": true}
	// Calls that read or parse the request. A handler may make these before its declared check; any
	// other call before it may be the work the check is there to protect.
	requestReadingCalls = map[string]bool{
		"Boolean": true, "Number": true, "String": true, "URL": true, "URLSearchParams": true, "cookies": true,
		"entries": true, "formData": true, "fromEntries": true, "get": true, "getAll": true, "has": true,
		"headers": true, "json": true, "parse": true, "safeParse": true, "text": true, "toLowerCase": true,
		"toString": true, "trim": true,
	}
	shortCircuitOperators = map[ast.Kind]bool{
		ast.KindAmpersandAmpersandToken:       true,
		ast.KindBarBarToken:                   true,
		ast.KindQuestionQuestionToken:         true,
		ast.KindAmpersandAmpersandEqualsToken: true,
		ast.KindBarBarEqualsToken:             true,
		ast.KindQuestionQuestionEqualsToken:   true,
	}
	mountsByProgram     = rule.NewKey[map[authcryptoplaintext.ModelGroup][]projectMount]("authcryptosecrets.projectMounts")
	routerParentsByFile = rule.NewKey[map[*ast.SourceFile]routerParents]("authcryptosecrets.routerParents")
)

// A named handler or middleware is followed to its declaration this many references away.
const maxHandlerHops = 2

// declaredModel: ok is false for the TS undefined.
func declaredModel(reference *ast.Node, search *coverageSearch) (coreproject.DeclaredModel, bool) {
	value := securitybindings.StripExpression(reference)
	if ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
		if declared := search.models.DeclaredAt(value, search.group); len(declared) > 0 {
			return declared[0], true
		}
	}
	return coreproject.DeclaredModel{}, false
}

// `withAuth(handler)` or `withAuth(options)(handler)`: the declared function a call invokes.
func calledModel(call *ast.Node, search *coverageSearch) (coreproject.DeclaredModel, bool) {
	callee := securitybindings.StripExpression(call.Expression())
	if declared, ok := declaredModel(callee, search); ok {
		return declared, true
	}
	if ast.IsCallExpression(callee) {
		return declaredModel(callee.Expression(), search)
	}
	return coreproject.DeclaredModel{}, false
}

// `limiter`, `limiter({ max: 5 })`, `new SessionGuard()` or a list of them: a declared function
// handed over as middleware. A mention inside any other expression is not one. Nil is the TS undefined.
func middlewareValue(node *ast.Node, search *coverageSearch) *AppliedModel {
	target := node
	if ast.IsSpreadElement(node) {
		target = node.Expression()
	}
	value := securitybindings.StripExpression(target)
	if ast.IsArrayLiteralExpression(value) {
		for _, element := range value.Elements() {
			if applied := middlewareValue(element, search); applied != nil {
				return applied
			}
		}
		return nil
	}
	named := value
	if ast.IsCallExpression(value) || ast.IsNewExpression(value) {
		named = value.Expression()
	}
	if declared, ok := declaredModel(named, search); ok {
		return &AppliedModel{Model: declared, At: value}
	}
	return nil
}

func exits(statement *ast.Node) bool {
	if statement == nil {
		return false
	}
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
		return true
	}
	if !ast.IsBlock(statement) {
		return false
	}
	statements := tsx.Statements(statement)
	return len(statements) > 0 && exits(statements[len(statements)-1])
}

// Whether `child` runs whenever `parent` does. A branch counts when its alternative leaves the
// function, and a `try` block when a failure in it leaves the function too.
func runsWith(child *ast.Node, parent *ast.Node) bool {
	// `check()?.id` runs the check; `maybe?.run(check())` may not.
	if ast.IsOptionalChain(parent) {
		return tsx.Unreparse(parent.Expression()) == child
	}
	if ast.IsIfStatement(parent) {
		ifStatement := parent.AsIfStatement()
		if child == tsx.Unreparse(ifStatement.Expression) {
			return true
		}
		if child == ifStatement.ThenStatement {
			return exits(ifStatement.ElseStatement)
		}
		return exits(ifStatement.ThenStatement)
	}
	if ast.IsConditionalExpression(parent) {
		return child == tsx.Unreparse(parent.AsConditionalExpression().Condition)
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		return child == tsx.Unreparse(binary.Left) || !shortCircuitOperators[binary.OperatorToken.Kind]
	}
	if ast.IsTryStatement(parent) {
		try := parent.AsTryStatement()
		return child != try.TryBlock || try.CatchClause == nil || exits(try.CatchClause.AsCatchClause().Block)
	}
	if ast.IsForStatement(parent) {
		return child == parent.AsForStatement().Initializer
	}
	if ast.IsIterationStatement(parent, false) {
		return child != parent.Statement()
	}
	return !ast.IsCaseClause(parent) && !ast.IsDefaultClause(parent) && !ast.IsCatchClause(parent) && !ast.IsFunctionLike(parent)
}

// The call runs on every path through `body`, whatever the request holds.
func runsOnEveryPath(call *ast.Node, body *ast.Node) bool {
	if call.AsCallExpression().QuestionDotToken != nil {
		return false
	}
	for child := call; child != body; child = tsx.Parent(child) {
		if !runsWith(child, tsx.Parent(child)) {
			return false
		}
	}
	return true
}

// coverageCalleeName returns "" when the callee has no name. The call is a CallExpression or NewExpression.
func coverageCalleeName(call *ast.Node) string {
	callee := securitybindings.StripExpression(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}

// Whether `body` does anything before `call` beyond reading the request: another call, or a return
// that hands a value back. A nested function only runs when something calls it, and a `throw` ends
// the request.
func worksBefore(call *ast.Node, body *ast.Node) bool {
	var works func(node *ast.Node) bool
	works = func(node *ast.Node) bool {
		if node.Pos() >= call.End() || (node != body && ast.IsFunctionLike(node)) || ast.IsThrowStatement(node) {
			return false
		}
		isBefore := node.End() <= call.Pos()
		if isBefore && ast.IsTaggedTemplateExpression(node) {
			return true
		}
		if isBefore && ast.IsReturnStatement(node) && node.Expression() != nil {
			return true
		}
		if isBefore && (ast.IsCallExpression(node) || ast.IsNewExpression(node)) {
			if !requestReadingCalls[coverageCalleeName(node)] {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, works)
	}
	return works(body)
}

// `check().then(proceed)`: the call a chain goes on from, when `parent` reads `then` off `value`. Nil is the TS
// undefined. A second argument to `then`, like `catch`, lets the chain go on after a rejection, and a `finally`
// callback runs whether the check passed or not.
func chainedOn(value *ast.Node, parent *ast.Node) *ast.Node {
	if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != value {
		return nil
	}
	chained := tsx.Parent(parent)
	if !ast.IsCallExpression(chained) || tsx.Unreparse(chained.Expression()) != parent || len(tsx.Arguments(chained)) != 1 {
		return nil
	}
	if parent.Name().Text() == "then" {
		return chained
	}
	return nil
}

// A check that returns a promise has neither finished nor rejected until something waits for it,
// so the code after an un-awaited one runs whatever the check decides. It counts when it is
// awaited, or when the handler returns it, alone or with the rest of the work chained onto it. A
// check that only sometimes returns a promise is held to the same rule.
func finishesFirst(call *ast.Node, body *ast.Node, typeChecker *checker.Checker) bool {
	if !coresyntaxast.MayBeThenableType(typeChecker.GetTypeAtLocation(call), typeChecker) {
		return true
	}
	pending := call
	for {
		parent := tsx.Parent(pending)
		var next *ast.Node
		if ast.IsParenthesizedExpression(parent) {
			next = parent
		} else {
			next = chainedOn(pending, parent)
		}
		if next == nil {
			return ast.IsAwaitExpression(parent) || ast.IsReturnStatement(parent) || pending == body
		}
		pending = next
	}
}

// The declared call a handler makes on every path before any work of its own. Nil is the TS undefined.
func leadingCall(handler *ast.Node, search *coverageSearch) *AppliedModel {
	body := handler.Body()
	if body == nil || ast.IsFunctionLike(body) {
		return nil
	}
	var found *AppliedModel
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found != nil || (node != body && ast.IsFunctionLike(node)) {
			return
		}
		if ast.IsCallExpression(node) {
			if declared, ok := calledModel(node, search); ok &&
				runsOnEveryPath(node, body) &&
				finishesFirst(node, body, search.checker) &&
				!worksBefore(node, body) {
				found = &AppliedModel{Model: declared, At: node}
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return found
}

func isHandlerLike(argument *ast.Node) bool {
	value := securitybindings.StripExpression(argument)
	return ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) || ast.IsIdentifier(value)
}

// What protects the code `node` stands for: a declared wrapper around a handler, or the declared
// call a handler starts with. A named function is followed to its declaration. Nil is the TS undefined.
func protectionOf(node *ast.Node, search *coverageSearch, hops int) *AppliedModel {
	value := securitybindings.StripExpression(node)
	if ast.IsFunctionLike(value) {
		return leadingCall(value, search)
	}
	if ast.IsVariableDeclaration(value) {
		if value.Initializer() == nil {
			return nil
		}
		return protectionOf(value.Initializer(), search, hops)
	}
	if ast.IsCallExpression(value) {
		arguments := tsx.Arguments(value)
		if slices.ContainsFunc(arguments, isHandlerLike) {
			if declared, ok := calledModel(value, search); ok {
				return &AppliedModel{Model: declared, At: value}
			}
		}
		for _, argument := range arguments {
			if applied := protectionOf(argument, search, hops); applied != nil {
				return applied
			}
		}
		return nil
	}
	if !ast.IsIdentifier(value) || hops >= maxHandlerHops {
		return nil
	}
	symbol := search.checker.GetSymbolAtLocation(value)
	target := symbol
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		target = search.checker.GetAliasedSymbol(symbol)
	}
	if target == nil || target.ValueDeclaration == nil {
		return nil
	}
	declaration := target.ValueDeclaration
	if queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return protectionOf(declaration, search, hops+1)
	}
	return nil
}

// A first argument that is evidently middleware: a function, or a value whose type can be called.
// Anything else, a computed or untyped value included, may be the path the mount is limited to.
func isMiddlewareArgument(argument *ast.Node, typeChecker *checker.Checker) bool {
	value := securitybindings.StripExpression(argument)
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return true
	}
	return len(typeChecker.GetCallSignatures(typeChecker.GetTypeAtLocation(value))) > 0
}

func isRootPath(argument *ast.Node) bool {
	value := securitybindings.StripExpression(argument)
	return ast.IsStringLiteralLike(value) && rootPaths[value.Text()]
}

// `use('/admin', guard)`, `register(plugin, { prefix })` and `apply(guard).forRoutes('admin')`
// reach only some routes, and which ones is not worked out here. Options or a first argument whose
// value is not spelled out at the mount may hold such a path too.
func isScopedMount(call *ast.Node, method string, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	var first, second *ast.Node
	if len(arguments) > 0 {
		first = arguments[0]
	}
	if len(arguments) > 1 {
		second = arguments[1]
	}
	if method == "register" {
		if second == nil {
			return false
		}
		options := securitybindings.StripExpression(second)
		return !ast.IsObjectLiteralExpression(options) ||
			hasProperty(options, "prefix") ||
			slices.ContainsFunc(options.Properties(), ast.IsSpreadAssignment)
	}
	if method == "apply" {
		chained := tsx.Parent(call)
		var routes []*ast.Node
		hasRoutes := false
		if ast.IsPropertyAccessExpression(chained) && chained.Name().Text() == "forRoutes" && ast.IsCallExpression(tsx.Parent(chained)) {
			routes, hasRoutes = tsx.Arguments(tsx.Parent(chained)), true
		}
		return !hasRoutes || len(routes) != 1 || !isRootPath(routes[0])
	}
	if method != "use" && method != "middleware" {
		return false
	}
	return first != nil && !isRootPath(first) && !isMiddlewareArgument(first, typeChecker)
}

func hasProperty(object *ast.Node, name string) bool {
	return slices.ContainsFunc(object.Properties(), func(property *ast.Node) bool {
		propertyName := property.Name()
		return propertyName != nil &&
			(ast.IsIdentifier(propertyName) || ast.IsStringLiteralLike(propertyName)) &&
			propertyName.Text() == name
	})
}

func isGlobalProvider(provider *ast.Node) bool {
	return slices.ContainsFunc(provider.Properties(), func(property *ast.Node) bool {
		return ast.IsPropertyAssignment(property) &&
			ast.IsIdentifier(property.Name()) &&
			property.Name().Text() == "provide" &&
			ast.IsIdentifier(property.Initializer()) &&
			globalProviderTokens[property.Initializer().Text()]
	})
}

// The declared function a node puts in front of every route, if it mounts one. Nil is the TS undefined.
func mountedBy(node *ast.Node, search *coverageSearch) *AppliedModel {
	if ast.IsCallExpression(node) {
		callee := securitybindings.StripExpression(node.Expression())
		if !ast.IsPropertyAccessExpression(callee) || !mountMethods[callee.Name().Text()] {
			return nil
		}
		if isScopedMount(node, callee.Name().Text(), search.checker) {
			return nil
		}
		return firstMiddleware(tsx.Arguments(node), search)
	}
	isProviderValue := ast.IsPropertyAssignment(node) &&
		ast.IsIdentifier(node.Name()) &&
		providerValueKeys[node.Name().Text()] &&
		ast.IsObjectLiteralExpression(tsx.Parent(node)) &&
		isGlobalProvider(tsx.Parent(node))
	if isProviderValue {
		return middlewareValue(node.Initializer(), search)
	}
	return nil
}

func firstMiddleware(values []*ast.Node, search *coverageSearch) *AppliedModel {
	for _, value := range values {
		if applied := middlewareValue(value, search); applied != nil {
			return applied
		}
	}
	return nil
}

// `app.use(limiter).post('/login', handler)`: a mount earlier in the chain the route call ends.
func chainedMount(call *ast.Node, search *coverageSearch) *AppliedModel {
	for callee := securitybindings.StripExpression(call.Expression()); ast.IsPropertyAccessExpression(callee); {
		receiver := securitybindings.StripExpression(callee.Expression())
		if !ast.IsCallExpression(receiver) {
			return nil
		}
		if mounted := mountedBy(receiver, search); mounted != nil {
			return mounted
		}
		callee = securitybindings.StripExpression(receiver.Expression())
	}
	return nil
}

// What a call applies to the argument at `handlerIndex`: itself when it is a declared wrapper,
// middleware passed before the handler, or a mount earlier in its chain.
func appliedAround(call *ast.Node, handlerIndex int, search *coverageSearch) *AppliedModel {
	if declared, ok := calledModel(call, search); ok {
		return &AppliedModel{Model: declared, At: call}
	}
	arguments := tsx.Arguments(call)
	// `arguments.slice(0, handlerIndex)`: a negative index counts from the end.
	end := handlerIndex
	if end < 0 {
		end += len(arguments)
	}
	end = min(max(end, 0), len(arguments))
	if applied := firstMiddleware(arguments[:end], search); applied != nil {
		return applied
	}
	return chainedMount(call, search)
}

// A route registration: a wrapper or chained mount around it, then its middleware and handlers in the
// order they run. A handler before the protection may already do the work, so nothing after it counts.
func registrationProtection(call *ast.Node, search *coverageSearch) *AppliedModel {
	if wrapper, ok := calledModel(call, search); ok {
		return &AppliedModel{Model: wrapper, At: call}
	}
	if chained := chainedMount(call, search); chained != nil {
		return chained
	}
	for _, argument := range tsx.Arguments(call) {
		protection := middlewareValue(argument, search)
		if protection == nil {
			protection = protectionOf(argument, search, 0)
		}
		if protection != nil {
			return protection
		}
		if isHandlerLike(argument) {
			return nil
		}
	}
	return nil
}

// `withAuth(handler)` and `app.post('/login', limiter, handler)` around a reported handler.
func wrapperProtection(handler *ast.Node, search *coverageSearch) *AppliedModel {
	for inner, outer := handler, tsx.Parent(handler); outer != nil; inner, outer = outer, tsx.Parent(outer) {
		if ast.IsCallExpression(outer) && tsx.Unreparse(outer.Expression()) != inner {
			handlerIndex := slices.IndexFunc(tsx.Arguments(outer), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == inner })
			if applied := appliedAround(outer, handlerIndex, search); applied != nil {
				return applied
			}
		} else if !ast.IsOuterExpression(outer, ast.OEKAll) && !ast.IsAwaitExpression(outer) {
			return nil
		}
	}
	return nil
}

// A Nest route: the guards set on the handler or on its controller, then the handler itself.
func decoratedProtection(member *ast.Node, search *coverageSearch) *AppliedModel {
	owner := tsx.Parent(member)
	var decorators []*ast.Node
	if ast.CanHaveDecorators(member) {
		decorators = append(decorators, member.Decorators()...)
	}
	if ast.IsClassLike(owner) {
		decorators = append(decorators, owner.Decorators()...)
	}
	for _, decorator := range decorators {
		expression := decorator.Expression()
		var call *ast.Node
		if ast.IsCallExpression(expression) {
			call = expression
		}
		reference := expression
		if call != nil {
			reference = call.Expression()
		}
		if declared, ok := declaredModel(reference, search); ok {
			return &AppliedModel{Model: declared, At: expression}
		}
		if call != nil && guardDecorators[coverageCalleeName(call)] {
			if guards := firstMiddleware(tsx.Arguments(call), search); guards != nil {
				return guards
			}
		}
	}
	if ast.IsMethodDeclaration(member) {
		return leadingCall(member, search)
	}
	return nil
}

// The declared function that runs before the reported route's own work. Nil is the TS undefined.
func routeProtection(node *ast.Node, search *coverageSearch) *AppliedModel {
	if ast.IsSourceFile(node) {
		return nil
	}
	if decorator := tsx.FindAncestor(node, ast.IsDecorator); decorator != nil {
		return decoratedProtection(tsx.Parent(decorator), search)
	}
	if ast.IsCallExpression(node) {
		return registrationProtection(node, search)
	}
	route := node
	if parent := tsx.Parent(node); ast.IsIdentifier(node) && parent != nil && parent.Name() == node {
		route = parent
	}
	if protection := protectionOf(route, search, 0); protection != nil {
		return protection
	}
	return wrapperProtection(route, search)
}

// projectMount is `ProjectMount`: a declared function mounted for every route, with the `use` call that mounts it when
// there is one.
type projectMount struct {
	AppliedModel
	call *ast.Node
}

func mountsIn(source *ast.SourceFile, search *coverageSearch) []projectMount {
	var mounts []projectMount
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if mounted := mountedBy(node, search); mounted != nil {
			mount := projectMount{AppliedModel: *mounted}
			if ast.IsCallExpression(node) {
				mount.call = node
			}
			mounts = append(mounts, mount)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	return mounts
}

// The app or router a call registers on: `app` in `app.use(...)`, `app.post(...)` and
// `app.route('/login').post(...)`. Nil is the TS undefined.
func receiverOf(call *ast.Node) *ast.Node {
	callee := securitybindings.StripExpression(call.Expression())
	for ast.IsPropertyAccessExpression(callee) {
		receiver := securitybindings.StripExpression(callee.Expression())
		if !ast.IsCallExpression(receiver) {
			return receiver
		}
		callee = securitybindings.StripExpression(receiver.Expression())
	}
	return nil
}

// The declaration a receiver names, through imports, so the same app compares equal across uses. Nil is the TS
// undefined.
func receiverDeclaration(receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if receiver == nil {
		return nil
	}
	name := receiver
	if ast.IsPropertyAccessExpression(receiver) {
		name = receiver.Name()
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	target := symbol
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		target = typeChecker.GetAliasedSymbol(symbol)
	}
	if target == nil {
		return nil
	}
	if target.ValueDeclaration != nil {
		return target.ValueDeclaration
	}
	if len(target.Declarations) > 0 {
		return target.Declarations[0]
	}
	return nil
}

// The function body or file whose statements run a call in order. Nil is the TS undefined.
func executionBody(node *ast.Node) *ast.Node {
	scope := tsx.FindAncestor(tsx.Parent(node), func(ancestor *ast.Node) bool { return ast.IsFunctionLike(ancestor) || ast.IsSourceFile(ancestor) })
	if scope == nil || ast.IsSourceFile(scope) {
		return scope
	}
	return scope.Body()
}

// Records, under each router a `parent.use(...)` call mounts, the parent it is mounted on.
func addRouterMounts(node *ast.Node, typeChecker *checker.Checker, parents map[*ast.Node][]*ast.Node) {
	if !ast.IsCallExpression(node) {
		return
	}
	callee := securitybindings.StripExpression(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "use" {
		return
	}
	parent := receiverDeclaration(receiverOf(node), typeChecker)
	for _, argument := range tsx.Arguments(node) {
		value := securitybindings.StripExpression(argument)
		var mounted *ast.Node
		if ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
			mounted = receiverDeclaration(value, typeChecker)
		}
		if parent != nil && mounted != nil {
			parents[mounted] = append(parents[mounted], parent)
		}
	}
}

type routerParents map[*ast.Node][]*ast.Node

func parentRouters(program *rule.Program, source *ast.SourceFile, typeChecker *checker.Checker) routerParents {
	byFile := routerParentsByFile.InProgram(program, func() map[*ast.SourceFile]routerParents {
		return map[*ast.SourceFile]routerParents{}
	})
	if cached, known := byFile[source]; known {
		return cached
	}
	parents := routerParents{}
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		addRouterMounts(node, typeChecker, parents)
	})
	byFile[source] = parents
	return parents
}

// Whether a router declared at `router` is mounted, directly or through other routers, on `app`.
func mountedOnInFile(router *ast.Node, app *ast.Node, parents routerParents) bool {
	seen := map[*ast.Node]bool{router: true}
	queue := []*ast.Node{router}
	for len(queue) > 0 {
		current := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, parent := range parents[current] {
			if parent == app {
				return true
			}
			if seen[parent] {
				continue
			}
			seen[parent] = true
			queue = append(queue, parent)
		}
	}
	return false
}

// A mount covers the route when it runs whenever its function or file runs, and, in the route's own
// file, when it comes before the route and is on the route's app or one the route's router is mounted
// on. A mount in another file has no order or app the analysis can tie to the route, so the reason
// asks for that to be confirmed.
func mountCovers(mount projectMount, route *ast.Node, typeChecker *checker.Checker, program *compiler.Program) bool {
	if mount.call != nil {
		body := executionBody(mount.call)
		if body == nil || !runsOnEveryPath(mount.call, body) {
			return false
		}
	}
	if ast.GetSourceFileOfNode(mount.At) != ast.GetSourceFileOfNode(route) {
		return true
	}
	if mount.At.End() > route.Pos() {
		return false
	}
	var routeApp, mountApp *ast.Node
	if ast.IsCallExpression(route) {
		routeApp = receiverDeclaration(receiverOf(route), typeChecker)
	}
	if mount.call != nil {
		mountApp = receiverDeclaration(receiverOf(mount.call), typeChecker)
	}
	if routeApp == nil || mountApp == nil || routeApp == mountApp {
		return true
	}
	parents := parentRouters(rule.ProgramOf(program), ast.GetSourceFileOfNode(route), typeChecker)
	return mountedOnInFile(routeApp, mountApp, parents)
}

// isExported matches a function declaration or variable statement that carries `export`.
func projectModelCoverageIsExported(statement *ast.Node) bool {
	modifiers := statement.ModifierNodes()
	return slices.ContainsFunc(modifiers, func(modifier *ast.Node) bool { return modifier.Kind == ast.KindExportKeyword })
}

// The local name an export specifier exports: `a` in `export { a as b }`.
func exportedLocalName(specifier *ast.Node) *ast.Node {
	if name := specifier.AsExportSpecifier().PropertyName; name != nil {
		return name
	}
	return specifier.Name()
}

// The values a framework middleware file exports, which the framework runs before routes.
func exportedValues(source *ast.SourceFile) []*ast.Node {
	var values []*ast.Node
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(statement) {
			values = append(values, statement.Expression())
		} else if ast.IsExportDeclaration(statement) && statement.AsExportDeclaration().ExportClause != nil && ast.IsNamedExports(statement.AsExportDeclaration().ExportClause) {
			for _, element := range statement.AsExportDeclaration().ExportClause.Elements() {
				values = append(values, exportedLocalName(element))
			}
		} else if ast.IsFunctionDeclaration(statement) && projectModelCoverageIsExported(statement) {
			values = append(values, statement)
		} else if ast.IsVariableStatement(statement) && projectModelCoverageIsExported(statement) {
			values = append(values, statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes...)
		}
	}
	return values
}

// A `matcher` limits framework middleware to some routes, and which ones is not worked out here.
func isLimitedToMatcher(values []*ast.Node) bool {
	return slices.ContainsFunc(values, func(value *ast.Node) bool {
		if !ast.IsVariableDeclaration(value) || value.Initializer() == nil {
			return false
		}
		config := securitybindings.StripExpression(value.Initializer())
		return ast.IsObjectLiteralExpression(config) && hasProperty(config, "matcher")
	})
}

// Framework middleware runs before every route, so what its exports apply, the routes get. Nil is the TS undefined.
func frameworkMount(source *ast.SourceFile, search *coverageSearch) *AppliedModel {
	values := exportedValues(source)
	if isLimitedToMatcher(values) {
		return nil
	}
	for _, value := range values {
		exported := value
		if ast.IsVariableDeclaration(value) {
			exported = value.Initializer()
		}
		var applied *AppliedModel
		if exported != nil {
			applied = middlewareValue(exported, search)
		}
		if applied == nil {
			applied = protectionOf(value, search, 0)
		}
		if applied != nil {
			return applied
		}
	}
	return nil
}

// Every place the project mounts a declared function for all routes, found once per scan. A file
// that spells none of the declared names cannot use one, so it is not walked.
func projectMounts(program *compiler.Program, search *coverageSearch) []projectMount {
	byGroup := mountsByProgram.InProgram(rule.ProgramOf(program), func() map[authcryptoplaintext.ModelGroup][]projectMount {
		return map[authcryptoplaintext.ModelGroup][]projectMount{}
	})
	if cached, known := byGroup[search.group]; known {
		return cached
	}
	needles := search.models.Needles(search.group)
	frameworkFiles := map[*ast.SourceFile]bool{}
	for _, file := range injection.FrameworkMiddlewareFiles(program) {
		frameworkFiles[file] = true
	}
	mounts := []projectMount{}
	for _, source := range coreproject.ProjectSources(program) {
		if !slices.ContainsFunc(needles, func(needle string) bool { return strings.Contains(source.Text(), needle) }) {
			continue
		}
		var frameworkUse *AppliedModel
		if frameworkFiles[source] {
			frameworkUse = frameworkMount(source, search)
		}
		if frameworkUse != nil {
			mounts = append(mounts, projectMount{AppliedModel: *frameworkUse})
		} else {
			mounts = append(mounts, mountsIn(source, search)...)
		}
	}
	byGroup[search.group] = mounts
	return mounts
}

// DeclaredCoverage is the declared protection that applies to the route `node` reports, for a rule that looks for one. A
// mount for every route counts from anywhere in the project, as it does for the limiters the rules recognise by name,
// except one that may not run, and in the route's own file one registered after the route or on an app the route is not
// served by. Nil means no protection applies.
func DeclaredCoverage(node *ast.Node, ruleID string, inputs CoverageInputs) *Coverage {
	covered, known := CoveredRules.Get(ruleID)
	if !known || !inputs.Models.Has(covered.Group) {
		return nil
	}
	search := &coverageSearch{group: covered.Group, models: inputs.Models, checker: programChecker(inputs.Program)}
	if applied := routeProtection(node, search); applied != nil {
		return &Coverage{AppliedModel: *applied, Role: covered.Role, Mounted: false}
	}
	routeFile := ast.GetSourceFileOfNode(node)
	var mounts []projectMount
	for _, mount := range projectMounts(inputs.Program, search) {
		if mountCovers(mount, node, search.checker, inputs.Program) {
			mounts = append(mounts, mount)
		}
	}
	index := slices.IndexFunc(mounts, func(mount projectMount) bool { return ast.GetSourceFileOfNode(mount.At) == routeFile })
	if index < 0 && len(mounts) > 0 {
		index = 0
	}
	if index < 0 {
		return nil
	}
	return &Coverage{AppliedModel: AppliedModel{Model: mounts[index].Model, At: mounts[index].At}, Role: covered.Role, Mounted: true}
}
