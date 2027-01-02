package requestnode2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/ormdrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	gqlRootTypes        = map[string]bool{"Query": true, "Mutation": true, "Subscription": true}
	gqlDecorators       = map[string]bool{"ResolveField": true, "ResolveProperty": true}
	gqlParentDecorators = map[string]bool{"Parent": true, "Root": true}
	dbHTTPMethods       = map[string]bool{
		"findMany": true, "findUnique": true, "findUniqueOrThrow": true, "findFirst": true, "findFirstOrThrow": true,
		"findOne": true, "findById": true, "findByPk": true, "find": true, "query": true, "execute": true, "select": true,
		"get": true, "post": true, "put": true, "patch": true, "delete": true,
	}
	inMemoryCollections  = map[string]bool{"Map": true, "ReadonlyMap": true, "Set": true, "ReadonlySet": true, "WeakMap": true, "WeakSet": true}
	httpReceivers        = map[string]bool{"axios": true, "got": true, "ky": true, "undici": true, "http": true, "https": true}
	getClientPackages    = []string{"@nestjs/axios", "better-sqlite3", "@types/better-sqlite3", "sqlite3"}
	resolverOwnerPattern = jsre.MustCompile("resolver", "i")
	parentNamePattern    = jsre.MustCompile("^(?:parent|root)$", "")
	dataLoaderPattern    = jsre.MustCompile("dataloader", "i")
)

// graphql-n-plus-one-resolver
func hasGraphqlDecorator(node *ast.Node, names map[string]bool) bool {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		expression := ast.SkipOuterExpressions(tsx.Unreparse(modifier.Expression()), ast.OEKAll)
		if ast.IsIdentifier(expression) && names[expression.Text()] {
			return true
		}
		if ast.IsCallExpression(expression) {
			callee := tsx.Unreparse(expression.Expression())
			if ast.IsIdentifier(callee) && names[callee.Text()] {
				return true
			}
		}
	}
	return false
}

func isResolverMapField(function *ast.Node) bool {
	property := tsx.Parent(function)
	if property == nil {
		return false
	}
	var fieldObject *ast.Node
	if ast.IsMethodDeclaration(function) && ast.IsObjectLiteralExpression(property) {
		fieldObject = property
	} else if ast.IsPropertyAssignment(property) && tsx.Unreparse(property.Initializer()) == function && ast.IsObjectLiteralExpression(tsx.Parent(property)) {
		fieldObject = tsx.Parent(property)
	}
	if fieldObject == nil {
		return false
	}
	typeProperty := tsx.Parent(fieldObject)
	if typeProperty == nil || !ast.IsPropertyAssignment(typeProperty) || tsx.Unreparse(typeProperty.Initializer()) != fieldObject {
		return false
	}
	typeName, _ := perfanalysis.PropertyName(typeProperty)
	if typeName == "" || gqlRootTypes[typeName] {
		return false
	}
	resolverMap := tsx.Parent(typeProperty)
	if !ast.IsObjectLiteralExpression(resolverMap) {
		return false
	}
	owner := tsx.Parent(resolverMap)
	if ast.IsVariableDeclaration(owner) && ast.IsIdentifier(owner.Name()) && resolverOwnerPattern.Test(owner.Name().Text()) {
		return true
	}
	parameters := tsx.Parameters(function)
	return len(parameters) >= 1 && ast.IsIdentifier(parameters[0].Name()) && parentNamePattern.Test(parameters[0].Name().Text())
}

func isGraphqlFieldResolver(node *ast.Node) bool {
	if ast.IsMethodDeclaration(node) && hasGraphqlDecorator(node, gqlDecorators) {
		return true
	}
	return (ast.IsMethodDeclaration(node) || ast.IsFunctionExpression(node) || ast.IsArrowFunction(node)) && isResolverMapField(node)
}

func usesDataLoader(function *ast.Node) bool {
	return requestsql.ContainsMatchingNode(function, func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && dataLoaderPattern.Test(node.Text()) {
			return true
		}
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := tsx.Unreparse(node.Expression())
		return ast.IsPropertyAccessExpression(callee) && (callee.Name().Text() == "load" || callee.Name().Text() == "loadMany")
	}, false)
}

