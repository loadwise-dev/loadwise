package collectionscollection

import (
	"math"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	smallInputReason        = "Reduces over a small fixed collection, so the accumulator copy stays bounded; assess only if the input can grow."
	testSourceReason        = "Runs in a test source rather than a request path."
	decoratorArgumentReason = "Reduces over the arguments a developer wrote at the decorator use site, so the accumulator copy stays bounded; assess only if callers pass long lists."
	genericObjectReason     = "Reduces over the keys of a generic object whose shape each caller fixes, such as one form or config value, so it holds the handful of keys that caller declares; assess only if callers pass dictionaries keyed by stored data."
	finiteKeyReason         = "Every key the accumulator gains comes from a finite literal or enum type, so the copied object stays bounded by that type; assess only if the copy per step matters."
	repeatedKeyReason       = "The reducer can write only a small fixed set of keys. Repeated writes replace previous values, so the copied object stays bounded."
	closedAccumulatorReason = "The accumulator is typed as an object with a fixed set of named keys and no index signature, so the copied object stays bounded by that type; assess only if the copy per step matters."
	schemaPropertiesReason  = "Reduces over the properties of one JSON Schema object, which the schema author declares by hand, so the accumulator copy stays bounded; assess only if schemas are generated from stored data."
	enumListReason          = "Combines entries from a lookup table selected by a finite set of keys. Check whether the input can repeat keys at scale."
	moduleLoadReason        = "Runs once when the module loads, not per request, so the accumulator copy is paid at startup; assess only if the input grows with data."
	uiReduceReason          = "Runs in a JSX component module over UI state rather than on a server request path. Review in a front-end context if the list can grow large."
	shortCallerListsReason  = "Every call to this function in the project passes a short array literal here, so the accumulator copy stays bounded; assess only if a new caller passes stored data."
	handWrittenListReason   = "Reduces over a constant list written out by hand in source, so the accumulator copy stays bounded by that list; assess only if the list is later generated from data."
)

// The longest array literal a caller can pass and still count as a short, hand-written list.
const maxCallerListLength = 16

func usesIterationParameter(expression *ast.Node, parameters []*ast.Node, typeChecker *checker.Checker) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) {
			if binding := astkit.ValueDeclaration(node, typeChecker); binding != nil {
				parameter := binding
				if ast.IsBindingElement(binding) {
					parameter = tsx.FindAncestor(binding, ast.IsParameterDeclaration)
				}
				if slices.Contains(parameters, parameter) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(expression)
}

func hasSmallObjectEnumeration(input *ast.Node, typeChecker *checker.Checker) bool {
	argument := collections.EnumeratedArgument(input, typeChecker)
	if argument == nil {
		return false
	}
	literal := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(literal) || len(literal.Properties()) > collections.ConstantListLimit {
		return false
	}
	for _, property := range literal.Properties() {
		if !ast.IsShorthandPropertyAssignment(property) && (!ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name())) {
			return false
		}
	}
	return true
}

// A reduce over a short unchanged constant list copies a bounded accumulator.
func hasSmallFixedInput(input *ast.Node, typeChecker *checker.Checker, limit int) bool {
	if !ast.IsIdentifier(input) {
		return false
	}
	constant := collections.UnchangedConstant(input, typeChecker)
	if constant == nil || collections.WrittenBindings(constant.Scope, typeChecker).Aliases.Has(input.Text()) {
		return false
	}
	list := ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
	return ast.IsArrayLiteralExpression(list) && len(list.Elements()) <= limit && !slices.ContainsFunc(list.Elements(), ast.IsSpreadElement)
}

// Object.keys/values/entries of a value whose declared interface or type literal lists few named properties.
func hasSmallDeclaredShape(input *ast.Node, typeChecker *checker.Checker) bool {
	argument := collections.EnumeratedArgument(input, typeChecker)
	if argument == nil {
		return false
	}
	symbol := typeChecker.GetTypeAtLocation(argument).Symbol()
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	closedShape := ast.IsInterfaceDeclaration(declaration) && declaration.AsInterfaceDeclaration().HeritageClauses == nil
	if !closedShape && !ast.IsTypeLiteralNode(declaration) {
		return false
	}
	if len(declaration.Members()) > collections.ConstantListLimit {
		return false
	}
	for _, member := range declaration.Members() {
		if member.Kind != ast.KindPropertySignature {
			return false
		}
	}
	return true
}

func localListInitializer(name *ast.Node, typeChecker *checker.Checker) *ast.Node {
	constant := collections.UnchangedConstant(name, typeChecker)
	if constant == nil || constant.Imported {
		return nil
	}
	writes := collections.WrittenBindings(constant.Scope, typeChecker)
	if writes.Aliases.Has(name.Text()) || writes.Passed.Has(typeChecker.GetSymbolAtLocation(name)) {
		return nil
	}
	return ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
}

// Filtering can remove entries from a fixed table's keys but cannot add new ones.
func hasSmallConstantObjectEnumeration(input *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if depth >= collections.MaxBoundDepth {
		return false
	}
	if ast.IsIdentifier(input) {
		list := localListInitializer(input, typeChecker)
		return list != nil && hasSmallConstantObjectEnumeration(list, typeChecker, depth+1)
	}
	if ast.IsCallExpression(input) {
		callee := tsx.Unreparse(input.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "filter" && collections.IsStandardArrayCall(input, typeChecker) {
			return hasSmallConstantObjectEnumeration(ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll), typeChecker, depth+1)
		}
	}
	return enumeratesConstantTable(input, typeChecker)
}

