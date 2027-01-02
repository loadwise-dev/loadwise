package collectionsdatastores

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// sortEndpoint is the SortEndpoint interface: the one element a sorted array is read for: `sorted[0]`, `.at(0)` or
// `.at(-1)`. value is an ElementAccessExpression or CallExpression.
type sortEndpoint struct {
	value *ast.Node
	last  bool
}

// comparisonDirectionResult is the ComparisonDirection interface, renamed because the function comparisonDirection
// takes the name: a comparator of two plain parameters that returns
// `first - second` (ascending) or `second - first`. callback is a FunctionExpression or ArrowFunction.
type comparisonDirectionResult struct {
	ascending bool
	callback  *ast.Node
}

func observedValue(node *ast.Node) bool {
	value := sharedmisc.OutermostExpression(node)
	use := tsx.Parent(value)
	if ast.IsReturnStatement(use) {
		return expressionOf(use) == value
	}
	if ast.IsArrowFunction(use) {
		return tsx.Unreparse(use.Body()) == value
	}
	if ast.IsVariableDeclaration(use) || ast.IsPropertyAssignment(use) {
		return tsx.Unreparse(use.Initializer()) == value
	}
	if ast.IsCallExpression(use) {
		for _, argument := range astkit.Arguments(use) {
			if argument == value {
				return true
			}
		}
		return false
	}
	if ast.IsBinaryExpression(use) {
		binary := use.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindEqualsToken {
			return tsx.Unreparse(binary.Right) == value
		}
		if binary.OperatorToken.Kind == ast.KindCommaToken && tsx.Unreparse(binary.Left) == value {
			return false
		}
		return !ast.IsAssignmentOperator(binary.OperatorToken.Kind) && observedValue(use)
	}
	return false
}

func usedEndpoint(call *ast.Node) *sortEndpoint {
	sorted := sharedmisc.OutermostExpression(call)
	access := tsx.Parent(sorted)
	if !ast.IsElementAccessExpression(access) && !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	if expressionOf(access) != sorted || ast.IsOptionalChain(access) {
		return nil
	}
	if ast.IsElementAccessExpression(access) {
		argument := tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)
		if ast.IsNumericLiteral(argument) && jskit.NumberOrNaN(argument.Text()) == 0 && observedValue(access) {
			return &sortEndpoint{value: access, last: false}
		}
	}
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "at" {
		return nil
	}
	lookup := tsx.Parent(access)
	if !ast.IsCallExpression(lookup) ||
		expressionOf(lookup) != access ||
		ast.IsOptionalChain(lookup) ||
		len(astkit.Arguments(lookup)) != 1 ||
		!observedValue(lookup) {
		return nil
	}
	index := skipOuterExpressions(astkit.Arguments(lookup)[0])
	if ast.IsNumericLiteral(index) && jskit.NumberOrNaN(index.Text()) == 0 {
		return &sortEndpoint{value: lookup, last: false}
	}
	if ast.IsPrefixUnaryExpression(index) {
		prefix := index.AsPrefixUnaryExpression()
		operand := tsx.Unreparse(prefix.Operand)
		if prefix.Operator == ast.KindMinusToken && ast.IsNumericLiteral(operand) && jskit.NumberOrNaN(operand.Text()) == 1 {
			return &sortEndpoint{value: lookup, last: true}
		}
	}
	return nil
}

func comparisonDirection(compare *ast.Node) *comparisonDirectionResult {
	callback := skipOuterExpressions(compare)
	if !ast.IsFunctionExpression(callback) && !ast.IsArrowFunction(callback) {
		return nil
	}
	parameters := tsx.Parameters(callback)
	if callback.BodyData().AsteriskToken != nil ||
		ast.GetCombinedModifierFlags(callback)&ast.ModifierFlagsAsync != 0 ||
		len(parameters) != 2 {
		return nil
	}
	for _, parameter := range parameters {
		if !ast.IsIdentifier(parameter.Name()) || parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return nil
		}
	}
	body := callback.Body()
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
			return nil
		}
		body = expressionOf(statements[0])
		if body == nil {
			return nil
		}
	}
	result := skipOuterExpressions(body)
	if !ast.IsBinaryExpression(result) || result.AsBinaryExpression().OperatorToken.Kind != ast.KindMinusToken {
		return nil
	}
	left := skipOuterExpressions(result.AsBinaryExpression().Left)
	right := skipOuterExpressions(result.AsBinaryExpression().Right)
	if !ast.IsIdentifier(left) || !ast.IsIdentifier(right) || left.Text() == right.Text() {
		return nil
	}
	first, second := parameters[0], parameters[1]
	if !ast.IsIdentifier(first.Name()) || !ast.IsIdentifier(second.Name()) {
		return nil
	}
	if left.Text() == first.Name().Text() && right.Text() == second.Name().Text() {
		return &comparisonDirectionResult{ascending: true, callback: callback}
	}
	if left.Text() == second.Name().Text() && right.Text() == first.Name().Text() {
		return &comparisonDirectionResult{ascending: false, callback: callback}
	}
	return nil
}

func privateCopySource(receiver *ast.Node, context *rule.Context) *ast.Node {
	if ast.IsArrayLiteralExpression(receiver) {
		elements := receiver.Elements()
		if len(elements) == 1 && ast.IsSpreadElement(elements[0]) {
			return skipOuterExpressions(elements[0].Expression())
		}
	}
	if ast.IsCallExpression(receiver) && len(astkit.Arguments(receiver)) == 1 && isStandardArrayFrom(receiver, context) {
		return skipOuterExpressions(astkit.Arguments(receiver)[0])
	}
	if ast.IsCallExpression(receiver) && !ast.IsOptionalChain(receiver) && len(astkit.Arguments(receiver)) == 0 {
		callee := expressionOf(receiver)
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "slice" &&
			collections.IsStandardArrayCall(receiver, context.Checker) {
			return skipOuterExpressions(callee.Expression())
		}
	}
	return nil
}