func isDbOrHttpCall(node *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := ast.SkipOuterExpressions(tsx.Unreparse(node.Expression()), ast.OEKAll)
	if ast.IsIdentifier(callee) {
		return callee.Text() == "fetch" || callee.Text() == "knex"
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	method := callee.Name().Text()
	if !dbHTTPMethods[method] {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	typeChecker := context.Checker
	if method == "find" || method == "select" {
		arguments := tsx.Arguments(node)
		if len(arguments) > 0 {
			first := tsx.Unreparse(arguments[0])
			if ast.IsArrowFunction(first) || ast.IsFunctionExpression(first) {
				return false
			}
		}
		source := receiver
		if ast.IsIdentifier(receiver) {
			if initializer := requestsql.ConstSource(receiver, typeChecker); initializer != nil {
				source = initializer
			}
		}
		receiverType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(receiver))
		if ast.IsArrayLiteralExpression(source) || (typeChecker.GetPropertyOfType(receiverType, "length") != nil && typeChecker.GetPropertyOfType(receiverType, "findIndex") != nil) {
			return false
		}
	}
	owner, known := collections.StandardInterface(node, typeChecker)
	if !known {
		if symbol := typeChecker.GetTypeAtLocation(receiver).Symbol(); symbol != nil {
			owner = symbol.Name
		}
	}
	if inMemoryCollections[owner] {
		return false
	}
	if method != "get" {
		return true
	}
	// A generic get can be an in-memory read. Require independent client or return-type evidence.
	receiver = sharedmisc.UnwrapExpression(receiver)
	name := receiver
	if ast.IsPropertyAccessExpression(receiver) {
		name = receiver.Name()
	}
	return (ast.IsIdentifier(name) && httpReceivers[name.Text()]) || isPackageType(context, receiver, getClientPackages, nil) ||
		typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(node), "then") != nil
}

func callsProjectQuery(call *ast.Node, context *rule.Context) bool {
	if !ast.IsPropertyAccessExpression(sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))) {
		return false
	}
	if context.Checker.GetPropertyOfType(context.Checker.GetTypeAtLocation(call), "then") == nil {
		return false
	}
	method := ormormloop.SignatureDeclaration(call, context.Checker)
	if !ormormloop.IsProjectFunction(method) || !ast.IsMethodDeclaration(method) || usesDataLoader(method.Body()) {
		return false
	}
	// Follow one call edge and stop at functions that the service method may never invoke.
	return requestsql.ContainsMatchingNode(method.Body(), func(node *ast.Node) bool { return isDbOrHttpCall(node, context) }, true)
}

func delegatedResolverQuery(resolver *ast.Node, context *rule.Context) *ast.Node {
	body := tsx.Unreparse(resolver.Body())
	if body == nil {
		return nil
	}
	decorated := ast.IsMethodDeclaration(resolver) && hasGraphqlDecorator(resolver, gqlDecorators)
	symbols := map[*ast.Symbol]bool{}
	for index, parameter := range tsx.Parameters(resolver) {
		if !decorated && index > 0 {
			break
		}
		if decorated && !hasGraphqlDecorator(parameter, gqlParentDecorators) {
			continue
		}
		for _, name := range requestsql.BindingIdentifiers(parameter.Name(), nil) {
			if symbol := requestsql.ValueSymbol(name, context.Checker); symbol != nil {
				symbols[symbol] = true
			}
		}
	}
	if len(symbols) == 0 {
		return nil
	}
	var readsList *bool
	var query *ast.Node
	requestsql.ContainsMatchingNode(body, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || !slices.ContainsFunc(tsx.Arguments(node), func(argument *ast.Node) bool {
			return dependsOnSymbols(tsx.Unreparse(argument), symbols, context.Checker, 0)
		}) {
			return false
		}
		if !callsProjectQuery(node, context) {
			if readsList == nil {
				result := listParent(resolver, context)
				readsList = &result
			}
			if !*readsList || !forwardsKeyToQuery(node, symbols, serviceTraversal{context: context, usesDataLoader: usesDataLoader}, maxServiceHops) {
				return false
			}
		}
		query = node
		return true
	}, true)
	return query
}

