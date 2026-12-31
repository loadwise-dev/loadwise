// webhook-missing-idempotency-check: a webhook handler that inserts a row has to claim the event
// identity atomically and give up when the delivery is a duplicate.
package requestwebhook

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreuncaught"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestframework"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// databasePackages is DATABASE_PACKAGES; it is built once and never written.
var databasePackages = append(append([]string{}, requestframework.SQL_QUERY_PACKAGES...),
	"mongoose",
	"sequelize",
	"typeorm",
	"drizzle-orm",
	"mongodb",
	"@adonisjs/lucid",
)

// Lucid's `firstOrCreate` and `updateOrCreate` look the row up before inserting it, so concurrent
// deliveries can both pass the lookup.
var insertMethods = map[string]bool{
	"create":         true,
	"createMany":     true,
	"insert":         true,
	"insertOne":      true,
	"insertMany":     true,
	"bulkCreate":     true,
	"firstOrCreate":  true,
	"updateOrCreate": true,
}
var insertSqlRe = jsre.MustCompile(`^\s*insert\b`, "i")
var idempotentInsertSqlRe = jsre.MustCompile(`\bon\s+conflict\s*\(\s*"?(event_?id)"?\s*\)\s+do\s+nothing\b`, "i")
var eventIdFields = map[string]bool{"eventId": true, "event_id": true}
var generatedSqlId = jsre.MustCompile(`^(?:pg_catalog\.)?(?:gen_random_uuid|uuid_generate_v4|uuidv4)\s*\(\s*\)$`, "i")
var drizzlePackages = []string{"drizzle-orm"}

func isDatabaseCall(callee *ast.Node, context *model.PerformanceRuleContext) bool {
	return perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, databasePackages)
}

func unwrapConflictTarget(expression *ast.Node) *ast.Node {
	inner := sharedmisc.UnwrapExpression(expression)
	if ast.IsArrayLiteralExpression(inner) && len(inner.Elements()) == 1 {
		return sharedmisc.UnwrapExpression(inner.Elements()[0])
	}
	return inner
}

// insertRows returns ok false where the TypeScript returns undefined.
func insertRows(argument *ast.Node) ([]*ast.Node, bool) {
	if argument == nil {
		return nil, false
	}
	expression := sharedmisc.UnwrapExpression(argument)
	if ast.IsObjectLiteralExpression(expression) {
		return []*ast.Node{expression}, true
	}
	if !ast.IsArrayLiteralExpression(expression) || len(expression.Elements()) == 0 {
		return nil, false
	}
	rows := []*ast.Node{}
	for _, element := range expression.Elements() {
		inner := sharedmisc.UnwrapExpression(element)
		if !ast.IsObjectLiteralExpression(inner) {
			return nil, false
		}
		rows = append(rows, inner)
	}
	return rows, true
}

// Recognize the narrow Drizzle chain that inserts an event ID and ignores conflicts on that column. requestSymbol is
// nil where the TypeScript passes undefined.
func hasEventConflictTarget(insert *ast.Node, context *model.PerformanceRuleContext, requestSymbol *ast.Symbol) bool {
	var table *ast.Node
	if insertArguments := tsx.Arguments(insert); len(insertArguments) > 0 {
		table = tsx.Unreparse(insertArguments[0])
	}
	values := chainedCall(insert, "values")
	var conflict *ast.Node
	if values != nil {
		conflict = chainedCall(values, "onConflictDoNothing")
	}
	var options *ast.Node
	if conflict != nil {
		if conflictArguments := tsx.Arguments(conflict); len(conflictArguments) > 0 {
			options = sharedmisc.UnwrapExpression(conflictArguments[0])
		}
	}
	var rows []*ast.Node
	rowsFound := false
	if values != nil {
		if valuesArguments := tsx.Arguments(values); len(valuesArguments) > 0 {
			rows, rowsFound = insertRows(valuesArguments[0])
		}
	}
	if table == nil || !ast.IsIdentifier(table) || !rowsFound || options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	target, unknown := coresyntaxast.EffectiveProperty(options, "target", nil, 0)
	if target == nil || unknown || !ast.IsPropertyAssignment(target) {
		return false
	}
	column := unwrapConflictTarget(target.Initializer())
	if !ast.IsPropertyAccessExpression(column) ||
		!ast.IsIdentifier(tsx.Unreparse(column.Expression())) ||
		!eventIdFields[column.Name().Text()] {
		return false
	}
	binding := context.Checker.GetSymbolAtLocation(table)
	if binding == nil || binding != context.Checker.GetSymbolAtLocation(tsx.Unreparse(column.Expression())) {
		return false
	}
	for _, row := range rows {
		value, valueUnknown := coresyntaxast.EffectiveProperty(row, column.Name().Text(), nil, 0)
		if value == nil || valueUnknown || (!ast.IsPropertyAssignment(value) && !ast.IsShorthandPropertyAssignment(value)) {
			return false
		}
		var written *ast.Node
		if ast.IsPropertyAssignment(value) {
			written = value.Initializer()
		} else {
			written = value.Name()
		}
		if requestSymbol == nil {
			if !stableClaimKeyShape(written, context.Checker) {
				return false
			}
			continue
		}
		if !isStableRequestEventId(context.FS(), written, requestSymbol, context.Checker, map[*ast.Symbol]bool{}) {
			return false
		}
	}
	return true
}

