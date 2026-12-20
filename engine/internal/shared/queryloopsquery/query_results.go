// Port of lib/performance/query-loops/query-results.ts.
package queryloopsquery

import (
	"math"
	"regexp"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var promiseConsumers = map[string]bool{"all": true, "allSettled": true, "any": true, "race": true}

// canonicalArrayIndex is `/^(?:0|[1-9]\d*)$/`. Go's regexp is fine here: the digit class is spelled out and `$` without
// the multiline flag matches only at the end of the text, as in JavaScript.
var canonicalArrayIndex = regexp.MustCompile(`^(?:0|[1-9][0-9]*)$`)

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 9007199254740991

// ClientSideQueryResult is the ClientSideQuery interface of query-results.ts, renamed because Go cannot give a type
// and a function the same exported name. It holds the `receiver.method` name of a chained call that filters or sorts a
// query result, the field it tests, and for a sort the direction the comparator implies.
type ClientSideQueryResult struct {
	// Method is the MemberName node.
	Method *ast.Node
	Field  string
	// Value is nil when undefined, else a string, a float64 or a bool.
	Value any
	// Direction is "" when undefined, else "ASC" or "DESC".
	Direction string
}

// callbackResultOf is the CallbackResult interface of query-results.ts: a callback `(a, b) => expression` with only
// plain identifier parameters, and the expression it returns.
type callbackResultOf struct {
	parameters []string
	result     *ast.Node
}

// sortedField is the SortedField interface of query-results.ts.
type sortedField struct {
	field     string
	direction string
}

// outsideWrappers is outermostExpression of ast-semantics.ts, imported there under this name.
func outsideWrappers(expression *ast.Node) *ast.Node {
	return sharedmisc.OutermostExpression(expression)
}

// IsDiscardedValue is isDiscardedValue of query-results.ts.
func IsDiscardedValue(value *ast.Node) bool {
	expression := outsideWrappers(value)
	for ast.IsBinaryExpression(parentOf(expression)) &&
		parentOf(expression).AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken {
		if tsx.Unreparse(parentOf(expression).AsBinaryExpression().Left) == expression {
			return true
		}
		expression = outsideWrappers(parentOf(expression))
	}
	return ast.IsExpressionStatement(parentOf(expression)) || ast.IsVoidExpression(parentOf(expression))
}

// AwaitedResult is awaitedResult of query-results.ts; nil where TypeScript returns undefined.
func AwaitedResult(call *ast.Node) *ast.Node {
	expression := outsideWrappers(call)
	awaited := parentOf(expression)
	if ast.IsAwaitExpression(awaited) && expressionOf(awaited) == expression {
		return awaited
	}
	return nil
}

// FirstElementRead is firstElementRead of query-results.ts; nil where TypeScript returns undefined.
func FirstElementRead(receiver *ast.Node) *ast.Node {
	expression := outsideWrappers(receiver)
	access := parentOf(expression)
	if !ast.IsElementAccessExpression(access) ||
		expressionOf(access) != expression ||
		!ast.IsNumericLiteral(tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)) ||
		tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression).Text() != "0" {
		return nil
	}

	// A write can target either the array slot or a field on the selected row.
	use := outsideWrappers(access)
	for (ast.IsPropertyAccessExpression(parentOf(use)) || ast.IsElementAccessExpression(parentOf(use))) &&
		expressionOf(parentOf(use)) == use {
		use = outsideWrappers(parentOf(use))
	}
	if !ast.IsAssignmentTarget(use) && !ast.IsDeleteExpression(parentOf(use)) && !IsDiscardedValue(use) {
		return access
	}
	return nil
}