// True when the call is Array.from of the default library, not a member of a local Array.
func isStandardArrayFrom(call *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	callee := expressionOf(call)
	if !ast.IsPropertyAccessExpression(callee) ||
		callee.Name().Text() != "from" ||
		!ast.IsIdentifier(expressionOf(callee)) ||
		expressionOf(callee).Text() != "Array" {
		return false
	}
	if name, _ := collections.StandardInterface(call, typeChecker); name != "ArrayConstructor" {
		return false
	}
	var constructor *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(expressionOf(callee)); symbol != nil {
		constructor = symbol.ValueDeclaration
	}
	return constructor != nil && reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(constructor))
}

func isNumberType(typ *checker.Type, allowMissing bool) bool {
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if !isNumberType(member, allowMissing) {
				return false
			}
		}
		return true
	}
	return typ.Flags()&checker.TypeFlagsNumberLike != 0 || (allowMissing && typ.Flags()&checker.TypeFlagsUndefined != 0)
}

// The reliability analyzer runs this check; it shares the array and number type proofs above.
func CheckDefaultNumericSort(call *ast.Node, context *rule.Context) {
	typeChecker := context.Checker
	method := expressionOf(call)
	arguments := astkit.Arguments(call)
	if len(arguments) > 1 {
		return
	}
	if len(arguments) == 1 {
		comparator := sharedmisc.UnwrapExpression(arguments[0])
		if comparator.Kind != ast.KindVoidExpression && !coresyntaxast.IsUnshadowedGlobal(comparator, "undefined", typeChecker) {
			return
		}
	}
	var reportAt *ast.Node
	switch method.Kind {
	case ast.KindPropertyAccessExpression:
		reportAt = method.Name()
	case ast.KindElementAccessExpression:
		reportAt = method.AsElementAccessExpression().ArgumentExpression
	default:
		return
	}
	if !collections.IsStandardArrayCall(call, typeChecker) {
		return
	}
	receiverType := typeChecker.GetTypeAtLocation(expressionOf(method))
	receiver := receiverType
	if ast.IsOptionalChain(method) {
		receiver = typeChecker.GetNonNullableType(receiverType)
	}
	arrays := []*checker.Type{receiver}
	if receiver.IsUnion() {
		arrays = receiver.Types()
	}
	if len(arrays) == 0 {
		return
	}
	for _, array := range arrays {
		if !typeChecker.IsArrayType(array) {
			return
		}
		typeArguments := typeChecker.GetTypeArguments(array)
		if len(typeArguments) == 0 || !isNumberType(typeArguments[0], false) {
			return
		}
	}

	context.Report(
		reportAt,
		"numeric-array-default-sort",
		"Without a comparator, this array sorts numbers as strings, so 10 sorts before 2.",
		"Confirm whether lexicographic order is intentional before choosing a numeric comparator and a policy for NaN.",
		nil,
	)
}

func CheckSortExtreme(call *ast.Node, context *rule.Context) {
	typeChecker := context.Checker
	method := expressionOf(call)
	if !ast.IsPropertyAccessExpression(method) ||
		ast.IsOptionalChain(call) ||
		len(astkit.Arguments(call)) != 1 ||
		(method.Name().Text() != "toSorted" && method.Name().Text() != "sort") {
		return
	}
	endpoint := usedEndpoint(call)
	if endpoint == nil {
		return
	}
	order := comparisonDirection(astkit.Arguments(call)[0])
	if order == nil {
		return
	}
	receiver := skipOuterExpressions(method.Expression())
	var input *ast.Node
	if method.Name().Text() == "toSorted" {
		input = receiver
	} else {
		input = privateCopySource(receiver, context)
	}
	if input == nil || !ast.IsIdentifier(input) {
		return
	}
	array := typeChecker.GetTypeAtLocation(input).Symbol()
	if array == nil || (array.Name != "Array" && array.Name != "ReadonlyArray") {
		return
	}
	declaredInDefaultLibrary := false
	for _, declaration := range array.Declarations {
		if reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			declaredInDefaultLibrary = true
			break
		}
	}
	if !declaredInDefaultLibrary {
		return
	}
	if !collections.IsStandardArrayCall(call, typeChecker) ||
		(ast.IsCallExpression(endpoint.value) && !collections.IsStandardArrayCall(endpoint.value, typeChecker)) ||
		!isNumberType(typeChecker.GetTypeAtLocation(endpoint.value), true) {
		return
	}
	for _, parameter := range tsx.Parameters(order.callback) {
		if !isNumberType(typeChecker.GetTypeAtLocation(parameter.Name()), false) {
			return
		}
	}
	extreme := "minimum"
	if order.ascending == endpoint.last {
		extreme = "maximum"
	}
	runtime := sharedmisc.ClassifyExecutionContextOf(context, context.File, nil).Runtime
	reason := ""
	if runtime == sharedmisc.RuntimeBrowser {
		reason = "Runs in a browser UI module where the array is typically small."
	}
	context.Report(
		method.Name(),
		"numeric-sort-for-extreme",
		"Sorting the whole array to read one end costs O(n log n). For dense numbers without NaN, track a running "+extreme+" in one pass; empty input must still yield undefined and signed-zero ties must keep the element the sort picked.",
		reason,
		rule.NewObject().Set("verifiedArraySource", input.Text()),
	)
}