// chainedCall returns nil where the TypeScript returns undefined.
func chainedCall(call *ast.Node, method string) *ast.Node {
	member := tsx.Parent(call)
	if !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()) != call || member.Name().Text() != method {
		return nil
	}
	if outer := tsx.Parent(member); ast.IsCallExpression(outer) && tsx.Unreparse(outer.Expression()) == member {
		return outer
	}
	return nil
}

// isInsertWithoutConflictHandling: requestSymbol is nil where the TypeScript passes undefined.
func isInsertWithoutConflictHandling(call *ast.Node, callee *ast.Node, context *model.PerformanceRuleContext, requestSymbol *ast.Symbol) bool {
	if !isDatabaseCall(callee, context) {
		return false
	}
	methodName := callee.Name().Text()
	if insertMethods[methodName] {
		return !(methodName == "insert" &&
			perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, drizzlePackages) &&
			hasEventConflictTarget(call, context, requestSymbol))
	}
	if !requestframework.SQL_QUERY_METHODS[methodName] {
		return false
	}
	var sqlArgument *ast.Node
	if callArguments := tsx.Arguments(call); len(callArguments) > 0 {
		sqlArgument = callArguments[0]
	}
	sql, ok := requestframework.StaticSqlText(sqlArgument)
	if !ok || sql == "" || !insertSqlRe.Test(sql) {
		return false
	}
	conflictMatch := idempotentInsertSqlRe.Exec(sql)
	if conflictMatch == nil {
		return true
	}
	conflictGroup, _ := conflictMatch.Group(1)
	conflictTarget := jskit.ToLowerCase(conflictGroup)
	insert := requestsql.TopLevelInsertValues(sql)
	eventId := -1
	if insert != nil {
		for index, column := range insert.Columns {
			if column == conflictTarget {
				eventId = index
				break
			}
		}
	}
	if eventId < 0 {
		return false
	}
	generated := ""
	if eventId < len(insert.Values) {
		generated = insert.Values[eventId]
	}
	return generatedSqlId.Test(generated)
}

// constVariableInitializer returns nil where the TypeScript returns undefined.
func constVariableInitializer(symbol *ast.Symbol) *ast.Node {
	declaration := symbol.ValueDeclaration
	if declaration == nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	for declaration != nil &&
		(ast.IsBindingElement(declaration) || ast.IsObjectBindingPattern(declaration) || ast.IsArrayBindingPattern(declaration)) {
		declaration = tsx.Parent(declaration)
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		declaration.Initializer() == nil ||
		!coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
		return nil
	}
	return sharedmisc.UnwrapExpression(declaration.Initializer())
}

func identifierReferencesSymbol(identifier *ast.Node, target *ast.Symbol, typeChecker *checker.Checker, visited map[*ast.Symbol]bool) bool {
	symbol := requestsql.ValueSymbol(identifier, typeChecker)
	if symbol == target {
		return true
	}
	if symbol == nil || visited[symbol] {
		return false
	}
	initializer := constVariableInitializer(symbol)
	if initializer == nil {
		return false
	}
	visited[symbol] = true
	return valueReferencesSymbol(initializer, target, typeChecker, visited)
}