// A const-asserted tuple is readonly, so no code can grow it after its short literal.
func hasSmallConstAssertedList(input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(input) {
		return false
	}
	symbol := collections.ResolvedSymbol(input, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	list := tsx.Unreparse(symbol.ValueDeclaration.Initializer())
	if list == nil || !collections.IsConstAssertion(list) {
		return false
	}
	literal := ast.SkipOuterExpressions(list, ast.OEKAll)
	return ast.IsArrayLiteralExpression(literal) && collections.IsLiteralList(literal, collections.ConstantListLimit)
}

func isShortListArgument(argument *ast.Node) bool {
	if argument == nil {
		return false
	}
	list := ast.SkipOuterExpressions(argument, ast.OEKAll)
	return ast.IsArrayLiteralExpression(list) && len(list.Elements()) <= maxCallerListLength && !slices.ContainsFunc(list.Elements(), ast.IsSpreadElement)
}

// `function keys(frame, options: string[]) { return options.reduce(...) }` where every resolved
// caller writes `keys(frame, ['include', 'fields'])`. An unresolved or uncounted caller keeps the finding.
func hasShortListCallers(input *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(input) {
		return false
	}
	typeChecker := context.Checker
	symbol := typeChecker.GetSymbolAtLocation(input)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	parameter := symbol.ValueDeclaration
	if !ast.IsParameterDeclaration(parameter) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	owner := tsx.Parent(parameter)
	if !ast.IsFunctionLike(owner) || owner.Body() == nil || collections.MayChange(symbol, tsx.Unreparse(owner.Body()), typeChecker) {
		return false
	}
	index := slices.Index(tsx.Parameters(owner), parameter)
	passesShortList := func(caller *ast.Node) bool {
		return requestnode.InspectCaller(caller, func(call *ast.Node) bool {
			arguments := tsx.Arguments(call)
			return index >= 0 && index < len(arguments) && !slices.ContainsFunc(arguments[:index], ast.IsSpreadElement) && isShortListArgument(arguments[index])
		})
	}
	// The callers in this program are cached and cheap. One that passes a longer list settles the answer
	// before the cross-config search, which reads every sibling config again for each batch program.
	for _, caller := range requestnode.CallersOf(context, owner) {
		if !passesShortList(caller) {
			return false
		}
	}
	callers, ok := requestnode.AllProjectCallers(context, owner)
	if !ok || len(callers) == 0 {
		return false
	}
	for _, caller := range callers {
		if !passesShortList(caller) {
			return false
		}
	}
	return true
}

// `createParamDecorator((data, ctx) => data.reduce(...))`: `data` is what the developer wrote at
// the decorator use site.
func isDecoratorArgument(input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(input) {
		return false
	}
	declaration := astkit.ValueDeclaration(input, typeChecker)
	if declaration == nil || !ast.IsParameterDeclaration(declaration) {
		return false
	}
	factory := tsx.Parent(declaration)
	if !ast.IsArrowFunction(factory) || len(tsx.Parameters(factory)) == 0 || tsx.Parameters(factory)[0] != declaration {
		return false
	}
	call := tsx.Parent(factory)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	return ast.IsIdentifier(callee) && callee.Text() == "createParamDecorator"
}

// A reduce at the top level of a module (outside every function and class) runs once at import time.
func runsAtModuleLoad(call *ast.Node) bool {
	return tsx.FindAncestor(call, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsClassLike(node) }) == nil
}

func finiteLiteralDomain(valueType *checker.Type, limit int) bool {
	alternatives := collections.TypeParts(valueType)
	if len(alternatives) > limit {
		return false
	}
	for _, alternative := range alternatives {
		if alternative.Flags()&(checker.TypeFlagsStringLiteral|checker.TypeFlagsNumberLiteral|checker.TypeFlagsEnumLiteral) == 0 {
			return false
		}
	}
	return true
}

// `Object.entries(data)` where `data: T` and T is a type parameter: the caller supplies a concrete object shape.
func enumeratesGenericObject(input *ast.Node, typeChecker *checker.Checker) bool {
	argument := collections.EnumeratedArgument(input, typeChecker)
	return argument != nil && typeChecker.GetTypeAtLocation(argument).Flags()&checker.TypeFlagsTypeParameter != 0
}

func isEmptyObjectLiteral(expression *ast.Node) bool {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	return ast.IsObjectLiteralExpression(value) && len(value.Properties()) == 0
}

var schemaPattern = jsre.MustCompile("schema", "i")

// `schema.properties`, optionally behind `?? {}` or a `typeof schema === 'object'` guard, where the
// owner has the JSON Schema object members (type, properties, required).
func isSchemaPropertiesRead(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if depth >= collections.MaxBoundDepth {
		return false
	}
	nested := func(child *ast.Node) bool { return isSchemaPropertiesRead(child, typeChecker, depth+1) }
	if ast.IsIdentifier(value) {
		symbol := collections.ResolvedSymbol(value, typeChecker)
		if symbol == nil {
			return false
		}
		binding := symbol.ValueDeclaration
		return binding != nil && ast.IsVariableDeclaration(binding) && binding.Initializer() != nil && tsx.Parent(binding).Flags&ast.NodeFlagsConst != 0 && nested(binding.Initializer())
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		branches := []*ast.Node{conditional.WhenTrue, conditional.WhenFalse}
		if !slices.ContainsFunc(branches, nested) {
			return false
		}
		for _, branch := range branches {
			if !isEmptyObjectLiteral(branch) && !nested(branch) {
				return false
			}
		}
		return true
	}
	if ast.IsBinaryExpression(value) && collections.FallbackOperators.Has(value.AsBinaryExpression().OperatorToken.Kind) {
		binary := value.AsBinaryExpression()
		return nested(binary.Left) && isEmptyObjectLiteral(binary.Right)
	}
	if !ast.IsPropertyAccessExpression(value) || value.Name().Text() != "properties" {
		return false
	}
	receiver := tsx.Unreparse(value.Expression())
	if schemaPattern.Test(tsx.Text(ast.GetSourceFileOfNode(receiver), receiver)) {
		return true
	}
	owner := typeChecker.GetTypeAtLocation(receiver)
	hasProperty := func(name string) bool { return typeChecker.GetPropertyOfType(owner, name) != nil }
	return hasProperty("type") && hasProperty("properties") && hasProperty("required") ||
		owner.Symbol() != nil && schemaPattern.Test(owner.Symbol().Name) ||
		hasProperty("properties") && (hasProperty("required") || hasProperty("type"))
}

func enumeratesSchemaProperties(input *ast.Node, typeChecker *checker.Checker) bool {
	argument := collections.EnumeratedArgument(input, typeChecker)
	return argument != nil && isSchemaPropertiesRead(argument, typeChecker, 0)
}

// A finite key type is useful context for a table of defaults. It does not limit how often an
// event appears in a stream, how large an appended array grows or how many indices are visited.
func combinesTableEntries(call, spread *ast.Node, typeChecker *checker.Checker) bool {
	literal := tsx.Parent(spread)
	if !ast.IsArrayLiteralExpression(literal) || len(literal.Elements()) != 2 {
		return false
	}
	other := tsx.Unreparse(literal.Elements()[0])
	if other == spread {
		other = tsx.Unreparse(literal.Elements()[1])
	}
	if !ast.IsSpreadElement(other) {
		return false
	}
	access := ast.SkipOuterExpressions(other.Expression(), ast.OEKAll)
	if !ast.IsElementAccessExpression(access) || !ast.IsIdentifier(tsx.Unreparse(access.Expression())) {
		return false
	}
	callback := collections.SyncCallback(tsx.Unreparse(tsx.Arguments(call)[0]))
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return false
	}
	item := tsx.Parameters(callback)[1]
	key := ast.SkipOuterExpressions(access.AsElementAccessExpression().ArgumentExpression, ast.OEKAll)
	return ast.IsIdentifier(key) && astkit.ValueDeclaration(key, typeChecker) == item && finiteLiteralDomain(typeChecker.GetTypeAtLocation(key), collections.FiniteDomainLimit)
}

