// Port of lib/performance/request/json-stringify-iteration.ts.
package requestwebhook

import (
	"math"
	"strconv"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// nodeText is node.getText(): the source text of the node without leading trivia.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// The names that take a new value on each pass: the item and index parameters of an array callback
// (not a reduce accumulator or the array itself) and the variables a `for` statement declares.
func iterationBindings(loop *ast.Node) []*ast.Node {
	if ast.IsCallExpression(loop) {
		arguments := tsx.Arguments(loop)
		if len(arguments) == 0 {
			return []*ast.Node{}
		}
		callback := tsx.Unreparse(arguments[0])
		if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
			return []*ast.Node{}
		}
		first := 0
		callee := tsx.Unreparse(loop.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "reduce" {
			first = 1
		}
		parameters := tsx.Parameters(callback)
		identifiers := []*ast.Node{}
		for index := first; index < first+2 && index < len(parameters); index++ {
			identifiers = requestsql.BindingIdentifiers(parameters[index].Name(), identifiers)
		}
		return identifiers
	}
	var initializer *ast.Node
	if ast.IsForStatement(loop) || ast.IsForOfStatement(loop) || ast.IsForInStatement(loop) {
		initializer = loop.Initializer()
	}
	if initializer == nil {
		return dequeuedBindings(loop)
	}
	if ast.IsIdentifier(initializer) && (ast.IsForOfStatement(loop) || ast.IsForInStatement(loop)) {
		return []*ast.Node{initializer}
	}
	if !ast.IsVariableDeclarationList(initializer) {
		return []*ast.Node{}
	}
	if ast.IsForStatement(loop) && coresyntaxast.HasBitMask(initializer.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) {
		return []*ast.Node{}
	}
	identifiers := []*ast.Node{}
	for _, declaration := range initializer.AsVariableDeclarationList().Declarations.Nodes {
		identifiers = requestsql.BindingIdentifiers(declaration.Name(), identifiers)
	}
	return identifiers
}

// A `while` loop that takes its next item with `queue.shift()`, `stack.pop()`, `reader.read()` or
// `iterator.next()` gets a fresh value on each pass, like a `for...of` variable.
var dequeueMethods = map[string]bool{"shift": true, "pop": true, "read": true, "next": true}

func dequeuedBindings(loop *ast.Node) []*ast.Node {
	if !ast.IsWhileStatement(loop) && !ast.IsDoStatement(loop) {
		return []*ast.Node{}
	}
	body := loop.Statement()
	if !ast.IsBlock(body) {
		return []*ast.Node{}
	}
	identifiers := []*ast.Node{}
	for _, statement := range tsx.Statements(body) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
			call := initializer
			if initializer != nil && ast.IsAwaitExpression(initializer) {
				call = sharedmisc.UnwrapExpression(initializer.Expression())
			}
			if call != nil && ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) &&
				dequeueMethods[call.Expression().Name().Text()] {
				identifiers = requestsql.BindingIdentifiers(declaration.Name(), identifiers)
			}
		}
	}
	return identifiers
}

const maxStreamFrameDepth = 12

func IsLiteralScalar(expression *ast.Node) bool {
	return ast.IsStringLiteralLike(expression) ||
		ast.IsNumericLiteral(expression) ||
		expression.Kind == ast.KindTrueKeyword ||
		expression.Kind == ast.KindFalseKeyword ||
		expression.Kind == ast.KindNullKeyword
}

const maxCheapFallbackTextLength = 64

func IsCheapFallback(value *ast.Node) bool {
	fallback := sharedmisc.UnwrapExpression(value)
	if ast.IsStringLiteralLike(fallback) {
		return jskit.Length(fallback.Text()) <= maxCheapFallbackTextLength
	}
	return IsLiteralScalar(fallback) ||
		(ast.IsObjectLiteralExpression(fallback) && len(fallback.Properties()) == 0) ||
		(ast.IsArrayLiteralExpression(fallback) && len(fallback.Elements()) == 0)
}

const maxStringProjectionPrefixLength = 256

// A positive class of literal delimiters leaves other characters available to distinguish items.
var delimiterClassLiteral = jsre.MustCompile(`^\/\[[<>{}(),:;!?]+\]\/g$`, "")