func valueReferencesSymbol(node *ast.Node, target *ast.Symbol, typeChecker *checker.Checker, visited map[*ast.Symbol]bool) bool {
	found := false
	var visit func(current *ast.Node)
	visit = func(current *ast.Node) {
		if found || ast.IsFunctionLike(current) {
			return
		}
		if ast.IsIdentifier(current) && identifierReferencesSymbol(current, target, typeChecker, visited) {
			found = true
			return
		}
		tsx.ForEachChild(current, visit)
	}
	visit(node)
	return found
}

var stableEventIdNameRe = jsre.MustCompile(`^(?:id|(?:event|webhook|delivery|message|svix)[_-]?id|x-(?:github-delivery|webhook-id|event-id))$`, "i")

func stableClaimKeyShape(node *ast.Node, typeChecker *checker.Checker) bool {
	expression := sharedmisc.UnwrapExpression(node)
	if ast.IsIdentifier(expression) {
		return stableEventIdNameRe.Test(expression.Text()) &&
			requestframework.ClaimKeyDerivesFromRequest(expression, nil, typeChecker, nil)
	}
	if ast.IsPropertyAccessExpression(expression) {
		name := expression.Name().Text()
		return stableEventIdNameRe.Test(name) &&
			requestframework.ClaimKeyDerivesFromRequest(expression.Expression(), &name, typeChecker, nil)
	}
	if ast.IsElementAccessExpression(expression) {
		key := sharedmisc.UnwrapExpression(expression.AsElementAccessExpression().ArgumentExpression)
		if key == nil || !ast.IsStringLiteralLike(key) || !stableEventIdNameRe.Test(key.Text()) {
			return false
		}
		text := key.Text()
		return requestframework.ClaimKeyDerivesFromRequest(expression.Expression(), &text, typeChecker, nil)
	}
	if ast.IsBinaryExpression(expression) {
		binary := expression.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindQuestionQuestionToken || binary.OperatorToken.Kind == ast.KindBarBarToken {
			return stableClaimKeyShape(binary.Left, typeChecker) && stableClaimKeyShape(binary.Right, typeChecker)
		}
	}
	return false
}

// bindingPropertyName returns ok false where the TypeScript returns undefined.
func bindingPropertyName(declaration *ast.Node) (string, bool) {
	if !ast.IsBindingElement(declaration) {
		return "", false
	}
	if propertyName := declaration.AsBindingElement().PropertyName; propertyName != nil {
		if ast.IsIdentifier(propertyName) || ast.IsStringLiteral(propertyName) {
			return propertyName.Text(), true
		}
		return "", false
	}
	if ast.IsIdentifier(declaration.Name()) {
		return declaration.Name().Text(), true
	}
	return "", false
}

// `req.get('X-GitHub-Delivery')` and `req.header('x-webhook-id')` read the header that
// `req.headers['x-github-delivery']` reads. Only a literal event-ID name on a request header getter
// qualifies, so arbitrary request-dependent calls stay unstable claim keys.
var requestHeaderGetters = map[string]bool{"get": true, "header": true}

func isRequestEventIdHeader(call *ast.Node, requestSymbol *ast.Symbol, typeChecker *checker.Checker, visited map[*ast.Symbol]bool) bool {
	callee := requestframework.PropertyAccessCallee(call)
	if callee == nil || !requestHeaderGetters[callee.Name().Text()] || len(tsx.Arguments(call)) != 1 {
		return false
	}
	header := sharedmisc.UnwrapExpression(tsx.Arguments(call)[0])
	if !ast.IsStringLiteralLike(header) || !stableEventIdNameRe.Test(header.Text()) {
		return false
	}
	return valueReferencesSymbol(callee.Expression(), requestSymbol, typeChecker, visited)
}

// `@Headers('x-github-delivery') deliveryId` is the delivery identity itself: Nest injects the named
// header, so a bare reference to that parameter is a stable claim key without a request member read.
// Only the framework decorator injects it, so a project look-alike by that name does not. `@Header`
// is the method decorator that sets a response header, not an inbound parameter source.
var eventIdHeaderDecorators = map[string]bool{"Headers": true, "Body": true}
var nestCommonPackages = []string{"@nestjs/common"}