// `{ ...acc, [part.type]: value }` where every computed key has a finite literal type.
func hasFiniteAccumulatorKeys(spread *ast.Node, typeChecker *checker.Checker) bool {
	literal := tsx.Parent(spread)
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	hasKey := false
	for _, property := range literal.Properties() {
		name := property.Name()
		if name == nil || !ast.IsComputedPropertyName(name) {
			continue
		}
		hasKey = true
		if !finiteLiteralDomain(typeChecker.GetTypeAtLocation(tsx.Unreparse(name.Expression())), collections.FiniteDomainLimit) {
			return false
		}
	}
	return hasKey
}

// `reduce((acc, …) => ({ ...acc, … }), {} as Record<ChannelEnum, Setting>)`: the accumulator type
// names every key it can hold.
func hasClosedAccumulatorType(spread *ast.Node, callback model.CallbackFunction, typeChecker *checker.Checker) bool {
	// Only object copies (spread or Object.assign); array and Set accumulators are not bounded by their own type.
	if !ast.IsSpreadAssignment(spread) && !ast.IsCallExpression(tsx.Parent(spread)) {
		return false
	}
	accumulatorType := typeChecker.GetTypeAtLocation(tsx.Parameters(callback)[0])
	if accumulatorType.Flags()&checker.TypeFlagsObject == 0 || !collections.ListsProperties(accumulatorType) {
		return false
	}
	// A pure index signature such as Record<string, T> has no named properties; a mixed one declares its signature.
	if symbol := accumulatorType.Symbol(); symbol != nil {
		for _, declaration := range symbol.Declarations {
			if (ast.IsInterfaceDeclaration(declaration) || ast.IsTypeLiteralNode(declaration) || ast.IsClassLike(declaration)) && slices.ContainsFunc(declaration.Members(), ast.IsIndexSignatureDeclaration) {
				return false
			}
		}
	}
	keyCount := len(typeChecker.GetPropertiesOfType(accumulatorType))
	return keyCount > 0 && keyCount <= collections.FiniteDomainLimit
}

func refersToParameter(value, parameter *ast.Node, typeChecker *checker.Checker) bool {
	reference := ast.SkipOuterExpressions(value, ast.OEKAll)
	return ast.IsIdentifier(reference) && astkit.ValueDeclaration(reference, typeChecker) == parameter
}

// Like Object.keys(source), a caller-selected (keyof T)[] can project fields from one object.
func fieldProjectionReason(call, input, spread *ast.Node, context *rule.Context) string {
	typeChecker := context.Checker
	literal := tsx.Parent(spread)
	if !ast.IsObjectLiteralExpression(literal) || len(literal.Properties()) != 2 {
		return ""
	}
	field := literal.Properties()[0]
	if field == spread {
		field = literal.Properties()[1]
	}
	if !ast.IsPropertyAssignment(field) || !ast.IsComputedPropertyName(field.Name()) {
		return ""
	}
	key := tsx.Unreparse(field.Name().Expression())
	initializer := tsx.Unreparse(field.Initializer())
	if styleProjection(call, input, key, initializer, typeChecker) {
		return "Projects component style options. Review many style dimensions or repeated copies across large variant sets."
	}
	if updatesExistingField(call, input, spread, context) {
		return "Transforms existing string or array properties on a seed object. Review wide objects or frequent copies."
	}
	if projectsMetadata(call, input, key, initializer, typeChecker) {
		return "Projects declared metadata properties from one object. Review generated schemas with many fields."
	}
	generic := projectsKeys(typeChecker.GetTypeAtLocation(key), typeChecker)
	if !generic && !projectsConflictPaths(call, input, typeChecker) {
		return ""
	}
	arguments := tsx.Arguments(call)
	callback := collections.SyncCallback(tsx.Unreparse(arguments[0]))
	if callback == nil || len(tsx.Parameters(callback)) < 2 {
		return ""
	}
	item := tsx.Parameters(callback)[1]
	if !refersToParameter(key, item, typeChecker) || len(arguments) < 2 {
		return ""
	}
	if collections.MayChange(typeChecker.GetSymbolAtLocation(tsx.Parameters(callback)[0].Name()), tsx.Unreparse(callback.Body()), typeChecker) {
		return ""
	}
	read := fieldRead(initializer, typeChecker, 0)
	if read == nil || !refersToParameter(read.AsElementAccessExpression().ArgumentExpression, item, typeChecker) {
		return ""
	}
	seed := tsx.Unreparse(arguments[1])
	if generic {
		if projectsObject(read, seed, typeChecker) {
			return genericObjectReason
		}
		return ""
	}
	if isEmptyObjectLiteral(seed) {
		return "Projects one TypeORM upsert conflict target. Review if many conflict columns are copied for every entity."
	}
	return ""
}

func fixedMembershipList(list *ast.Node, typeChecker *checker.Checker) bool {
	literal := list
	if ast.IsIdentifier(list) {
		literal = localListInitializer(list, typeChecker)
	}
	return literal != nil && ast.IsArrayLiteralExpression(literal) && collections.IsLiteralList(literal, collections.SmallLiteralLimit)
}

func testsLiteralMembership(test, item *ast.Node, typeChecker *checker.Checker) bool {
	call := ast.SkipOuterExpressions(test, ast.OEKAll)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	list := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	return callee.Name().Text() == "includes" && fixedMembershipList(list, typeChecker) && refersToParameter(tsx.Arguments(call)[0], item, typeChecker) && collections.IsStandardArrayCall(call, typeChecker)
}