func resolverCallsBinding(resolver, declaration *ast.Node, calls int, context *rule.Context) bool {
	if !ast.IsIdentifier(declaration.Name()) || !coresyntaxast.IsConstDeclaration(declaration) {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(declaration.Name(), resolver.Body(), context.Checker) {
		if coresyntaxast.EnclosingFunction(reference) == resolver && resolverCalls(resolver, reference, calls, context) {
			return true
		}
	}
	return false
}

func resolverCalls(resolver, expression *ast.Node, calls int, context *rule.Context) bool {
	for remaining := calls; remaining > 0; remaining-- {
		callee := sharedmisc.OutermostExpression(expression)
		parent := tsx.Parent(callee)
		// Only follow a const initialized by a call we just consumed. Each hop reduces the required call depth.
		if remaining < calls && ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == callee {
			return resolverCallsBinding(resolver, parent, remaining, context)
		}
		if !ast.IsCallExpression(parent) || tsx.Unreparse(parent.Expression()) != callee {
			return false
		}
		expression = parent
	}
	return true
}

func resolverInvokesCallback(resolver, callback *ast.Node, context *rule.Context) bool {
	// Returning a function creates it without running it. Each returned layer needs another call.
	for calls := 1; callback != resolver; calls++ {
		if callback.BodyData().AsteriskToken != nil {
			return false
		}
		parent := tsx.Parent(sharedmisc.OutermostExpression(callback))
		if ast.IsReturnStatement(parent) || ast.IsArrowFunction(parent) {
			callback = coresyntaxast.EnclosingFunction(callback)
			continue
		}
		if !ast.IsVariableDeclaration(parent) {
			return calls == 1 || resolverCalls(resolver, callback, calls, context)
		}
		return resolverCallsBinding(resolver, parent, calls, context)
	}
	return false
}

// A lookup table named "resolvers" can dispatch handlers by ID. A GraphQL
// resolver map receives an arguments object second, never a scalar key.
func scalarLookupHandler(node *ast.Node, context *rule.Context) bool {
	if ast.IsMethodDeclaration(node) && !ast.IsObjectLiteralExpression(tsx.Parent(node)) {
		return false
	}
	parameters := tsx.Parameters(node)
	if len(parameters) != 2 || !ast.IsIdentifier(parameters[0].Name()) || !ast.IsIdentifier(parameters[1].Name()) {
		return false
	}
	first := parameters[0].Name().Text()
	if first != "context" && first != "ctx" {
		return false
	}
	key := context.Checker.GetTypeAtLocation(parameters[1].Name())
	return key.Flags()&(checker.TypeFlagsStringLike|checker.TypeFlagsNumberLike) != 0
}

func checkGraphqlNPlusOneResolver(node *ast.Node, context *rule.Context) {
	const ruleID = "graphql-n-plus-one-resolver"
	proofOnly := context.Scan.ProofOnly(ruleID)
	if proofOnly && (!ast.IsMethodDeclaration(node) || decoratorCall(node, "ResolveField") == nil) {
		return
	}
	body := tsx.Unreparse(node.Body())
	if body == nil || !isGraphqlFieldResolver(node) {
		return
	}
	var queryCall *ast.Node
	var findQuery func(*ast.Node)
	findQuery = func(current *ast.Node) {
		if queryCall != nil {
			return
		}
		// A named batch callback can be passed to DataLoader without being run by the resolver.
		if ast.IsFunctionDeclaration(current) {
			return
		}
		if (ast.IsArrowFunction(current) || ast.IsFunctionExpression(current)) && !resolverInvokesCallback(node, current, context) {
			return
		}
		if ast.IsNewExpression(current) {
			expression := tsx.Unreparse(current.Expression())
			if (ast.IsIdentifier(expression) && dataLoaderPattern.Test(expression.Text())) ||
				(ast.IsPropertyAccessExpression(expression) && dataLoaderPattern.Test(expression.Name().Text())) {
				return
			}
		}
		if isDbOrHttpCall(current, context) {
			queryCall = current
			return
		}
		tsx.ForEachChild(current, findQuery)
	}
	findQuery(body)
	var details *rule.Object
	if queryCall == nil {
		queryCall = delegatedResolverQuery(node, context)
		if queryCall != nil && confirmedListRead(node, queryCall, context) {
			details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.GraphQLListRead)
		}
	}
	if queryCall != nil && (!proofOnly || details != nil) && !scalarLookupHandler(node, context) {
		context.Report(queryCall, ruleID, "GraphQL field resolver executes a database or HTTP query per parent item without DataLoader batching.", "", details)
	}
}