// nestEventIdHeaderDecorator has a leading fileSystem parameter: DeclaredInPackage reads the file system.
func nestEventIdHeaderDecorator(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !perfanalysis.DeclaredInPackage(fileSystem, callee, typeChecker, nestCommonPackages) {
		return false
	}
	var binding *model.ModuleBinding
	if ast.IsIdentifier(callee) {
		binding = securitybindings.ImportedFrom(callee, typeChecker)
	}
	if binding != nil && binding.Exported != nil && *binding.Exported != "*" {
		return eventIdHeaderDecorators[*binding.Exported]
	}
	name, _ := coresyntaxast.CalleeName(call, nil)
	return eventIdHeaderDecorators[name]
}

// eventIdHeaderParameter has a leading fileSystem parameter: DeclaredInPackage reads the file system.
func eventIdHeaderParameter(fileSystem vfs.FS, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	declaration := symbol.ValueDeclaration
	if declaration == nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration == nil || !ast.IsParameterDeclaration(declaration) || declaration.Modifiers() == nil {
		return false
	}
	for _, modifier := range declaration.Modifiers().Nodes {
		if !ast.IsDecorator(modifier) || !ast.IsCallExpression(modifier.Expression()) {
			continue
		}
		if !nestEventIdHeaderDecorator(fileSystem, modifier.Expression(), typeChecker) {
			continue
		}
		decoratorArguments := tsx.Arguments(modifier.Expression())
		if len(decoratorArguments) == 0 {
			continue
		}
		name := sharedmisc.UnwrapExpression(decoratorArguments[0])
		if name != nil && ast.IsStringLiteralLike(name) && stableEventIdNameRe.Test(name.Text()) {
			return true
		}
	}
	return false
}

// `JSON.parse(req.body)` on a request-derived value without a reviver produces the same event ID on
// a redelivery, so a field of the parsed object is still a stable claim key. A shadowing local
// `JSON` or an arbitrary `parse` helper stays rejected.
func isUnshadowedJsonParse(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := requestframework.PropertyAccessCallee(call)
	if callee == nil || callee.Name().Text() != "parse" || len(tsx.Arguments(call)) != 1 {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if !ast.IsIdentifier(receiver) || receiver.Text() != "JSON" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
	}
	return declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile
}

// A value read from the inbound request itself: `req`, `req.body`, `(await req.json())`, `req.body()`
// or a local constant holding one of those. Only a known request data accessor hands inbound data
// back; a helper result such as `makeEvent(req).eventId` or `req.makeEvent().eventId` is generated
// per call, so it is not a stable claim key.
func requestValuePath(node *ast.Node, requestSymbol *ast.Symbol, typeChecker *checker.Checker, visited map[*ast.Symbol]bool) bool {
	expression := sharedmisc.UnwrapExpression(node)
	if ast.IsAwaitExpression(expression) {
		return requestValuePath(expression.Expression(), requestSymbol, typeChecker, visited)
	}
	if ast.IsIdentifier(expression) {
		symbol := requestsql.ValueSymbol(expression, typeChecker)
		if symbol == nil {
			return false
		}
		if symbol == requestSymbol {
			return true
		}
		if visited[symbol] {
			return false
		}
		visited[symbol] = true
		initializer := constVariableInitializer(symbol)
		return initializer != nil && requestValuePath(initializer, requestSymbol, typeChecker, visited)
	}
	if ast.IsPropertyAccessExpression(expression) || ast.IsElementAccessExpression(expression) {
		return requestValuePath(expression.Expression(), requestSymbol, typeChecker, visited)
	}
	if ast.IsCallExpression(expression) {
		if isUnshadowedJsonParse(expression, typeChecker) {
			return requestValuePath(tsx.Arguments(expression)[0], requestSymbol, typeChecker, visited)
		}
		callee := requestframework.PropertyAccessCallee(expression)
		return callee != nil &&
			requestframework.REQUEST_DATA_ACCESSORS[callee.Name().Text()] &&
			requestValuePath(callee.Expression(), requestSymbol, typeChecker, visited)
	}
	return false
}