func standardPromiseConsumer(argument *ast.Node, typeChecker *checker.Checker, single bool) bool {
	consumer := parentOf(argument)
	if !ast.IsCallExpression(consumer) ||
		firstArgument(consumer) != argument ||
		!ast.IsPropertyAccessExpression(expressionOf(consumer)) {
		return false
	}
	name := expressionOf(consumer).Name().Text()
	if (single && name != "resolve") || (!single && !promiseConsumers[name]) {
		return false
	}
	standard, ok := collections.StandardInterface(consumer, typeChecker)
	return ok && standard == "PromiseConstructor"
}

// hasAsteriskToken is `'asteriskToken' in callback && callback.asteriskToken`: only function declarations, function
// expressions and methods carry the token.
func hasAsteriskToken(function *ast.Node) bool {
	switch function.Kind {
	case ast.KindFunctionDeclaration:
		return function.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return function.AsFunctionExpression().AsteriskToken != nil
	case ast.KindMethodDeclaration:
		return function.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

// hasAsyncModifier is `callback.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)`.
func hasAsyncModifier(function *ast.Node) bool {
	modifiers := function.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == ast.KindAsyncKeyword {
			return true
		}
	}
	return false
}

// ConsumesLazyQuery is consumesLazyQuery of query-results.ts.
func ConsumesLazyQuery(call *ast.Node, typeChecker *checker.Checker) bool {
	expression := outsideWrappers(call)
	parent := parentOf(expression)
	if ast.IsAwaitExpression(parent) {
		return true
	}
	if ast.IsArrayLiteralExpression(parent) {
		return standardPromiseConsumer(outsideWrappers(parent), typeChecker, false)
	}
	if ast.IsCallExpression(parent) {
		return standardPromiseConsumer(expression, typeChecker, true)
	}
	var callback *ast.Node
	if ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == expression {
		callback = parent
	} else if ast.IsReturnStatement(parent) {
		callback = tsx.FindAncestor(parent, ast.IsFunctionLike)
	}
	if callback == nil || hasAsteriskToken(callback) {
		return false
	}
	if hasAsyncModifier(callback) {
		return true
	}
	// Only a function expression can be passed on as an argument.
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return false
	}
	argument := outsideWrappers(callback)
	mapCall := parentOf(argument)
	if !ast.IsCallExpression(mapCall) ||
		firstArgument(mapCall) != argument ||
		!ast.IsPropertyAccessExpression(expressionOf(mapCall)) ||
		expressionOf(mapCall).Name().Text() != "map" {
		return false
	}
	items := outsideWrappers(mapCall)
	// Building an array of thenables does not execute them. Native Promise combinators consume it.
	return standardPromiseConsumer(items, typeChecker, false) && collections.IsStandardArrayCall(mapCall, typeChecker)
}

// isMethodCall of query-results.ts.
func isMethodCall(call *ast.Node, property *ast.Node) bool {
	return expressionOf(call) == property
}

// ChainedMethod is chainedMethod of query-results.ts; nil where TypeScript returns undefined.
func ChainedMethod(receiver *ast.Node) model.MethodCall {
	expression := outsideWrappers(receiver)
	property := parentOf(expression)
	if !ast.IsPropertyAccessExpression(property) || expressionOf(property) != expression {
		return nil
	}
	call := parentOf(property)
	if ast.IsCallExpression(call) && isMethodCall(call, property) {
		return call
	}
	return nil
}

// callbackResult returns nil where TypeScript returns undefined.
func callbackResult(call *ast.Node, arity int) *callbackResultOf {
	if len(callArguments(call)) != 1 {
		return nil
	}
	callback := callArguments(call)[0]
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return nil
	}
	if hasAsteriskToken(callback) || hasAsyncModifier(callback) || len(tsx.Parameters(callback)) != arity {
		return nil
	}
	for _, parameter := range tsx.Parameters(callback) {
		if !ast.IsIdentifier(parameter.Name()) ||
			parameter.AsParameterDeclaration().Initializer != nil ||
			parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return nil
		}
	}
	var result *ast.Node
	if ast.IsBlock(callback.Body()) {
		statements := tsx.Statements(callback.Body())
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
			return nil
		}
		result = statements[0].AsReturnStatement().Expression
	} else {
		result = callback.Body()
	}
	if result == nil {
		return nil
	}
	parameters := []string{}
	for _, parameter := range tsx.Parameters(callback) {
		if ast.IsIdentifier(parameter.Name()) {
			parameters = append(parameters, parameter.Name().Text())
		}
	}
	return &callbackResultOf{parameters: parameters, result: skipOuterExpressions(result)}
}