func strippedStringReceiver(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	call := sharedmisc.UnwrapExpression(value)
	if !ast.IsCallExpression(call) || call.AsCallExpression().QuestionDotToken != nil || len(tsx.Arguments(call)) != 2 {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.AsPropertyAccessExpression().QuestionDotToken != nil ||
		callee.Name().Text() != "replace" {
		return nil
	}
	arguments := tsx.Arguments(call)
	pattern, replacement := tsx.Unreparse(arguments[0]), tsx.Unreparse(arguments[1])
	if !ast.IsRegularExpressionLiteral(pattern) ||
		!delimiterClassLiteral.Test(pattern.Text()) ||
		!ast.IsStringLiteralLike(replacement) ||
		replacement.Text() != "" {
		return nil
	}
	source := sharedmisc.UnwrapExpression(callee.Expression())
	if typeChecker.GetTypeAtLocation(source).Flags()&checker.TypeFlagsString == 0 {
		return nil
	}
	if owner, ok := collections.StandardInterface(call, typeChecker); ok && owner == "String" {
		return source
	}
	return nil
}

func boundedStringPrefixReceiver(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) ||
		callee.AsPropertyAccessExpression().QuestionDotToken != nil ||
		callee.Name().Text() != "slice" ||
		call.AsCallExpression().QuestionDotToken != nil ||
		len(tsx.Arguments(call)) != 2 {
		return nil
	}
	arguments := tsx.Arguments(call)
	start := sharedmisc.UnwrapExpression(arguments[0])
	end := sharedmisc.UnwrapExpression(arguments[1])
	if !ast.IsNumericLiteral(start) {
		return nil
	}
	if startValue, ok := jskit.ToNumber(start.Text()); !ok || startValue != 0 {
		return nil
	}
	limit := end
	if ast.IsIdentifier(end) {
		limit = sharedmisc.ConstInitializer(end, typeChecker)
	}
	if limit == nil || !ast.IsNumericLiteral(limit) {
		return nil
	}
	length, ok := jskit.ToNumber(limit.Text())
	if !ok || math.Trunc(length) != length || math.Abs(length) > 9007199254740991 || length <= 0 ||
		length > maxStringProjectionPrefixLength {
		return nil
	}
	source := strippedStringReceiver(callee.Expression(), typeChecker)
	if source != nil {
		if owner, found := collections.StandardInterface(call, typeChecker); found && owner == "String" {
			return source
		}
	}
	return nil
}

// Broader output cases admit fresh records. Stream frames can also contain literal arrays and text.
// frameDepth is nil when the TypeScript passes undefined.
func IsDirectIterationValue(value *ast.Node, loop *ast.Node, checkerAdapter *checker.Checker, frameDepth *int) bool {
	if frameDepth != nil && *frameDepth > maxStreamFrameDepth {
		return false
	}
	var nextDepth *int
	if frameDepth != nil {
		next := *frameDepth + 1
		nextDepth = &next
	}
	directFields := func(fields []*ast.Node) bool {
		hasItemField := false
		plainFields := true
		for _, field := range fields {
			if field == nil {
				plainFields = false
				break
			}
			expression := sharedmisc.UnwrapExpression(field)
			if IsLiteralScalar(expression) {
				continue
			}
			if !IsDirectIterationValue(expression, loop, checkerAdapter, nextDepth) {
				plainFields = false
				break
			}
			hasItemField = true
		}
		return plainFields && hasItemField
	}
	expression := sharedmisc.UnwrapExpression(value)
	if ast.IsConditionalExpression(expression) {
		conditional := expression.AsConditionalExpression()
		return IsDirectIterationValue(conditional.WhenTrue, loop, checkerAdapter, nextDepth) &&
			IsDirectIterationValue(conditional.WhenFalse, loop, checkerAdapter, nextDepth)
	}
	if ast.IsObjectLiteralExpression(expression) {
		properties := expression.Properties()
		names := make([]string, 0, len(properties))
		seen := map[string]bool{}
		for _, property := range properties {
			name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if !ok || name == "toJSON" || name == "__proto__" {
				return false
			}
			names = append(names, name)
		}
		for _, name := range names {
			if seen[name] {
				return false
			}
			seen[name] = true
		}
		fields := make([]*ast.Node, 0, len(properties))
		for _, property := range properties {
			switch {
			case ast.IsPropertyAssignment(property):
				fields = append(fields, property.Initializer())
			case ast.IsShorthandPropertyAssignment(property):
				fields = append(fields, property.Name())
			default:
				fields = append(fields, nil)
			}
		}
		return directFields(fields)
	}
	if frameDepth != nil {
		if ast.IsArrayLiteralExpression(expression) {
			return directFields(expression.Elements())
		}
		if ast.IsTemplateExpression(expression) {
			spans := expression.AsTemplateExpression().TemplateSpans.Nodes
			fields := make([]*ast.Node, 0, len(spans))
			for _, span := range spans {
				fields = append(fields, span.Expression())
			}
			return directFields(fields)
		}
		if ast.IsCallExpression(expression) && len(tsx.Arguments(expression)) == 1 &&
			requestsql.IsGlobalMethodCall(expression, "JSON", "stringify", checkerAdapter) {
			return IsDirectIterationValue(tsx.Arguments(expression)[0], loop, checkerAdapter, nextDepth)
		}
	}
	binding := expression
	for ast.IsPropertyAccessExpression(binding) || ast.IsElementAccessExpression(binding) {
		if _, ok := coresyntaxast.StaticMemberName(binding); !ok {
			return false
		}
		binding = sharedmisc.UnwrapExpression(binding.Expression())
	}
	if !ast.IsIdentifier(binding) {
		return false
	}
	symbol := requestsql.ValueSymbol(binding, checkerAdapter)
	if symbol == nil {
		return false
	}
	for _, item := range iterationBindings(loop) {
		if requestsql.ValueSymbol(item, checkerAdapter) == symbol {
			return true
		}
	}
	return false
}