// isStableRequestEventId: visited is a fresh set where the TypeScript omits it. fileSystem is added for
// eventIdHeaderParameter, which reads the file system through DeclaredInPackage.
func isStableRequestEventId(fileSystem vfs.FS, node *ast.Node, requestSymbol *ast.Symbol, typeChecker *checker.Checker, visited map[*ast.Symbol]bool) bool {
	expression := sharedmisc.UnwrapExpression(node)
	if ast.IsBinaryExpression(expression) {
		binary := expression.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindQuestionQuestionToken || binary.OperatorToken.Kind == ast.KindBarBarToken {
			// Each fallback operand is its own claim key, so alias tracking in one must not make the other
			// look like a cycle.
			return isStableRequestEventId(fileSystem, binary.Left, requestSymbol, typeChecker, requestframework.CopySymbolSet(visited)) &&
				isStableRequestEventId(fileSystem, binary.Right, requestSymbol, typeChecker, requestframework.CopySymbolSet(visited))
		}
	}
	if ast.IsPropertyAccessExpression(expression) {
		return stableEventIdNameRe.Test(expression.Name().Text()) &&
			requestValuePath(expression.Expression(), requestSymbol, typeChecker, visited)
	}
	if ast.IsElementAccessExpression(expression) {
		argument := sharedmisc.UnwrapExpression(expression.AsElementAccessExpression().ArgumentExpression)
		return ast.IsStringLiteral(argument) &&
			stableEventIdNameRe.Test(argument.Text()) &&
			requestValuePath(expression.Expression(), requestSymbol, typeChecker, visited)
	}
	if ast.IsCallExpression(expression) {
		return isRequestEventIdHeader(expression, requestSymbol, typeChecker, visited)
	}
	if !ast.IsIdentifier(expression) {
		return false
	}
	symbol := requestsql.ValueSymbol(expression, typeChecker)
	if symbol == nil || visited[symbol] {
		return false
	}
	if eventIdHeaderParameter(fileSystem, symbol, typeChecker) {
		return true
	}
	if symbol == requestSymbol {
		return false
	}
	visited[symbol] = true
	declaration := symbol.ValueDeclaration
	if declaration == nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration != nil {
		if boundName, ok := bindingPropertyName(declaration); ok {
			initializer := constVariableInitializer(symbol)
			return stableEventIdNameRe.Test(boundName) &&
				initializer != nil &&
				requestValuePath(initializer, requestSymbol, typeChecker, visited)
		}
	}
	initializer := constVariableInitializer(symbol)
	return initializer != nil && isStableRequestEventId(fileSystem, initializer, requestSymbol, typeChecker, visited)
}

func referencesSymbolAnywhere(node *ast.Node, target *ast.Symbol, typeChecker *checker.Checker) bool {
	found := false
	var visit func(current *ast.Node)
	visit = func(current *ast.Node) {
		if found {
			return
		}
		if ast.IsIdentifier(current) && typeChecker.GetSymbolAtLocation(current) == target {
			found = true
			return
		}
		tsx.ForEachChild(current, visit)
	}
	visit(node)
	return found
}

// `const claimed = await db.insert(t).values(..).onConflictDoNothing({target: t.eventId}).returning(..)`, or
// `const [claimed] = ...` for the first returned row. ok is false where the TypeScript returns undefined.
func claimBinding(name *ast.Node) (requestframework.ClaimBinding, bool) {
	if ast.IsIdentifier(name) {
		return requestframework.ClaimBinding{Name: name.Text(), FirstRow: false}, true
	}
	var first *ast.Node
	if ast.IsArrayBindingPattern(name) && len(name.Elements()) > 0 {
		first = name.Elements()[0]
	}
	// A default can turn an empty result into a truthy value and bypass the duplicate check. An array binding hole is
	// a nameless binding element in typescript-go, an OmittedExpression in TypeScript.
	if first != nil && ast.IsBindingElement(first) && first.Name() != nil &&
		first.AsBindingElement().DotDotDotToken == nil && first.Initializer() == nil && ast.IsIdentifier(first.Name()) {
		return requestframework.ClaimBinding{Name: first.Name().Text(), FirstRow: true}, true
	}
	return requestframework.ClaimBinding{}, false
}