// react-context-value-recreated
func isReactContextExpression(expression *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	typ := typeChecker.GetTypeAtLocation(expression)
	typeSymbol := typ.Symbol()
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var initializer *ast.Node
	if symbol != nil && symbol.ValueDeclaration != nil && ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		if value := tsx.Unreparse(symbol.ValueDeclaration.Initializer()); value != nil {
			initializer = ast.SkipOuterExpressions(value, ast.OEKAll)
		}
	}
	if initializer != nil && ast.IsObjectLiteralExpression(initializer) {
		return false
	}
	// An application type merely named Context is not React's; React's lives in a declaration file.
	isReactNamedContext := typeSymbol != nil && typeSymbol.Name == "Context" && slices.ContainsFunc(typeSymbol.Declarations, func(declaration *ast.Node) bool {
		return ast.GetSourceFileOfNode(declaration).IsDeclarationFile
	})
	if isReactNamedContext || (typeChecker.GetPropertyOfType(typ, "Provider") != nil && typeChecker.GetPropertyOfType(typ, "Consumer") != nil) {
		return true
	}
	if initializer != nil && ast.IsCallExpression(initializer) {
		callee := ast.SkipOuterExpressions(tsx.Unreparse(initializer.Expression()), ast.OEKAll)
		if imported, known := collections.ImportedName(callee, typeChecker, collections.REACT_MODULES); known {
			return imported == "createContext"
		}
		name := calledName(callee)
		if name == nil || name.Text() != "createContext" {
			return false
		}
		// A local function with a body is the application's own factory, not React's createContext.
		calleeSymbol := typeChecker.GetSymbolAtLocation(name)
		if calleeSymbol != nil && calleeSymbol.Flags&ast.SymbolFlagsAlias != 0 {
			calleeSymbol = typeChecker.GetAliasedSymbol(calleeSymbol)
		}
		if calleeSymbol != nil {
			return !slices.ContainsFunc(calleeSymbol.Declarations, func(declaration *ast.Node) bool {
				if ast.IsVariableDeclaration(declaration) || ast.IsPropertyAssignment(declaration) {
					value := sharedmisc.UnwrapExpression(declaration.Initializer())
					return value != nil && (ast.IsArrowFunction(value) || ast.IsFunctionExpression(value))
				}
				return (ast.IsFunctionDeclaration(declaration) || ast.IsMethodDeclaration(declaration)) && declaration.Body() != nil
			})
		}
		return true
	}
	return false
}

// Later JSX props replace earlier ones. An unresolved spread can replace the value too.
func contextValueAttribute(node *ast.Node, context *rule.Context) *ast.Node {
	for _, attribute := range slices.Backward(node.Attributes().Properties()) {
		if ast.IsJsxSpreadAttribute(attribute) {
			object := sharedmisc.UnwrapExpression(attribute.Expression())
			if !ast.IsObjectLiteralExpression(object) {
				return nil
			}
			options := coresyntaxast.EffectivePropertyOptions{Checker: context.Checker, GuardSpreadGetters: true}
			property, unknown := coresyntaxast.EffectiveProperty(object, "value", &options, 0)
			if unknown || (property != nil && !ast.IsPropertyAssignment(property)) {
				return nil
			}
			if property != nil {
				return property
			}
			continue
		}
		if ast.IsIdentifier(attribute.Name()) && attribute.Name().Text() == "value" {
			return attribute
		}
	}
	return nil
}

func memoizedContextElement(owner *ast.Node, context *rule.Context) bool {
	callback := sharedmisc.OutermostExpression(owner)
	call := tsx.Parent(callback)
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	args := tsx.Arguments(call)
	name, ok := collections.ImportedName(call.Expression(), context.Checker, collections.REACT_MODULES)
	if !ok {
		return false
	}
	// Lazy state initializers create the element on mount, not on each render.
	switch name {
	case "useState":
		return len(args) == 1 && args[0] == callback
	case "useReducer":
		return len(args) == 3 && args[2] == callback
	case "useMemo":
		if len(args) != 2 || args[0] != callback {
			return false
		}
		dependencies := sharedmisc.UnwrapExpression(args[1])
		return ast.IsArrayLiteralExpression(dependencies) && len(dependencies.Elements()) == 0
	}
	return false
}

func checkReactContextValueRecreated(node *ast.Node, context *rule.Context) {
	target := node.TagName()
	if ast.IsPropertyAccessExpression(target) && target.Name().Text() == "Provider" {
		target = tsx.Unreparse(target.Expression())
	}
	if !ast.IsExpression(target) {
		return
	}
	valueAttribute := contextValueAttribute(node, context)
	if valueAttribute == nil {
		return
	}
	initializer := tsx.Unreparse(valueAttribute.Initializer())
	if initializer != nil && ast.IsJsxExpression(initializer) {
		initializer = initializer.Expression()
	}
	if initializer == nil {
		return
	}
	expression := sharedmisc.UnwrapExpression(initializer)
	if !ast.IsObjectLiteralExpression(expression) && !ast.IsArrayLiteralExpression(expression) {
		return
	}
	// Module-level elements are evaluated once, so their literal is not recreated per render.
	owner := tsx.FindAncestor(node, ast.IsFunctionLike)
	if owner == nil {
		return
	}
	var details *rule.Object
	if (forwardsContextProps(node, target, owner, expression, context) || rerendersWithoutValueChange(node, owner, expression, context)) &&
		!usesReactCompiler(context) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.FreshProviderValue)
	} else if context.Scan.ProofOnly("react-context-value-recreated") {
		return
	}
	if !isReactContextExpression(target, context) || memoizedContextElement(owner, context) {
		return
	}
	context.Report(valueAttribute, "react-context-value-recreated", "Inline object or array literal in Context.Provider value creates a new reference on every render; wrap it in useMemo.", "", details)
}