// Some migrations receive a column as either JSON text or its decoded value.
// Only a parser of the same guarded field can stand in for that field here.
func decodesStringColumn(choice *ast.Node, typeChecker *checker.Checker) bool {
	conditional := choice.AsConditionalExpression()
	condition := sharedmisc.UnwrapExpression(conditional.Condition)
	if !ast.IsBinaryExpression(condition) ||
		condition.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return false
	}
	binary := condition.AsBinaryExpression()
	if !ast.IsTypeOfExpression(binary.Left) || !ast.IsStringLiteral(binary.Right) || binary.Right.Text() != "string" {
		return false
	}
	decoded := sharedmisc.UnwrapExpression(conditional.WhenTrue)
	if !ast.IsCallExpression(decoded) || len(tsx.Arguments(decoded)) != 1 || !ast.IsIdentifier(tsx.Unreparse(decoded.Expression())) {
		return false
	}
	decodedName := tsx.Unreparse(decoded.Expression())
	if decodedName.Text() != "parse" && decodedName.Text() != "parseJSON" {
		return false
	}
	if symbol := typeChecker.GetSymbolAtLocation(decodedName); symbol != nil {
		for _, declaration := range symbol.Declarations {
			if !ast.IsImportSpecifier(declaration) {
				return false
			}
		}
	}
	field := nodeText(sharedmisc.UnwrapExpression(conditional.WhenFalse))
	return nodeText(sharedmisc.UnwrapExpression(binary.Left.Expression())) == field &&
		nodeText(sharedmisc.UnwrapExpression(tsx.Arguments(decoded)[0])) == field
}

type EvidenceKind string

const (
	EvidenceKindOutput    EvidenceKind = "output"
	EvidenceKindContext   EvidenceKind = "context"
	EvidenceKindMigration EvidenceKind = "migration"
)

type evidencePath string

const (
	evidencePathValue     evidencePath = "value"
	evidencePathCallInput evidencePath = "call-input"
)

type iterationScope struct {
	symbols  map[*ast.Symbol]bool
	checker  *checker.Checker
	evidence EvidenceKind
	// conditionalResults is the memo of resolvesConditional, which the TypeScript keeps in a WeakMap keyed on the
	// scope.
	conditionalResults map[string]bool
}

type iterationWalk struct {
	depth              int
	allowObjectLiteral bool
	allowCall          bool
	path               evidencePath
}

var initialWalk = iterationWalk{depth: 0, allowObjectLiteral: false, allowCall: true, path: evidencePathValue}

// Nested choices walk each arm in more than one mode, so without a memo the repeated walks double
// at every level. A result depends only on the expression and the walk mode within one scope.
func resolvesConditional(scope *iterationScope, origin *ast.Node, walk iterationWalk) bool {
	key := strconv.Itoa(origin.Pos()) + ":" + strconv.Itoa(origin.End()) + ":" + strconv.Itoa(walk.depth) + ":" +
		strconv.FormatBool(walk.allowObjectLiteral) + ":" + strconv.FormatBool(walk.allowCall) + ":" + string(walk.path)
	if result, found := scope.conditionalResults[key]; found {
		return result
	}
	result := walkConditional(scope, origin, walk)
	scope.conditionalResults[key] = result
	return result
}