// claimedEventVariable: requestSymbol is nil where the TypeScript passes undefined; ok is false where it returns
// undefined.
func claimedEventVariable(statement *ast.Node, context *model.PerformanceRuleContext, requestSymbol *ast.Symbol) (requestframework.ClaimBinding, bool) {
	if !ast.IsVariableStatement(statement) {
		return requestframework.ClaimBinding{}, false
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	var claim requestframework.ClaimBinding
	claimFound := false
	if len(declarations) == 1 {
		claim, claimFound = claimBinding(declarations[0].Name())
	}
	if !claimFound {
		return requestframework.ClaimBinding{}, false
	}
	declaration := declarations[0]
	chain := sharedmisc.UnwrapExpression(declaration.Initializer())
	if chain != nil && ast.IsAwaitExpression(chain) {
		chain = sharedmisc.UnwrapExpression(chain.Expression())
	}
	steps := []string{"returning", "onConflictDoNothing", "values", "insert"}
	for _, step := range steps {
		var callee *ast.Node
		if chain != nil && ast.IsCallExpression(chain) {
			callee = requestframework.PropertyAccessCallee(chain)
		}
		if chain == nil || callee == nil || !ast.IsCallExpression(chain) || callee.Name().Text() != step {
			return requestframework.ClaimBinding{}, false
		}
		if step == "insert" {
			claimsEvent := perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, drizzlePackages) &&
				isDatabaseCall(callee, context) &&
				hasEventConflictTarget(chain, context, requestSymbol)
			return claim, claimsEvent
		}
		chain = sharedmisc.UnwrapExpression(callee.Expression())
	}
	return requestframework.ClaimBinding{}, false
}

// requestSymbolOf is `parameter && ts.isIdentifier(parameter.name) ? checker.getSymbolAtLocation(parameter.name) :
// undefined` for the parameter at `index`.
func requestSymbolOf(handler model.FunctionWithBody, index int, typeChecker *checker.Checker) *ast.Symbol {
	parameters := tsx.Parameters(handler)
	if index >= len(parameters) || !ast.IsIdentifier(parameters[index].Name()) {
		return nil
	}
	return typeChecker.GetSymbolAtLocation(parameters[index].Name())
}

// The method names that run a callback as one database transaction.
var transactionMethods = map[string]bool{"transaction": true, "$transaction": true, "withTransaction": true}

// transactionCallbacks returns the inline callbacks of a database transaction call.
func transactionCallbacks(call *ast.Node, context *model.PerformanceRuleContext) []*ast.Node {
	callee := requestframework.PropertyAccessCallee(call)
	if callee == nil || !transactionMethods[callee.Name().Text()] || !isDatabaseCall(callee, context) {
		return nil
	}
	callbacks := []*ast.Node{}
	for _, argument := range tsx.Arguments(call) {
		if callback := sharedmisc.UnwrapExpression(argument); ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback) {
			callbacks = append(callbacks, callback)
		}
	}
	return callbacks
}

// insertedRows returns the literal rows of `insert(table).values(rows)`, `create({ data: rows })` or `create(rows)`.
func insertedRows(call *ast.Node) []*ast.Node {
	source := call
	if values := chainedCall(call, "values"); values != nil {
		source = values
	}
	arguments := tsx.Arguments(source)
	if len(arguments) == 0 {
		return nil
	}
	written := sharedmisc.UnwrapExpression(arguments[0])
	if ast.IsObjectLiteralExpression(written) {
		if data, _ := coresyntaxast.EffectiveProperty(written, "data", nil, 0); data != nil && ast.IsPropertyAssignment(data) {
			written = data.Initializer()
		}
	}
	rows, _ := insertRows(written)
	return rows
}

// A row stored under the event's identity fails on a redelivery, and inside a transaction that failure
// rolls back every other write of the delivery.
func writesEventIdentity(call *ast.Node, context *model.PerformanceRuleContext, requestSymbol *ast.Symbol) bool {
	for _, row := range insertedRows(call) {
		for _, property := range row.Properties() {
			if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
				continue
			}
			name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if !ok || !stableEventIdNameRe.Test(name) {
				continue
			}
			written := property.Name()
			if ast.IsPropertyAssignment(property) {
				written = property.Initializer()
			}
			if identifiesEvent(written, context, requestSymbol) {
				return true
			}
		}
	}
	return false
}