// fieldOn returns "" where TypeScript returns undefined: a member name is never empty.
func fieldOn(expression *ast.Node, parameter string) string {
	if ast.IsPropertyAccessExpression(expression) &&
		ast.IsIdentifier(expressionOf(expression)) &&
		expressionOf(expression).Text() == parameter {
		return expression.Name().Text()
	}
	return ""
}

// NumericSortOperand is numericSortOperand of query-results.ts.
// Subtraction coerces its operands, so database ordering matches JavaScript only for numeric fields.
func NumericSortOperand(operand *ast.Node, typeChecker *checker.Checker) bool {
	operandType := typeChecker.GetTypeAtLocation(operand)
	members := []*checker.Type{operandType}
	if operandType.IsUnion() {
		members = operandType.Types()
	}
	if len(members) == 0 {
		return false
	}
	for _, member := range members {
		if member.Flags()&checker.TypeFlagsNumberLike == 0 {
			return false
		}
	}
	return true
}

// scalarLiteralValue returns a string, a float64 or a bool; ok is false where TypeScript returns undefined.
func scalarLiteralValue(expression *ast.Node) (value any, ok bool) {
	literal := skipOuterExpressions(expression)
	if ast.IsStringLiteral(literal) {
		return literal.Text(), true
	}
	if literal.Kind == ast.KindTrueKeyword {
		return true, true
	}
	if literal.Kind == ast.KindFalseKeyword {
		return false, true
	}
	negative := false
	numeric := literal
	if ast.IsPrefixUnaryExpression(numeric) && numeric.AsPrefixUnaryExpression().Operator == ast.KindMinusToken {
		negative = true
		numeric = skipOuterExpressions(tsx.Unreparse(numeric.AsPrefixUnaryExpression().Operand))
	}
	if ast.IsNumericLiteral(numeric) {
		parsed, parsedOk := jskit.ToNumber(numeric.Text())
		if parsedOk && !math.IsInf(parsed, 0) {
			if negative {
				return -parsed, true
			}
			return parsed, true
		}
	}
	return nil, false
}

// equalityFilter returns ok false where TypeScript returns undefined; value is a string, a float64 or a bool.
func equalityFilter(call *ast.Node) (field string, value any, ok bool) {
	callback := callbackResult(call, 1)
	if callback == nil ||
		!ast.IsBinaryExpression(callback.result) ||
		callback.result.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return "", nil, false
	}
	left, right := callback.result.AsBinaryExpression().Left, callback.result.AsBinaryExpression().Right
	if rightValue, hasRightValue := scalarLiteralValue(right); hasRightValue {
		field := fieldOn(left, callback.parameters[0])
		if field != "" {
			return field, rightValue, true
		}
		return "", nil, false
	}
	if leftValue, hasLeftValue := scalarLiteralValue(left); hasLeftValue {
		field := fieldOn(right, callback.parameters[0])
		if field != "" {
			return field, leftValue, true
		}
		return "", nil, false
	}
	return "", nil, false
}

// positiveSafeInteger is `typeof value === 'number' && Number.isSafeInteger(value) && value > 0`.
func positiveSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger && value > 0
}

func hasUseStrictDirective(statements []*ast.Node) bool {
	for _, statement := range statements {
		if !ast.IsExpressionStatement(statement) || !ast.IsStringLiteral(statement.AsExpressionStatement().Expression) {
			return false
		}
		if statement.AsExpressionStatement().Expression.Text() == "use strict" {
			return true
		}
	}
	return false
}