// Phase5CliReason returns "" where the TS returns undefined.
func Phase5CliReason(sourceFile *ast.SourceFile, context *rule.Context) string {
	execution := sharedmisc.ClassifyExecutionContextOf(context, sourceFile, context.Program.TS)
	if execution.Runtime == sharedmisc.RuntimeCLITooling {
		return "CLI or build-tooling context."
	}
	return ""
}

type phase5ChecksForFile struct {
	promiseAll, mongoose, mikroORM, sequelize, listener, stringify, graphql, provider bool
	cliChecked                                                                        bool
	cliReason                                                                         string
}

func phase5FileChecks(context *rule.Context) *phase5ChecksForFile {
	skipped := context.Scan.SkipRules
	return &phase5ChecksForFile{
		promiseAll: !skipped["unbounded-promise-all"],
		mongoose:   !skipped["mongoose-missing-lean"],
		mikroORM:   !skipped["mikroorm-missing-identity-map-bypass"],
		sequelize:  !skipped["sequelize-missing-raw"],
		listener:   !skipped["node-event-listener-leak"],
		stringify:  !skipped["json-stringify-in-loop"],
		graphql:    !skipped["graphql-n-plus-one-resolver"],
		provider:   !skipped["react-context-value-recreated"],
	}
}

func (checks *phase5ChecksForFile) runtimeReason(context *rule.Context) string {
	if !checks.cliChecked {
		checks.cliReason = Phase5CliReason(context.File, context)
		checks.cliChecked = true
	}
	return checks.cliReason
}

func (checks *phase5ChecksForFile) runtimeMethod(call *ast.Node, context *rule.Context) string {
	if !checks.promiseAll && !checks.stringify {
		return ""
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	method, _ := coresyntaxast.StaticMemberName(callee)
	// The stringify rule verifies the global and loop before it needs a runtime.
	if method == "stringify" && checks.stringify {
		return method
	}
	if !checks.promiseAll || (method != "all" && method != "allSettled") || len(call.Arguments()) == 0 {
		return ""
	}
	if context.Scan.ProofOnly("unbounded-promise-all") && (method == "allSettled" || !ast.IsExpressionStatement(tsx.Parent(call))) {
		return ""
	}
	if !checks.cliChecked && !coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "Promise", context.Checker) {
		return ""
	}
	checks.runtimeReason(context)
	return method
}

func CheckPhase5PerfNode(context *rule.Context, node *ast.Node) {
	checks := phase5Checks.InFile(context, func() *phase5ChecksForFile { return phase5FileChecks(context) })
	switch node.Kind {
	case ast.KindCallExpression:
		method := checks.runtimeMethod(node, context)
		if method == "all" || method == "allSettled" {
			var reason *string
			if checks.cliReason != "" {
				reason = &checks.cliReason
			}
			ormdrizzle.CheckUnboundedPromiseAll(node, context, reason)
		}
		if checks.mongoose {
			checkMongooseMissingLean(node, context.File, context)
		}
		if checks.mikroORM {
			checkMikroOrmIdentityMap(node, context)
		}
		if checks.sequelize {
			checkSequelizeMissingRaw(node, context.File, context)
		}
		if checks.listener {
			checkNodeEventListenerLeak(node, context)
		}
		if method == "stringify" {
			checkJsonStringifyInLoop(node, context, checks)
		}
	case ast.KindMethodDeclaration, ast.KindFunctionExpression, ast.KindArrowFunction:
		if checks.graphql {
			checkGraphqlNPlusOneResolver(node, context)
		}
	case ast.KindJsxOpeningElement, ast.KindJsxSelfClosingElement:
		if checks.provider {
			checkReactContextValueRecreated(node, context)
		}
	}
}