func identifiesEvent(written *ast.Node, context *model.PerformanceRuleContext, requestSymbol *ast.Symbol) bool {
	if requestSymbol == nil {
		return stableClaimKeyShape(written, context.Checker)
	}
	return isStableRequestEventId(context.FS(), written, requestSymbol, context.Checker, map[*ast.Symbol]bool{})
}

func recordsEventIdentity(callback *ast.Node, context *model.PerformanceRuleContext, requestSymbol *ast.Symbol) bool {
	return requestsql.ContainsMatchingNode(callback.Body(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := requestframework.PropertyAccessCallee(node)
		return callee != nil && insertMethods[callee.Name().Text()] && isDatabaseCall(callee, context) &&
			writesEventIdentity(node, context, requestSymbol)
	}, true)
}

// A prior lookup cannot enforce uniqueness across concurrent deliveries; an atomic claim that returns early when empty can.
// Returns nil where the TypeScript returns undefined.
func unguardedInsert(handler model.FunctionWithBody, context *model.PerformanceRuleContext) *ast.Node {
	requestSymbol := requestSymbolOf(handler, 0, context.Checker)
	var visit func(node *ast.Node) *ast.Node
	visitStatements := func(statements []*ast.Node) *ast.Node {
		for index := 0; index < len(statements); index++ {
			if found := visit(statements[index]); found != nil {
				return found
			}
			claimed, ok := claimedEventVariable(statements[index], context, requestSymbol)
			if ok && index+1 < len(statements) && requestframework.ReturnsWhenClaimEmpty(statements[index+1], claimed) {
				// The empty-result branch itself still runs for duplicate deliveries, so inspect it before stopping.
				return visit(statements[index+1])
			}
		}
		return nil
	}
	visit = func(node *ast.Node) *ast.Node {
		if ast.IsFunctionLike(node) {
			return nil
		}
		if ast.IsBlock(node) {
			return visitStatements(tsx.Statements(node))
		}
		if ast.IsCallExpression(node) {
			callee := requestframework.PropertyAccessCallee(node)
			if callee != nil && isInsertWithoutConflictHandling(node, callee, context, requestSymbol) {
				return node
			}
			for _, callback := range transactionCallbacks(node, context) {
				if recordsEventIdentity(callback, context, requestSymbol) {
					return nil
				}
				if found := visit(callback.Body()); found != nil {
					return found
				}
			}
		}
		var result *ast.Node
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
			result = visit(child)
			return result != nil
		})
		return result
	}
	return visit(handler.Body())
}

// A middleware can declare `const advance = next` or `const advance = () => next()`; the declaration
// does not advance the chain, but calling the declared name does.
type middlewareNextNames struct {
	aliases  map[*ast.Symbol]bool
	wrappers map[*ast.Symbol]bool
}

func collectMiddlewareNextNames(statements []*ast.Node, nextSymbol *ast.Symbol, typeChecker *checker.Checker) middlewareNextNames {
	aliases := map[*ast.Symbol]bool{}
	wrappers := map[*ast.Symbol]bool{}
	for _, statement := range statements {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) != 1 {
			continue
		}
		declaration := declarations[0]
		if !ast.IsIdentifier(declaration.Name()) || declaration.Initializer() == nil {
			continue
		}
		symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
		if symbol == nil {
			continue
		}
		initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
		if ast.IsIdentifier(initializer) && typeChecker.GetSymbolAtLocation(initializer) == nextSymbol {
			aliases[symbol] = true
		} else if (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) &&
			referencesSymbolAnywhere(initializer.Body(), nextSymbol, typeChecker) {
			wrappers[symbol] = true
		}
	}
	return middlewareNextNames{aliases: aliases, wrappers: wrappers}
}

func declaresMiddlewareNext(statement *ast.Node, next middlewareNextNames, typeChecker *checker.Checker) bool {
	if !ast.IsVariableStatement(statement) {
		return false
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return false
	}
	declaration := declarations[0]
	if !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
	return symbol != nil && (next.aliases[symbol] || next.wrappers[symbol])
}