// hasModuleScriptExtension is `/\.m[jt]s$/i.test(fileName)`, spelled out to keep the ASCII-only case folding of the
// JavaScript regular expression.
func hasModuleScriptExtension(fileName string) bool {
	if len(fileName) < 4 {
		return false
	}
	suffix := fileName[len(fileName)-4:]
	lower := func(character byte) byte {
		if character >= 'A' && character <= 'Z' {
			return character + ('a' - 'A')
		}
		return character
	}
	return suffix[0] == '.' && lower(suffix[1]) == 'm' && (lower(suffix[2]) == 'j' || lower(suffix[2]) == 't') && lower(suffix[3]) == 's'
}

// Strict-mode functions leave `arguments` unmapped, so writes to `arguments[i]` cannot mutate parameters.
func isStrictScope(scope *ast.Node) bool {
	sourceFile := sourceFileOf(scope)
	if ast.IsExternalModule(sourceFile) || hasModuleScriptExtension(sourceFile.FileName()) {
		return true
	}
	if hasUseStrictDirective(tsx.Statements(sourceFile.AsNode())) {
		return true
	}
	for current := scope; current != nil; current = parentOf(current) {
		if ast.IsClassLike(current) {
			return true
		}
		if ast.IsFunctionLike(current) && current.Body() != nil && ast.IsBlock(current.Body()) &&
			hasUseStrictDirective(tsx.Statements(current.Body())) {
			return true
		}
	}
	return false
}

// mappedParameterIndex returns ok false where TypeScript returns undefined.
func mappedParameterIndex(binding *ast.Node, scope *ast.Node) (index int, ok bool) {
	if !ast.IsParameterDeclaration(binding) || !ast.IsFunctionLike(scope) || ast.IsArrowFunction(scope) {
		return 0, false
	}
	if isStrictScope(scope) {
		return 0, false
	}
	for _, parameter := range tsx.Parameters(scope) {
		if !ast.IsIdentifier(parameter.Name()) ||
			parameter.AsParameterDeclaration().Initializer != nil ||
			parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return 0, false
		}
	}
	// A `this` parameter is erased from the emitted function, so it takes no runtime argument slot.
	for _, parameter := range tsx.Parameters(scope) {
		if parameter == binding {
			return index, true
		}
		if !(ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == "this") {
			index++
		}
	}
	return 0, false
}

// The function's own `arguments` object, rather than a shadowing binding or a member name.
func isOwnArguments(target *ast.Node, sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(target) ||
		target.Text() != "arguments" ||
		(ast.IsPropertyAccessExpression(parentOf(target)) && parentOf(target).Name() == target) {
		return false
	}
	symbol := sharedmisc.SymbolOf(target, typeChecker)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if sourceFileOf(declaration) == sourceFile {
			return false
		}
	}
	return true
}

func isMappedArgumentsWrite(node *ast.Node, paramIndex int, sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	if !ast.IsElementAccessExpression(node) {
		return false
	}
	if !isOwnArguments(skipOuterExpressions(expressionOf(node)), sourceFile, typeChecker) {
		return false
	}
	if !ast.IsAssignmentTarget(outsideWrappers(node)) {
		return false
	}
	var index *ast.Node
	if argument := node.AsElementAccessExpression().ArgumentExpression; argument != nil {
		index = skipOuterExpressions(tsx.Unreparse(argument))
	}
	if index != nil && ast.IsNumericLiteral(index) {
		parsed, ok := jskit.ToNumber(index.Text())
		return ok && parsed == float64(paramIndex)
	}
	if index != nil && ast.IsStringLiteralLike(index) {
		if !canonicalArrayIndex.MatchString(index.Text()) {
			return false
		}
		parsed, ok := jskit.ToNumber(index.Text())
		return ok && parsed == float64(paramIndex)
	}
	return true
}