func filtersLiteralKeys(input *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(input) {
		return false
	}
	callee := tsx.Unreparse(input.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "filter" || !collections.IsStandardArrayCall(input, typeChecker) {
		return false
	}
	arguments := tsx.Arguments(input)
	if len(arguments) == 0 {
		return false
	}
	predicate := collections.SyncCallback(tsx.Unreparse(arguments[0]))
	if predicate == nil || ast.IsBlock(tsx.Unreparse(predicate.Body())) || len(tsx.Parameters(predicate)) != 1 {
		return false
	}
	item := tsx.Parameters(predicate)[0]
	return item.Initializer() == nil && item.AsParameterDeclaration().DotDotDotToken == nil && testsLiteralMembership(tsx.Unreparse(predicate.Body()), item, typeChecker)
}

// Only the native reducer index is known to be a nonnegative integer. A general number
// modulo a small divisor can still produce arbitrarily many distinct fractional keys.
func cyclesIndex(key, index *ast.Node, typeChecker *checker.Checker) bool {
	if index == nil || !ast.IsBinaryExpression(key) || key.AsBinaryExpression().OperatorToken.Kind != ast.KindPercentToken {
		return false
	}
	binary := key.AsBinaryExpression()
	divisor := ast.SkipOuterExpressions(binary.Right, ast.OEKAll)
	if !ast.IsNumericLiteral(divisor) || !refersToParameter(binary.Left, index, typeChecker) {
		return false
	}
	size, ok := jskit.ToNumber(divisor.Text())
	return ok && math.Trunc(size) == size && size > 0 && size <= collections.SmallLiteralLimit
}

func directReducerBody(callback model.CallbackFunction) *ast.Node {
	if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) > 3 {
		return nil
	}
	for _, parameter := range tsx.Parameters(callback) {
		if parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return nil
		}
	}
	body := tsx.Unreparse(callback.Body())
	if !ast.IsBlock(body) {
		return ast.SkipOuterExpressions(body, ast.OEKAll)
	}
	statements := tsx.Statements(body)
	if len(statements) == 1 && ast.IsReturnStatement(statements[0]) && statements[0].Expression() != nil {
		return ast.SkipOuterExpressions(statements[0].Expression(), ast.OEKAll)
	}
	return nil
}

// A filtered list can still have arbitrarily many elements. Bound only a direct object
// write from an empty seed, with no other source of keys or access to the filtered array.
func hasBoundedKeyWrites(call, input, spread *ast.Node, typeChecker *checker.Checker) bool {
	literal := tsx.Parent(spread)
	if !ast.IsObjectLiteralExpression(literal) || len(literal.Properties()) != 2 {
		return false
	}
	property := literal.Properties()[0]
	if property == spread {
		property = literal.Properties()[1]
	}
	if property.Name() == nil || !ast.IsComputedPropertyName(property.Name()) {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 || !isEmptyObjectLiteral(arguments[1]) {
		return false
	}
	callback := collections.SyncCallback(tsx.Unreparse(arguments[0]))
	if callback == nil {
		return false
	}
	parameters := tsx.Parameters(callback)
	accumulator := parameters[0]
	body := directReducerBody(callback)
	// A value expression can add unrelated keys before the accumulator is spread.
	if body == nil || collections.MayChange(typeChecker.GetSymbolAtLocation(accumulator.Name()), body, typeChecker) {
		return false
	}
	key := ast.SkipOuterExpressions(property.Name().Expression(), ast.OEKAll)
	if body == literal && len(parameters) > 2 && cyclesIndex(key, parameters[2], typeChecker) {
		return true
	}
	if len(parameters) < 2 || !refersToParameter(key, parameters[1], typeChecker) {
		return false
	}
	if body == literal {
		return filtersLiteralKeys(input, typeChecker)
	}
	if !ast.IsConditionalExpression(body) {
		return false
	}
	conditional := body.AsConditionalExpression()
	return ast.SkipOuterExpressions(conditional.WhenTrue, ast.OEKAll) == literal && refersToParameter(conditional.WhenFalse, accumulator, typeChecker) && testsLiteralMembership(conditional.Condition, parameters[1], typeChecker)
}

var reduceUIModulePattern = jsre.MustCompile(`(?:^|[/\\])(?:apps[/\\]dashboard|admin[/\\]dashboard|components|workflow-editor)[/\\]`, "i")

func boundedReduceReason(call, input, spread *ast.Node, context *rule.Context) string {
	typeChecker := context.Checker
	if hasSmallFixedInput(input, typeChecker, collections.ConstantListLimit) ||
		collections.ArraySizeBound(input, typeChecker, 0, false) <= collections.SmallLiteralLimit ||
		hasSmallConstAssertedList(input, typeChecker) ||
		hasSmallConstantObjectEnumeration(input, typeChecker, 0) ||
		hasSmallDeclaredShape(input, typeChecker) {
		return smallInputReason
	}
	if hasSmallFixedInput(input, typeChecker, collections.FiniteDomainLimit) {
		return handWrittenListReason
	}
	if selectsDeclaredFields(input, typeChecker) {
		return "Projects fields from literal declarations computed at module load. Review if callers extend the lists at runtime."
	}
	if metadataReason := metadataReduceReason(input, typeChecker); metadataReason != "" {
		return metadataReason
	}
	if projection := localProjectionReason(input, typeChecker); projection != "" {
		return projection
	}
	if configuration := configurationReduceReason(call, input, typeChecker); configuration != "" {
		return configuration
	}
	if isDecoratorArgument(input, typeChecker) {
		return decoratorArgumentReason
	}
	if hasShortListCallers(input, context) {
		return shortCallerListsReason
	}
	if requestnode.IsTestSource(context.FS(), ast.GetSourceFileOfNode(input).FileName()) {
		return testSourceReason
	}
	if runsAtModuleLoad(call) {
		return moduleLoadReason
	}
	if enumeratesGenericObject(input, typeChecker) {
		return genericObjectReason
	}
	if fields := fieldProjectionReason(call, input, spread, context); fields != "" {
		return fields
	}
	if combinesTableEntries(call, spread, typeChecker) {
		return enumListReason
	}
	if hasBoundedKeyWrites(call, input, spread, typeChecker) {
		return repeatedKeyReason
	}
	if enumeratesSchemaProperties(input, typeChecker) {
		return schemaPropertiesReason
	}
	source := ast.GetSourceFileOfNode(call)
	fileName := source.FileName()
	runtime := sharedmisc.ClassifyExecutionContext(context.FS(), source, nil).Runtime
	if runtime == sharedmisc.RuntimeTestFixture {
		return testSourceReason
	}
	if runtime == sharedmisc.RuntimeCLITooling {
		return "Runs in CLI or developer tooling rather than a server request path."
	}
	uiModule := runtime == sharedmisc.RuntimeBrowser && reduceUIModulePattern.Test(fileName)
	uiReason := uiReduceReason
	if !uiModule && !requestnode.ClientSourcePattern.Test(fileName) {
		uiReason = requestnode.ClientHookContext(context, call, source)
	}
	if uiReason != "" {
		var item *ast.Node
		if callback := collections.SyncCallback(tsx.Unreparse(tsx.Arguments(call)[0])); callback != nil && len(tsx.Parameters(callback)) > 1 {
			item = tsx.Parameters(callback)[1]
		}
		if !copiesNestedArray(input, spread, item, typeChecker) {
			return uiReason
		}
	}
	return ""
}

// The index of a native array callback visits each position at most once. Match the actual
// third parameter so a shadowed name, the item value, or a reassigned index is never a bound.
func singleIndexBranch(condition *ast.Node, whenTrue bool, callback model.CallbackFunction, typeChecker *checker.Checker) bool {
	test := ast.SkipOuterExpressions(condition, ast.OEKAll)
	if !ast.IsBinaryExpression(test) {
		return false
	}
	comparison := ast.KindExclamationEqualsEqualsToken
	if whenTrue {
		comparison = ast.KindEqualsEqualsEqualsToken
	}
	binary := test.AsBinaryExpression()
	if binary.OperatorToken.Kind != comparison {
		return false
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) < 3 {
		return false
	}
	parameter := parameters[2]
	if !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	left := ast.SkipOuterExpressions(binary.Left, ast.OEKAll)
	right := ast.SkipOuterExpressions(binary.Right, ast.OEKAll)
	var index *ast.Node
	if ast.IsNumericLiteral(left) {
		index = right
	} else if ast.IsNumericLiteral(right) {
		index = left
	}
	if index == nil || !ast.IsIdentifier(index) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(index)
	return symbol != nil && symbol.ValueDeclaration == parameter && !collections.MayChange(symbol, tsx.Unreparse(callback.Body()), typeChecker)
}

func exitsReducer(statement *ast.Node) bool {
	if statement == nil {
		return false
	}
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		return len(statements) > 0 && exitsReducer(statements[len(statements)-1])
	}
	if ast.IsIfStatement(statement) {
		branch := statement.AsIfStatement()
		return exitsReducer(branch.ThenStatement) && exitsReducer(branch.ElseStatement)
	}
	return ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement)
}