// A statement advances the chain when it calls `next`, an alias of it, or a wrapper around it. Only a
// call advances the chain: a statement that merely passes `next` to a helper it does not invoke keeps
// the delivery in this callback, so a later atomic claim still guards it.
func advancesMiddleware(node *ast.Node, nextSymbol *ast.Symbol, next middlewareNextNames, typeChecker *checker.Checker) bool {
	advanced := false
	var visit func(current *ast.Node)
	visit = func(current *ast.Node) {
		if advanced {
			return
		}
		if ast.IsCallExpression(current) {
			callee := sharedmisc.UnwrapExpression(current.Expression())
			var symbol *ast.Symbol
			if ast.IsIdentifier(callee) {
				symbol = typeChecker.GetSymbolAtLocation(callee)
			}
			if symbol != nil && (symbol == nextSymbol || next.aliases[symbol] || next.wrappers[symbol]) {
				advanced = true
				return
			}
		}
		tsx.ForEachChild(current, visit)
	}
	visit(node)
	return advanced
}

func hasIdempotencyClaim(handler model.FunctionWithBody, context *model.PerformanceRuleContext) bool {
	if !ast.IsBlock(handler.Body()) {
		return false
	}
	requestSymbol := requestSymbolOf(handler, 0, context.Checker)
	if requestSymbol == nil {
		return false
	}
	nextSymbol := requestSymbolOf(handler, 2, context.Checker)
	statements := tsx.Statements(handler.Body())
	var next *middlewareNextNames
	if nextSymbol != nil {
		names := collectMiddlewareNextNames(statements, nextSymbol, context.Checker)
		next = &names
	}
	for index := 0; index < len(statements); index++ {
		claimed, claimedFound := claimedEventVariable(statements[index], context, requestSymbol)
		var nextStatement *ast.Node
		if index+1 < len(statements) {
			nextStatement = statements[index+1]
		}
		if claimedFound &&
			nextStatement != nil &&
			requestframework.ReturnsWhenClaimEmpty(nextStatement, claimed) &&
			!(nextSymbol != nil && next != nil && advancesMiddleware(nextStatement, nextSymbol, *next, context.Checker)) {
			return true
		}
		if nextSymbol != nil &&
			next != nil &&
			!declaresMiddlewareNext(statements[index], *next, context.Checker) &&
			advancesMiddleware(statements[index], nextSymbol, *next, context.Checker) {
			return false
		}
	}
	return false
}

// Nest controllers take their route from decorators, so the check starts at the insert.
func checkFrameworkWebhookInsert(call *ast.Node, context *model.PerformanceRuleContext) {
	callee := requestframework.PropertyAccessCallee(call)
	if callee == nil || !(insertMethods[callee.Name().Text()] || requestframework.SQL_QUERY_METHODS[callee.Name().Text()]) {
		return
	}
	webhook := coreuncaught.EnclosingWebhookHandler(call, context.Checker)
	if webhook != nil && unguardedInsert(webhook.Handler, context) == call {
		coreuncaught.ReportWebhookInsert(call, webhook.Route, context.Context)
	}
}

// File-routed handlers take their route from the file path. A handler exported from another module
// is reported at the export that routes it.
func CheckFileRouteWebhooks(source *ast.SourceFile, context *model.PerformanceRuleContext) {
	reported := map[*ast.Node]bool{}
	for _, webhook := range coreuncaught.FileRouteWebhooks(source, context.Checker) {
		insert := unguardedInsert(webhook.Handler, context)
		var at *ast.Node
		if insert != nil {
			if ast.GetSourceFileOfNode(insert) == source {
				at = insert
			} else {
				at = webhook.At
			}
		}
		if at == nil || reported[at] {
			continue
		}
		reported[at] = true
		coreuncaught.ReportWebhookInsert(at, webhook.Route, context.Context)
	}
}

func CheckWebhookRules(call *ast.Node, context *model.PerformanceRuleContext) {
	checkWebhookIdempotency(
		call,
		context,
		func(handler model.FunctionWithBody) *ast.Node { return unguardedInsert(handler, context) },
		func(handler model.FunctionWithBody) bool { return hasIdempotencyClaim(handler, context) },
	)
	checkFrameworkWebhookInsert(call, context)
}