func isDirectEval(node *ast.Node, sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := skipOuterExpressions(expressionOf(node))
	if !ast.IsIdentifier(callee) || callee.Text() != "eval" {
		return false
	}
	symbol := sharedmisc.SymbolOf(callee, typeChecker)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if sourceFileOf(declaration) == sourceFile {
			return false
		}
	}
	return true
}

// An `arguments` object used anywhere else can be aliased and written after the limit check, which
// the direct index scan above cannot see.
func escapesArguments(node *ast.Node, sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	if !isOwnArguments(node, sourceFile, typeChecker) {
		return false
	}
	use := outsideWrappers(node)
	parent := parentOf(use)
	return !((ast.IsElementAccessExpression(parent) && expressionOf(parent) == use) ||
		(ast.IsPropertyAccessExpression(parent) && expressionOf(parent) == use && parent.Name().Text() == "length"))
}

func hasAssignment(scope *ast.Node, symbol *ast.Symbol, name string, typeChecker *checker.Checker, paramIndex int, hasParamIndex bool) bool {
	assigned := false
	sourceFile := sourceFileOf(scope)
	var visit func(node *ast.Node, inOwnArgumentsScope bool)
	visit = func(node *ast.Node, inOwnArgumentsScope bool) {
		if assigned {
			return
		}
		if isDirectEval(node, sourceFile, typeChecker) {
			assigned = true
			return
		}
		if ast.IsIdentifier(node) &&
			node.Text() == name &&
			sharedmisc.SymbolOf(node, typeChecker) == symbol &&
			ast.IsAssignmentTarget(outsideWrappers(node)) {
			assigned = true
			return
		}
		if inOwnArgumentsScope &&
			hasParamIndex &&
			(isMappedArgumentsWrite(node, paramIndex, sourceFile, typeChecker) || escapesArguments(node, sourceFile, typeChecker)) {
			assigned = true
			return
		}
		childArgumentsScope := inOwnArgumentsScope && (!ast.IsFunctionLike(node) || ast.IsArrowFunction(node))
		tsx.ForEachChild(node, func(child *ast.Node) { visit(child, childArgumentsScope) })
	}
	tsx.ForEachChild(scope, func(child *ast.Node) { visit(child, true) })
	return assigned
}

// A narrowed mutable binding can be changed by a closure while an async query awaits.
func isImmutableBinding(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	binding := symbol.Declarations[0]
	for ast.IsBindingElement(binding) &&
		(ast.IsObjectBindingPattern(parentOf(binding)) || ast.IsArrayBindingPattern(parentOf(binding))) {
		binding = parentOf(parentOf(binding))
	}
	if ast.IsVariableDeclaration(binding) && coresyntaxast.IsImmutableVariable(binding) {
		return true
	}
	if (!ast.IsVariableDeclaration(binding) && !ast.IsParameterDeclaration(binding)) ||
		sourceFileOf(binding) != sourceFileOf(identifier) {
		return false
	}
	flags := ast.GetCombinedModifierFlags(binding)
	sourceFile := sourceFileOf(binding)
	// A module keeps its top-level bindings file-local, so scanning its file covers every write. A
	// script shares its globals with the other scripts in the program, and those writes are not here.
	fileLocal := ast.IsExternalModule(sourceFile) && flags&(ast.ModifierFlagsExport|ast.ModifierFlagsAmbient) == 0
	scope := tsx.FindAncestor(binding, ast.IsFunctionLike)
	if scope == nil && fileLocal {
		scope = sourceFile.AsNode()
	}
	if scope == nil {
		return false
	}
	paramIndex, hasParamIndex := mappedParameterIndex(binding, scope)
	return !hasAssignment(scope, symbol, identifier.Text(), typeChecker, paramIndex, hasParamIndex)
}

func isPositiveIntegerLiteral(node *ast.Node) bool {
	if !ast.IsNumericLiteral(node) {
		return false
	}
	parsed, ok := jskit.ToNumber(node.Text())
	return ok && positiveSafeInteger(parsed)
}