// The first entry of a literal that spreads the accumulator into it.
func accumulatorSpread(entries []*ast.Node, isSpread, isAccumulator func(*ast.Node) bool) *ast.Node {
	for _, entry := range entries {
		if isSpread(entry) && isAccumulator(tsx.Unreparse(entry.Expression())) {
			return entry
		}
	}
	return nil
}

func returnedCopies(callback model.CallbackFunction, typeChecker *checker.Checker) []*ast.Node {
	reducerParameters := tsx.Parameters(callback)
	if len(reducerParameters) == 0 || !ast.IsIdentifier(reducerParameters[0].Name()) {
		return nil
	}
	accumulatorName := reducerParameters[0].Name()
	isAccumulator := func(expression *ast.Node) bool {
		copied := ast.SkipOuterExpressions(expression, ast.OEKAll)
		return collections.SameIdentifier(copied, accumulatorName) && astkit.ValueDeclaration(copied, typeChecker) == reducerParameters[0]
	}
	varies := func(expression *ast.Node) bool {
		return usesIterationParameter(expression, reducerParameters[1:min(3, len(reducerParameters))], typeChecker)
	}

	growingCopy := func(expression *ast.Node) *ast.Node {
		result := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if ast.IsCallExpression(result) {
			if assigned := objectAssignCopy(result, isAccumulator, typeChecker); assigned != nil {
				if addsDynamicKey(assigned.Properties, varies, typeChecker) {
					return assigned.Copied
				}
				return nil
			}
			if collections.IsStandardArrayCall(result, typeChecker) {
				return growingConcat(result, isAccumulator)
			}
			return nil
		}
		if ast.IsArrayLiteralExpression(result) {
			entry := accumulatorSpread(result.Elements(), ast.IsSpreadElement, isAccumulator)
			if entry == nil || !addsAnotherItem(result.Elements(), entry) {
				return nil
			}
			return entry
		}
		if !ast.IsObjectLiteralExpression(result) {
			return nil
		}
		entry := accumulatorSpread(result.Properties(), ast.IsSpreadAssignment, isAccumulator)
		if entry == nil || !addsDynamicKey(result.Properties(), varies, typeChecker) {
			return nil
		}
		return entry
	}

	var copies []*ast.Node
	var returnedExpression func(*ast.Node)
	returnedExpression = func(expression *ast.Node) {
		result := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if ast.IsConditionalExpression(result) {
			conditional := result.AsConditionalExpression()
			if !singleIndexBranch(conditional.Condition, true, callback, typeChecker) {
				returnedExpression(conditional.WhenTrue)
			}
			if !singleIndexBranch(conditional.Condition, false, callback, typeChecker) {
				returnedExpression(conditional.WhenFalse)
			}
			return
		}
		if copied := growingCopy(result); copied != nil {
			copies = append(copies, copied)
		}
	}
	var visit func(*ast.Node)
	visit = func(statement *ast.Node) {
		if ast.IsFunctionLike(statement) || ast.IsClassLike(statement) {
			return
		}
		if ast.IsBlock(statement) {
			for _, child := range tsx.Statements(statement) {
				visit(child)
				if !ast.IsIfStatement(child) || !singleIndexBranch(child.Expression(), false, callback, typeChecker) {
					continue
				}
				// After a terminating `if (index !== n)`, only index n reaches the rest of this block.
				if exitsReducer(child.AsIfStatement().ThenStatement) {
					break
				}
			}
			return
		}
		if ast.IsReturnStatement(statement) {
			if expression := tsx.Unreparse(statement.Expression()); expression != nil {
				returnedExpression(expression)
			}
			return
		}
		if ast.IsIfStatement(statement) {
			branch := statement.AsIfStatement()
			if !singleIndexBranch(branch.Expression, true, callback, typeChecker) {
				visit(branch.ThenStatement)
			}
			if branch.ElseStatement != nil && !singleIndexBranch(branch.Expression, false, callback, typeChecker) {
				visit(branch.ElseStatement)
			}
			return
		}
		tsx.ForEachChild(statement, visit)
	}
	body := tsx.Unreparse(callback.Body())
	if ast.IsBlock(body) {
		visit(body)
	} else {
		returnedExpression(body)
	}
	return copies
}