func walkConditional(scope *iterationScope, origin *ast.Node, walk iterationWalk) bool {
	conditional := origin.AsConditionalExpression()
	trueWalk := walk
	trueWalk.allowCall = scope.evidence == EvidenceKindMigration && decodesStringColumn(origin, scope.checker)
	trueArm := resolvesToIteration(scope, conditional.WhenTrue, trueWalk)
	falseWalk := walk
	falseWalk.allowCall = false
	falseArm := resolvesToIteration(scope, conditional.WhenFalse, falseWalk)
	if trueArm && falseArm {
		return true
	}
	// A fixed fallback in one arm leaves the value varying with the item in the other, even through a
	// helper call. That is weak evidence, like a transformed `??` fallback.
	if walk.path != evidencePathValue && scope.evidence == EvidenceKindOutput {
		return false
	}
	withCall := walk
	withCall.allowCall = true
	if IsCheapFallback(conditional.WhenFalse) {
		return resolvesToIteration(scope, conditional.WhenTrue, withCall)
	}
	return IsCheapFallback(conditional.WhenTrue) && resolvesToIteration(scope, conditional.WhenFalse, withCall)
}

func isFallbackOperator(origin *ast.Node) bool {
	if !ast.IsBinaryExpression(origin) {
		return false
	}
	operator := origin.AsBinaryExpression().OperatorToken.Kind
	return operator == ast.KindQuestionQuestionToken || operator == ast.KindBarBarToken
}

func resolvesCall(scope *iterationScope, origin *ast.Node, walk iterationWalk) bool {
	var source *ast.Node
	if walk.path == evidencePathValue {
		source = boundedStringPrefixReceiver(origin, scope.checker)
	}
	if source != nil {
		sourceWalk := initialWalk
		sourceWalk.depth = walk.depth
		sourceWalk.allowCall = false
		if resolvesToIteration(scope, source, sourceWalk) {
			return true
		}
	}
	// Keep direct argument evidence. A varying receiver or a fallback argument can still yield a shared result.
	argumentWalk := walk
	argumentWalk.allowObjectLiteral = false
	argumentWalk.allowCall = true
	argumentWalk.path = evidencePathCallInput
	if !walk.allowCall {
		return false
	}
	for _, argument := range tsx.Arguments(origin) {
		if resolvesToIteration(scope, argument, argumentWalk) {
			return true
		}
	}
	return false
}

func resolvesObjectLiteral(scope *iterationScope, origin *ast.Node, walk iterationWalk) bool {
	properties := origin.Properties()
	names := []string{}
	for _, property := range properties {
		if ast.IsSpreadAssignment(property) {
			continue
		}
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok {
			return false
		}
		names = append(names, name)
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			return false
		}
		seen[name] = true
	}
	lastSpread := -1
	for index, property := range properties {
		if ast.IsSpreadAssignment(property) {
			lastSpread = index
		}
	}
	for index, property := range properties {
		if ast.IsSpreadAssignment(property) {
			if resolvesToIteration(scope, property.Expression(), walk) {
				return true
			}
			continue
		}
		// A later spread can overwrite this property with a value that does not vary.
		if index < lastSpread {
			continue
		}
		if ast.IsPropertyAssignment(property) {
			if resolvesToIteration(scope, property.Initializer(), walk) {
				return true
			}
			continue
		}
		if ast.IsShorthandPropertyAssignment(property) && resolvesToIteration(scope, property.Name(), walk) {
			return true
		}
	}
	return false
}

func resolvesIdentifier(scope *iterationScope, origin *ast.Node, walk iterationWalk) bool {
	symbol := requestsql.ValueSymbol(origin, scope.checker)
	if scope.symbols[symbol] {
		return true
	}
	isDestructured := symbol != nil && symbol.ValueDeclaration != nil && ast.IsBindingElement(symbol.ValueDeclaration)
	var source *ast.Node
	if walk.depth < requestsql.MAX_SOURCE_DEPTH {
		source = requestsql.ConstSource(origin, scope.checker)
	}
	if source == nil || (isDestructured && ast.IsConditionalExpression(source)) {
		return false
	}
	sourceWalk := walk
	sourceWalk.depth = walk.depth + 1
	sourceWalk.allowObjectLiteral = walk.allowObjectLiteral && !isDestructured
	return resolvesToIteration(scope, source, sourceWalk)
}

