// Port of lib/performance/request/phase5-rules.ts.
package requestnode2

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormormloop"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/rel/ormdrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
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

func checkGraphqlNPlusOneResolver(node *ast.Node, context *rule.Context) {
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
		// A named batch callback is only deferred work (e.g. DataLoader's batch function), not a direct resolver query.
		if ast.IsFunctionDeclaration(current) {
			return
		}
		if ast.IsVariableDeclaration(current) {
			initializer := tsx.Unreparse(current.Initializer())
			if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
				return
			}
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
	if queryCall == nil {
		queryCall = delegatedResolverQuery(node, context)
	}
	if queryCall != nil {
		context.Report(queryCall, "graphql-n-plus-one-resolver", "GraphQL field resolver executes a database or HTTP query per parent item without DataLoader batching.", "", nil)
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
		name := calledName(callee)
		if name == nil || name.Text() != "createContext" {
			return false
		}
		// A local function with a body is the application's own factory, not React's createContext.
		if ast.IsIdentifier(callee) {
			if calleeSymbol := typeChecker.GetSymbolAtLocation(callee); calleeSymbol != nil {
				return !slices.ContainsFunc(calleeSymbol.Declarations, func(declaration *ast.Node) bool {
					return ast.IsFunctionDeclaration(declaration) && declaration.Body() != nil
				})
			}
		}
		return true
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
	var valueAttribute *ast.Node
	for _, attribute := range node.Attributes().Properties() {
		if ast.IsJsxAttribute(attribute) && ast.IsIdentifier(attribute.Name()) && attribute.Name().Text() == "value" {
			valueAttribute = attribute
			break
		}
	}
	if valueAttribute == nil {
		return
	}
	initializer := tsx.Unreparse(valueAttribute.Initializer())
	if initializer == nil || !ast.IsJsxExpression(initializer) || initializer.Expression() == nil {
		return
	}
	expression := ast.SkipOuterExpressions(tsx.Unreparse(initializer.Expression()), ast.OEKAll)
	if !ast.IsObjectLiteralExpression(expression) && !ast.IsArrayLiteralExpression(expression) {
		return
	}
	// Module-level elements are evaluated once, so their literal is not recreated per render.
	if tsx.FindAncestor(node, ast.IsFunctionLike) == nil || !isReactContextExpression(target, context) {
		return
	}
	context.Report(valueAttribute, "react-context-value-recreated", "Inline object or array literal in Context.Provider value creates a new reference on every render; wrap it in useMemo.", "", nil)
}

// Phase5CliReason returns "" where the TS returns undefined.
func Phase5CliReason(sourceFile *ast.SourceFile, context *rule.Context) string {
	execution := sharedmisc.ClassifyExecutionContextOf(context, sourceFile, context.Program.TS)
	if execution.Runtime == sharedmisc.RuntimeCLITooling {
		return "CLI or build-tooling context."
	}
	return ""
}

// CheckPhase5PerfNode: cliReason "" is the TS's undefined.
func CheckPhase5PerfNode(node *ast.Node, sourceFile *ast.SourceFile, context *rule.Context, cliReason string) {
	switch node.Kind {
	case ast.KindCallExpression:
		var reason *string
		if cliReason != "" {
			reason = &cliReason
		}
		ormdrizzle.CheckUnboundedPromiseAll(node, context, reason)
		checkMongooseMissingLean(node, sourceFile, context)
		checkMikroOrmIdentityMap(node, context)
		checkSequelizeMissingRaw(node, sourceFile, context)
		checkNodeEventListenerLeak(node, context)
		checkJsonStringifyInLoop(node, context, cliReason)
	case ast.KindMethodDeclaration, ast.KindFunctionExpression, ast.KindArrowFunction:
		checkGraphqlNPlusOneResolver(node, context)
	case ast.KindJsxOpeningElement, ast.KindJsxSelfClosingElement:
		checkReactContextValueRecreated(node, context)
	}
}

func collectPhase5PerfFindings(sourceFile *ast.SourceFile, context *rule.Context) {
	if requestnode.IsTestSource(context.FS(), sourceFile.FileName()) {
		return
	}
	cliReason := Phase5CliReason(sourceFile, context)
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		CheckPhase5PerfNode(node, sourceFile, context, cliReason)
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
}