// positiveLimit takes a nil checker for the omitted argument.
func positiveLimit(bound *ast.Node, typeChecker *checker.Checker) bool {
	value := skipOuterExpressions(bound)
	if isPositiveIntegerLiteral(value) {
		return true
	}
	if typeChecker == nil || !ast.IsIdentifier(value) || !isImmutableBinding(value, typeChecker) {
		return false
	}
	initialized := sharedmisc.ConstInitializer(value, typeChecker)
	if initialized != nil && isPositiveIntegerLiteral(initialized) {
		return true
	}
	valueType := typeChecker.GetTypeAtLocation(value)
	members := []*checker.Type{valueType}
	if valueType.IsUnion() {
		members = valueType.Types()
	}
	if len(members) == 0 {
		return false
	}
	for _, member := range members {
		if !member.IsNumberLiteral() {
			return false
		}
		literalValue, isNumber := member.AsLiteralType().Value().(jsnum.Number)
		if !isNumber || !positiveSafeInteger(float64(literalValue)) {
			return false
		}
	}
	return true
}

// `(a, b) => a.x - b.x` sorts ascending and `(a, b) => b.x - a.x` sorts descending. ok is false where TypeScript
// returns undefined; typeChecker is nil for the omitted argument.
func topKSort(call *ast.Node, typeChecker *checker.Checker) (sorted sortedField, ok bool) {
	slice := ChainedMethod(call)
	slicesTopRows := func() bool {
		if slice == nil || expressionOf(slice).Name().Text() != "slice" || IsDiscardedValue(slice) {
			return false
		}
		arguments := callArguments(slice)
		return len(arguments) == 2 &&
			ast.IsNumericLiteral(arguments[0]) &&
			arguments[0].Text() == "0" &&
			positiveLimit(arguments[1], typeChecker)
	}
	if FirstElementRead(call) == nil && !slicesTopRows() {
		return sortedField{}, false
	}
	callback := callbackResult(call, 2)
	if callback == nil ||
		!ast.IsBinaryExpression(callback.result) ||
		callback.result.AsBinaryExpression().OperatorToken.Kind != ast.KindMinusToken {
		return sortedField{}, false
	}
	left, right := callback.result.AsBinaryExpression().Left, callback.result.AsBinaryExpression().Right
	// Subtraction coerces, so a comparator over unverified operands does not prove the database can
	// order the same way: a text field would sort lexically in SQL and numerically in JavaScript.
	if typeChecker == nil || !NumericSortOperand(left, typeChecker) || !NumericSortOperand(right, typeChecker) {
		return sortedField{}, false
	}
	first, second := callback.parameters[0], callback.parameters[1]
	if ascending := fieldOn(left, first); ascending != "" && fieldOn(right, second) == ascending {
		return sortedField{field: ascending, direction: "ASC"}, true
	}
	if descending := fieldOn(left, second); descending != "" && fieldOn(right, first) == descending {
		return sortedField{field: descending, direction: "DESC"}, true
	}
	return sortedField{}, false
}

// ClientSideQuery is clientSideQuery of query-results.ts; nil where TypeScript returns undefined. A nil checker stands
// for the omitted argument.
func ClientSideQuery(receiver *ast.Node, typeChecker *checker.Checker) *ClientSideQueryResult {
	call := ChainedMethod(receiver)
	if call == nil || IsDiscardedValue(call) {
		return nil
	}
	method := expressionOf(call).Name()
	if method.Text() == "filter" {
		if field, value, ok := equalityFilter(call); ok {
			return &ClientSideQueryResult{Method: method, Field: field, Value: value}
		}
		return nil
	}
	if method.Text() == "sort" {
		if sorted, ok := topKSort(call, typeChecker); ok {
			return &ClientSideQueryResult{Method: method, Field: sorted.field, Direction: sorted.direction}
		}
	}
	return nil
}