func resolvesToIteration(scope *iterationScope, expression *ast.Node, walk iterationWalk) bool {
	origin := sharedmisc.UnwrapExpression(expression)
	nested := walk
	nested.allowObjectLiteral = false
	if ast.IsConditionalExpression(origin) {
		return resolvesConditional(scope, origin, walk)
	}
	if isFallbackOperator(origin) {
		// A transformed fallback is weak evidence. It may lower priority for a
		// row-local update, but cannot justify dropping the finding.
		binary := origin.AsBinaryExpression()
		if !(walk.path == evidencePathValue || scope.evidence != EvidenceKindOutput) || !IsCheapFallback(binary.Right) {
			return false
		}
		leftWalk := initialWalk
		leftWalk.depth = walk.depth
		leftWalk.allowCall = false
		return resolvesToIteration(scope, binary.Left, leftWalk)
	}
	if ast.IsAwaitExpression(origin) {
		return resolvesToIteration(scope, origin.Expression(), walk)
	}
	if ast.IsTemplateExpression(origin) {
		for _, span := range origin.AsTemplateExpression().TemplateSpans.Nodes {
			if resolvesToIteration(scope, span.Expression(), nested) {
				return true
			}
		}
		return false
	}
	if ast.IsPropertyAccessExpression(origin) {
		return resolvesToIteration(scope, origin.Expression(), nested)
	}
	if ast.IsElementAccessExpression(origin) {
		return resolvesToIteration(scope, origin.Expression(), nested) ||
			resolvesToIteration(scope, origin.AsElementAccessExpression().ArgumentExpression, nested)
	}
	if ast.IsCallExpression(origin) {
		return resolvesCall(scope, origin, walk)
	}
	if walk.allowObjectLiteral && ast.IsObjectLiteralExpression(origin) {
		return resolvesObjectLiteral(scope, origin, walk)
	}
	return ast.IsIdentifier(origin) && resolvesIdentifier(scope, origin, walk)
}

// DependsOnIteration: evidence defaults to EvidenceKindOutput in the TypeScript.
func DependsOnIteration(value *ast.Node, serialize *ast.Node, loop *ast.Node, checkerAdapter *checker.Checker, evidence EvidenceKind) bool {
	if evidence == "" {
		evidence = EvidenceKindOutput
	}
	symbols := map[*ast.Symbol]bool{}
	for _, name := range iterationBindings(loop) {
		if symbol := checkerAdapter.GetSymbolAtLocation(name); symbol != nil {
			symbols[symbol] = true
		}
	}
	if len(symbols) == 0 {
		return false
	}
	scope := &iterationScope{symbols: symbols, checker: checkerAdapter, evidence: evidence, conditionalResults: map[string]bool{}}
	objectWalk := initialWalk
	objectWalk.allowObjectLiteral = true
	noCallWalk := objectWalk
	noCallWalk.allowCall = false

	// Whole-object output can depend on any field. A selected member cannot inherit proof from siblings.
	selected := requestsql.FreshSelectedProperty(value, serialize, checkerAdapter)
	if selected != nil && resolvesToIteration(scope, selected, objectWalk) {
		return true
	}
	binding := sharedmisc.UnwrapExpression(value)
	if ast.IsIdentifier(binding) {
		var declaration *ast.Node
		if symbol := requestsql.ValueSymbol(binding, checkerAdapter); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		var initializer *ast.Node
		if declaration != nil && ast.IsVariableDeclaration(declaration) {
			initializer = requestsql.ConstSource(binding, checkerAdapter)
		}
		// Resolve this one local choice before walking aliases in each arm. Nested choices do not reset the limit.
		if initializer != nil && ast.IsConditionalExpression(initializer) {
			return resolvesToIteration(scope, initializer, objectWalk)
		}
	}
	if resolvesToIteration(scope, value, objectWalk) {
		return true
	}
	if !ast.IsIdentifier(binding) {
		return false
	}
	alternatives := requestsql.ConditionalAssignments(binding, loop, checkerAdapter)
	if len(alternatives) == 0 {
		return false
	}
	for _, branch := range alternatives {
		if !resolvesToIteration(scope, branch, noCallWalk) {
			return false
		}
	}
	return true
}