// A nested reduction can build a batch of items from each row. Require the
// same growing-prefix proof for the batch. Restrict the outer collection to
// caller-supplied arrays, so local lists of groups cannot qualify.
func reducesRowBatch(input, call, row *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(input) || !ast.IsCallExpression(call) || ast.IsOptionalChain(call) ||
		!ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Name().Text() != "reduce" || len(tsx.Arguments(call)) != 2 {
		return false
	}
	source := astkit.ValueDeclaration(input, typeChecker)
	items := call.Expression().Expression()
	if source == nil || !ast.IsParameterDeclaration(source) || !ast.IsPropertyAccessExpression(items) {
		return false
	}
	owner := tsx.Parent(source)
	if !ast.IsFunctionLike(owner) || owner.Body() == nil ||
		collections.MayChange(typeChecker.GetSymbolAtLocation(input), tsx.Unreparse(owner.Body()), typeChecker) {
		return false
	}
	root := items.Expression()
	for ast.IsPropertyAccessExpression(root) {
		root = root.Expression()
	}
	if !refersToParameter(root, row, typeChecker) || !collections.IsStandardArrayCall(call, typeChecker) ||
		!typeChecker.IsArrayType(typeChecker.GetTypeAtLocation(call)) {
		return false
	}
	arguments := tsx.Arguments(call)
	callback := collections.SyncCallback(arguments[0])
	// The inner input is a property access, so this proof cannot recurse.
	return callback != nil && ast.IsArrowFunction(callback) &&
		copiesArrayPrefix(items, arguments[1], callback, returnedCopies(callback, typeChecker), typeChecker)
}

// A handler selected by the current row can produce a batch of values.
// Require a caller-supplied collection and a dispatch table from outside the
// reducer. A fixed helper or a local list of configuration groups is weaker.
func spreadsRowHandlerResult(input, call, row *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(input) || !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || len(tsx.Arguments(call)) == 0 {
		return false
	}
	handler := call.Expression()
	if ast.IsIdentifier(handler) {
		handler = localListInitializer(handler, typeChecker)
	}
	if handler == nil || !ast.IsElementAccessExpression(handler) || !ast.IsIdentifier(handler.Expression()) {
		return false
	}
	key := handler.AsElementAccessExpression().ArgumentExpression
	if !ast.IsPropertyAccessExpression(key) || !refersToParameter(key.Expression(), row, typeChecker) {
		return false
	}
	table := typeChecker.GetSymbolAtLocation(handler.Expression())
	if table == nil || len(table.Declarations) != 1 || table.Declarations[0] == row ||
		(!ast.IsImportSpecifier(table.Declarations[0]) && !ast.IsParameterDeclaration(table.Declarations[0])) {
		return false
	}
	source := astkit.ValueDeclaration(input, typeChecker)
	return source != nil && ast.IsParameterDeclaration(source) && source.Initializer() == nil && source.Parent.Body() != nil &&
		!collections.MayChange(typeChecker.GetSymbolAtLocation(input), source.Parent.Body(), typeChecker)
}

func appendsRowValues(input, value, row *ast.Node, typeChecker *checker.Checker) bool {
	item := ast.SkipOuterExpressions(value, ast.OEKAll)
	if reducesRowBatch(input, item, row, typeChecker) {
		return true
	}
	if ast.IsIdentifier(item) {
		// A local name for the appended batch must still hold the original
		// list when appended. An intervening mutation can empty it.
		constant := collections.UnchangedConstantBefore(item, tsx.Parent(value), typeChecker)
		if constant == nil || constant.Scope != tsx.Parent(row) || constant.Binding.Pos() >= item.Pos() ||
			collections.WrittenBindings(constant.Scope, typeChecker).Aliases.Has(item.Text()) {
			return false
		}
		item = ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
		if !ast.IsCallExpression(item) {
			return false
		}
	}
	if ast.IsSpreadElement(tsx.Parent(value)) && spreadsRowHandlerResult(input, item, row, typeChecker) {
		return true
	}
	if enumerated := collections.EnumeratedArgument(item, typeChecker); enumerated != nil {
		source := ast.SkipOuterExpressions(enumerated, ast.OEKAll)
		return refersToParameter(source, row, typeChecker) ||
			ast.IsPropertyAccessExpression(source) && refersToParameter(source.Expression(), row, typeChecker)
	}
	// Flattening an instance collection via a row method copies the same
	// prefix as reading an array field. Require a typed result on the row
	// itself, not a helper that could return a fixed configuration list.
	if ast.IsCallExpression(item) && len(tsx.Arguments(item)) == 0 &&
		ast.IsPropertyAccessExpression(input) && input.Expression().Kind == ast.KindThisKeyword {
		method := item.Expression()
		return ast.IsPropertyAccessExpression(method) && refersToParameter(method.Expression(), row, typeChecker) &&
			typeChecker.IsArrayType(typeChecker.GetTypeAtLocation(item))
	}
	// Appending an array field from each caller-supplied row also copies the
	// prefix. Exclude local lists of groups, which can have a fixed small size.
	field := item
	if ast.IsNonNullExpression(value) && value.Expression() == item {
		field = value
	}
	if !ast.IsPropertyAccessExpression(item) || !refersToParameter(item.Expression(), row, typeChecker) ||
		!ast.IsIdentifier(input) || !typeChecker.IsArrayType(typeChecker.GetTypeAtLocation(field)) {
		return false
	}
	source := astkit.ValueDeclaration(input, typeChecker)
	return source != nil && source.Kind == ast.KindParameter
}

// A field or parameter default that lists a few entries by hand is a configuration list, not a collection that
// follows data, unless the class itself adds to the field.
func startsAsShortList(list *ast.Node, typeChecker *checker.Checker) bool {
	var symbol *ast.Symbol
	field := ast.IsPropertyAccessExpression(list) && list.Expression().Kind == ast.KindThisKeyword
	if field {
		symbol = typeChecker.GetSymbolAtLocation(list.Name())
	} else if ast.IsIdentifier(list) {
		symbol = typeChecker.GetSymbolAtLocation(list)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsParameterDeclaration(declaration) && !(field && ast.IsPropertyDeclaration(declaration)) || declaration.Initializer() == nil {
		return false
	}
	literal := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if !ast.IsArrayLiteralExpression(literal) || len(literal.Elements()) == 0 || len(literal.Elements()) > collections.SmallLiteralLimit ||
		slices.ContainsFunc(literal.Elements(), ast.IsSpreadElement) {
		return false
	}
	return !field || !addsToField(tsx.FindAncestor(declaration, ast.IsClassLike), list.Name().Text())
}

var growingArrayMethods = map[string]bool{"push": true, "unshift": true, "splice": true}

// Whether the class reassigns `this.name` or adds entries to it.
func addsToField(class *ast.Node, name string) bool {
	if class == nil {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsPropertyAccessExpression(node) && node.Expression().Kind == ast.KindThisKeyword && node.Name().Text() == name {
			parent := tsx.Parent(node)
			if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Left == node && ast.IsAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind) {
				return true
			}
			if ast.IsPropertyAccessExpression(parent) && growingArrayMethods[parent.Name().Text()] && ast.IsCallExpression(tsx.Parent(parent)) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return tsx.ForEachChildUntil(class, visit)
}

// Every branch must preserve the same prefix, even when different row types
// append different values.
func copiesArrayPrefix(input, seed *ast.Node, callback model.CallbackFunction, copies []*ast.Node, typeChecker *checker.Checker) bool {
	initial := ast.SkipOuterExpressions(seed, ast.OEKAll)
	if !ast.IsArrayLiteralExpression(initial) || len(initial.Elements()) != 0 ||
		ast.IsArrayLiteralExpression(input) || collections.EnumeratedArgument(input, typeChecker) != nil ||
		len(copies) == 0 || startsAsShortList(input, typeChecker) {
		return false
	}
	for _, alternative := range collections.TypeParts(typeChecker.GetTypeAtLocation(input)) {
		if !typeChecker.IsArrayType(alternative) {
			return false
		}
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) < 2 {
		return false
	}
	for _, parameter := range parameters {
		if parameter.Initializer() != nil || !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return false
		}
	}
	appendResults := make(map[*ast.Node]bool, len(copies))
	for _, copied := range copies {
		result := arrayAppendResult(input, parameters[1], copied, typeChecker)
		if result == nil {
			return false
		}
		if !ast.IsArrowFunction(callback) && !directFunctionAppend(callback, result, typeChecker) {
			return false
		}
		appendResults[result] = true
	}
	return preservesPrefix(callback, appendResults, typeChecker)
}

// An ordinary function has its own this and arguments, which can alias the
// accumulator. Only accept a direct return of [...accumulator, item].
func directFunctionAppend(callback model.CallbackFunction, result *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsFunctionExpression(callback) || collections.SyncCallback(callback) == nil || !ast.IsArrayLiteralExpression(result) {
		return false
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) != 2 || parameters[0].Name().Text() == "arguments" || parameters[1].Name().Text() == "arguments" {
		return false
	}
	statements := tsx.Statements(callback.Body())
	if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
		return false
	}
	return ast.SkipOuterExpressions(statements[0].Expression(), ast.OEKAll) == result &&
		refersToParameter(result.Elements()[1], parameters[1], typeChecker)
}

func arrayAppendResult(input, row, copied *ast.Node, typeChecker *checker.Checker) *ast.Node {
	result := tsx.Parent(copied)
	switch {
	case ast.IsSpreadElement(copied) && ast.IsArrayLiteralExpression(result):
		items := result.Elements()
		if len(items) != 2 || items[0] != copied {
			return nil
		}
		if ast.IsSpreadElement(items[1]) && !refersToParameter(items[1].Expression(), row, typeChecker) &&
			!appendsRowValues(input, items[1].Expression(), row, typeChecker) {
			return nil
		}
	case ast.IsIdentifier(copied) && ast.IsPropertyAccessExpression(result) && result.Name().Text() == "concat":
		result = tsx.Parent(result)
		if !ast.IsCallExpression(result) || len(tsx.Arguments(result)) != 1 {
			return nil
		}
		item := ast.SkipOuterExpressions(tsx.Arguments(result)[0], ast.OEKAll)
		if !ast.IsObjectLiteralExpression(item) && !refersToParameter(item, row, typeChecker) &&
			!appendsRowValues(input, item, row, typeChecker) &&
			!(ast.IsArrayLiteralExpression(item) && len(item.Elements()) == 1 && !ast.IsSpreadElement(item.Elements()[0])) {
			return nil
		}
	default:
		return nil
	}
	return result
}

func preservesPrefix(callback model.CallbackFunction, appendResults map[*ast.Node]bool, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(callback)
	accumulator := parameters[0]
	// Each append reads the accumulator once. Every other use must be a
	// pass-through return, including the inactive side of a conditional.
	allowedReads := len(appendResults)
	var preserves func(*ast.Node) bool
	preserves = func(expression *ast.Node) bool {
		if expression == nil {
			return false
		}
		result := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if appendResults[result] {
			return true
		}
		if ast.IsConditionalExpression(result) {
			branch := result.AsConditionalExpression()
			return preserves(branch.WhenTrue) && preserves(branch.WhenFalse)
		}
		if !refersToParameter(result, accumulator, typeChecker) {
			return false
		}
		allowedReads++
		return true
	}
	body := tsx.Unreparse(callback.Body())
	if ast.IsBlock(body) {
		if !exitsReducer(body) {
			return false
		}
	} else if !preserves(body) {
		return false
	}
	reads := 0
	hasNestedBatch := false
	var invalid func(*ast.Node) bool
	invalid = func(node *ast.Node) bool {
		// The inner reducer's returns and parameter names belong to its own
		// scope. An actual capture of the outer accumulator still invalidates it.
		if ast.IsArrowFunction(node) {
			call := tsx.Parent(sharedmisc.OutermostExpression(node))
			if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) && call.Expression().Name().Text() == "reduce" {
				parent := tsx.Parent(sharedmisc.OutermostExpression(call))
				if ast.IsCallExpression(parent) && appendResults[parent] ||
					ast.IsSpreadElement(parent) && appendResults[tsx.Parent(parent)] {
					hasNestedBatch = true
					return len(coresyntaxast.ReferencesOf(accumulator.Name(), node, typeChecker)) != 0
				}
			}
		}
		if ast.IsReturnStatement(node) && !preserves(node.Expression()) {
			return true
		}
		if collections.SameIdentifier(node, accumulator.Name()) {
			reads++
		}
		return tsx.ForEachChildUntil(node, invalid)
	}
	if invalid(body) || reads != allowedReads {
		return false
	}
	// The outer reducer can append every time while the inner one uses the
	// outer index (or a local derived from it) to produce only one nonempty batch.
	if (allowedReads > len(appendResults) || hasNestedBatch) && len(parameters) >= 3 && indexMayLimitAppends(body, parameters[2], appendResults, typeChecker) {
		return skipsSingleIndex(callback, appendResults, typeChecker)
	}
	return true
}

// A strict comparison can skip at most one index when every other iteration
// appends the current item directly. A spread batch could itself be bounded.
func skipsSingleIndex(callback model.CallbackFunction, appendResults map[*ast.Node]bool, typeChecker *checker.Checker) bool {
	condition, whenTrue, whenFalse := directReducerBranches(tsx.Unreparse(callback.Body()))
	if whenTrue == nil || whenFalse == nil {
		return false
	}
	parameters := tsx.Parameters(callback)
	skipWhenTrue := refersToParameter(whenTrue, parameters[0], typeChecker)
	grow := whenFalse
	if !skipWhenTrue {
		if !refersToParameter(whenFalse, parameters[0], typeChecker) {
			return false
		}
		grow = whenTrue
	}
	grow = ast.SkipOuterExpressions(grow, ast.OEKAll)
	return appendResults[grow] && ast.IsArrayLiteralExpression(grow) &&
		refersToParameter(grow.Elements()[1], parameters[1], typeChecker) &&
		singleIndexBranch(condition, skipWhenTrue, callback, typeChecker)
}

func directReducerBranches(body *ast.Node) (condition, whenTrue, whenFalse *ast.Node) {
	body = ast.SkipOuterExpressions(body, ast.OEKAll)
	if ast.IsConditionalExpression(body) {
		branch := body.AsConditionalExpression()
		return branch.Condition, branch.WhenTrue, branch.WhenFalse
	}
	if !ast.IsBlock(body) {
		return nil, nil, nil
	}
	statements := tsx.Statements(body)
	if len(statements) != 2 || !ast.IsIfStatement(statements[0]) || !ast.IsReturnStatement(statements[1]) {
		return nil, nil, nil
	}
	branch := statements[0].AsIfStatement()
	if branch.ElseStatement != nil || !ast.IsReturnStatement(branch.ThenStatement) {
		return nil, nil, nil
	}
	return branch.Expression, branch.ThenStatement.Expression(), statements[1].Expression()
}

func pushBeforeAppend(body *ast.Node, appendResults map[*ast.Node]bool) *ast.Node {
	if !ast.IsBlock(body) {
		return nil
	}
	statements := tsx.Statements(body)
	if len(statements) < 2 {
		return nil
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil || !appendResults[ast.SkipOuterExpressions(last.Expression(), ast.OEKAll)] {
		return nil
	}
	previous := statements[len(statements)-2]
	if !ast.IsExpressionStatement(previous) || !ast.IsCallExpression(previous.Expression()) {
		return nil
	}
	call := previous.Expression()
	method := call.Expression()
	if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "push" || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	return call
}

// An index assigned after a guard can still control the next iteration.
// Exempt only direct payloads of the append or a final bookkeeping push.
func indexMayLimitAppends(body, index *ast.Node, appendResults map[*ast.Node]bool, typeChecker *checker.Checker) bool {
	record := pushBeforeAppend(body, appendResults)
	var usesIndex func(*ast.Node) bool
	usesIndex = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && refersToParameter(node, index, typeChecker) {
			parent := tsx.Parent(node)
			for !appendResults[parent] && (ast.IsPropertyAssignment(parent) || ast.IsObjectLiteralExpression(parent) || ast.IsArrayLiteralExpression(parent)) {
				parent = tsx.Parent(parent)
			}
			return parent != record && !appendResults[parent]
		}
		return tsx.ForEachChildUntil(node, usesIndex)
	}
	return usesIndex(body)
}

func CheckReducer(call model.MethodCall, context *rule.Context) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	callback := collections.SyncCallback(tsx.Unreparse(arguments[0]))
	if callback == nil {
		return
	}
	proofOnly := context.Scan.ProofOnly(reduceRuleID)
	if proofOnly {
		if len(arguments) != 2 {
			return
		}
		seed := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
		if !isEmptyObjectLiteral(seed) && (!ast.IsArrayLiteralExpression(seed) || len(seed.Elements()) != 0) {
			return
		}
	}
	typeChecker := context.Checker
	copies := returnedCopies(callback, typeChecker)
	if len(copies) == 0 {
		return
	}
	callee := tsx.Unreparse(call.Expression())
	input := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	confirmed := func() bool {
		return len(arguments) == 2 && (copiesArrayPrefix(input, arguments[1], callback, copies, typeChecker) ||
			isEmptyObjectLiteral(arguments[1]) && (copiesRecursiveObject(input, callback, copies, typeChecker) ||
				copiesJSONEntries(input, callback, copies, context)))
	}
	if proofOnly && !confirmed() {
		return
	}
	// Without an initial value, the first input item becomes the accumulator.
	maxItemsForOneStep := 1
	if len(arguments) == 1 {
		maxItemsForOneStep = 2
	}
	if (ast.IsArrayLiteralExpression(input) && len(input.Elements()) <= maxItemsForOneStep && !slices.ContainsFunc(input.Elements(), ast.IsSpreadElement)) || hasSmallObjectEnumeration(input, typeChecker) {
		return
	}
	body := tsx.Unreparse(callback.Body())
	if !collections.IsStandardArrayCall(call, typeChecker) || (ast.IsBlock(body) && collections.MayChange(typeChecker.GetSymbolAtLocation(tsx.Parameters(callback)[0].Name()), body, typeChecker)) {
		return
	}
	// A custom collection can borrow Array<T>['reduce'] as its signature without using Array's implementation.
	method := astkit.ValueDeclaration(callee.Name(), typeChecker)
	if method != nil && !reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(method)) {
		return
	}
	// One diagnostic per reducer. A contextual first return must not hide a later growing copy.
	var firstReason string
	for _, spread := range copies {
		reason := boundedReduceReason(call, input, spread, context)
		if reason == "" && hasFiniteAccumulatorKeys(spread, typeChecker) {
			reason = finiteKeyReason
		}
		if reason == "" && hasClosedAccumulatorType(spread, callback, typeChecker) {
			reason = closedAccumulatorReason
		}
		if reason == "" {
			var details *rule.Object
			if proofOnly || confirmed() {
				details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.CopiedPrefix)
			}
			context.Report(spread, reduceRuleID, collectionReduceCopyMessage, "", details)
			return
		}
		if firstReason == "" {
			firstReason = reason
		}
	}
	if !proofOnly {
		context.Report(copies[0], reduceRuleID, collectionReduceCopyMessage, firstReason, nil)
	}
}

const collectionReduceCopyMessage = "Repeatedly copying a growing accumulator can take quadratic time. If intermediate versions are unobserved, build one fresh accumulator while preserving the original item order."
