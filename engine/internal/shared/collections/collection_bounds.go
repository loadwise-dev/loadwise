// Port of lib/performance/collections/collection-bounds.ts.
package collections

import (
	"math"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Infinity is the TS `Infinity` bound: no proven limit.
const infinity = math.MaxInt

// Never mutated after initialisation.
var metadataReaders = jskit.NewSet("getAllAndOverride", "getAllAndMerge")
var reflectorSuffix = jsre.MustCompile(`reflector$`, "i")

func HasSmallReadonlyTuple(typeNode *ast.Node) bool {
	if typeNode == nil ||
		typeNode.Kind != ast.KindTypeOperator ||
		typeNode.AsTypeOperatorNode().Operator != ast.KindReadonlyKeyword ||
		typeNode.AsTypeOperatorNode().Type.Kind != ast.KindTupleType {
		return false
	}
	elements := typeNode.AsTypeOperatorNode().Type.AsTupleTypeNode().Elements.Nodes
	if len(elements) > SmallLiteralLimit {
		return false
	}
	for _, element := range elements {
		if element.Kind == ast.KindRestType ||
			(element.Kind == ast.KindNamedTupleMember && element.AsNamedTupleMember().DotDotDotToken != nil) {
			return false
		}
	}
	return true
}

// Only follow expressions with a proven output bound. A depth cap also stops circular initializers. The TS defaults
// are depth = 0 and allowAliases = false; Infinity is math.MaxInt (the type of model.BoundFunction is int).
func ArraySizeBound(expression *ast.Node, typeChecker *checker.Checker, depth int, allowAliases bool) int {
	if expression == nil || depth >= MaxBoundDepth {
		return infinity
	}
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	bound := model.BoundFunction(func(child *ast.Node) int {
		return ArraySizeBound(child, typeChecker, depth+1, allowAliases)
	})
	if value.Kind == ast.KindArrayLiteralExpression {
		elements := value.AsArrayLiteralExpression().Elements.Nodes
		if len(elements) > SmallLiteralLimit {
			return infinity
		}
		size := 0
		for _, element := range elements {
			if element.Kind == ast.KindSpreadElement {
				size = addBounds(size, bound(element.Expression()))
			} else {
				size = addBounds(size, 1)
			}
		}
		return size
	}
	if value.Kind == ast.KindConditionalExpression {
		conditional := value.AsConditionalExpression()
		return max(bound(conditional.WhenTrue), bound(conditional.WhenFalse))
	}
	if value.Kind == ast.KindIdentifier {
		return constantArrayBound(value, typeChecker, bound, allowAliases)
	}
	if value.Kind == ast.KindBinaryExpression && FallbackOperators.Has(value.AsBinaryExpression().OperatorToken.Kind) {
		binary := value.AsBinaryExpression()
		return max(bound(binary.Left), bound(binary.Right))
	}
	if value.Kind == ast.KindElementAccessExpression || value.Kind == ast.KindPropertyAccessExpression {
		return constantTableEntryBound(value, typeChecker, bound)
	}
	if !coresyntaxast.IsMemberCall(value) {
		return infinity
	}
	return methodCallSizeBound(value, typeChecker, bound)
}

// addBounds is `left + right` over bounds: Infinity absorbs any size.
func addBounds(left int, right int) int {
	if left == infinity || right == infinity {
		return infinity
	}
	return left + right
}

// Use the same proof for literal tables, named tables, enums and declared shapes.
func EnumeratedArgument(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if call.Kind != ast.KindCallExpression || len(tsx.Arguments(call)) != 1 || ast.IsOptionalChain(call) {
		return nil
	}
	callee := call.Expression()
	if callee.Kind != ast.KindPropertyAccessExpression {
		return nil
	}
	if name := callee.Name().Text(); name != "entries" && name != "keys" && name != "values" {
		return nil
	}
	receiver := callee.Expression()
	if receiver.Kind != ast.KindIdentifier || receiver.Text() != "Object" {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	scope := ast.GetSourceFileOfNode(call).AsNode()
	if declaration == nil || !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
		return nil
	}
	if name, ok := StandardInterface(call, typeChecker); !ok || name != "ObjectConstructor" {
		return nil
	}
	if MayChangeBefore(symbol, scope, call.Pos(), typeChecker) ||
		WrittenBindings(scope, typeChecker).Aliases.Has(receiver.Text()) {
		return nil
	}
	return tsx.Arguments(call)[0]
}

// sliceIndex returns ok false for undefined.
func sliceIndex(argument *ast.Node, typeChecker *checker.Checker) (index int, ok bool) {
	if argument == nil {
		return 0, false
	}
	raw := ast.SkipOuterExpressions(argument, ast.OEKAll)
	value := raw
	if raw.Kind == ast.KindIdentifier {
		value = sharedmisc.ConstInitializer(raw, typeChecker)
	}
	if value == nil {
		return 0, false
	}
	negative := value.Kind == ast.KindPrefixUnaryExpression && value.AsPrefixUnaryExpression().Operator == ast.KindMinusToken
	literal := value
	if negative {
		literal = ast.SkipOuterExpressions(value.AsPrefixUnaryExpression().Operand, ast.OEKAll)
	}
	if literal.Kind != ast.KindNumericLiteral {
		return 0, false
	}
	number, parsed := jskit.ToNumber(strings.ReplaceAll(literal.Text(), "_", ""))
	if !parsed || !isSafeInteger(number) {
		return 0, false
	}
	index = int(number)
	if negative {
		return -index, true
	}
	return index, true
}

// isSafeInteger is Number.isSafeInteger.
func isSafeInteger(number float64) bool {
	const maxSafeInteger = 1<<53 - 1
	return number == math.Trunc(number) && math.Abs(number) <= maxSafeInteger
}

// A negative start limits the suffix. A nonnegative end caps the prefix. Two
// indices measured from the same end also bound the window by their difference.
func sliceSizeBound(call model.MethodCall, typeChecker *checker.Checker) int {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return infinity
	}
	for _, argument := range arguments {
		if argument.Kind == ast.KindSpreadElement {
			return infinity
		}
	}
	start, hasStart := sliceIndex(arguments[0], typeChecker)
	var endArgument *ast.Node
	if len(arguments) > 1 {
		endArgument = arguments[1]
	}
	end, hasEnd := sliceIndex(endArgument, typeChecker)
	suffix := hasStart && start < 0
	limit := infinity
	if suffix {
		limit = -start
	}
	if hasEnd && end >= 0 {
		limit = min(limit, end)
	}
	if hasStart && hasEnd && suffix == (end < 0) {
		limit = max(0, end-start)
	}
	if limit > SmallLiteralLimit || !IsStandardArrayCall(call, typeChecker) {
		return infinity
	}
	var method *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(call.Expression().Name()); symbol != nil {
		method = symbol.ValueDeclaration
	}
	if method != nil && !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(method)) {
		return infinity
	}
	return limit
}

func methodCallSizeBound(value model.MethodCall, typeChecker *checker.Checker, bound model.BoundFunction) int {
	if value.Expression().Expression().Kind == ast.KindThisKeyword && len(tsx.Arguments(value)) == 0 {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(value.Expression().Name()); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration != nil &&
			declaration.Kind == ast.KindMethodDeclaration &&
			ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(value) &&
			hasModifierKind(declaration, ast.KindPrivateKeyword) &&
			!hasModifierKind(declaration, ast.KindDecorator) &&
			len(tsx.Parameters(declaration)) == 0 &&
			declaration.Body() != nil &&
			len(declaration.Body().Statements()) == 1 {
			statement := declaration.Body().Statements()[0]
			if statement.Kind == ast.KindReturnStatement {
				return bound(statement.Expression())
			}
		}
		return infinity
	}
	if isDecoratorMetadataRead(value) {
		return SmallLiteralLimit
	}
	method := value.Expression().Name().Text()
	argument := EnumeratedArgument(value, typeChecker)
	if argument != nil {
		table := constantObjectLiteral(argument, typeChecker, ConstantTableLimit)
		if table != nil && !hasSpreadAssignment(table) {
			return min(len(table.AsObjectLiteralExpression().Properties.Nodes), SmallLiteralLimit)
		}
		identifier := ast.SkipOuterExpressions(argument, ast.OEKAll)
		if identifier.Kind != ast.KindIdentifier {
			return infinity
		}
		symbol := typeChecker.GetSymbolAtLocation(identifier)
		if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
			symbol = typeChecker.GetAliasedSymbol(symbol)
		}
		if symbol != nil && symbol.Flags&ast.SymbolFlagsEnum != 0 {
			return enumMemberCount(symbol)
		}
	}
	if method == "slice" {
		return sliceSizeBound(value, typeChecker)
	}
	if method == "map" || method == "filter" {
		limit := bound(value.Expression().Expression())
		if limit <= SmallLiteralLimit && IsStandardArrayCall(value, typeChecker) {
			return limit
		}
	}
	return infinity
}

// hasModifierKind is `node.modifiers?.some((modifier) => modifier.kind === kind)`.
func hasModifierKind(node *ast.Node, kind ast.Kind) bool {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == kind {
			return true
		}
	}
	return false
}

// hasSpreadAssignment is `table.properties.some(ts.isSpreadAssignment)`.
func hasSpreadAssignment(table *ast.Node) bool {
	for _, property := range table.AsObjectLiteralExpression().Properties.Nodes {
		if property.Kind == ast.KindSpreadAssignment {
			return true
		}
	}
	return false
}

func IsLiteralList(list *ast.Node, limit int) bool {
	elements := list.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) > limit {
		return false
	}
	for _, element := range elements {
		if !ast.IsStringLiteralLike(element) &&
			!ast.IsNumericLiteral(element) &&
			element.Kind != ast.KindTrueKeyword &&
			element.Kind != ast.KindFalseKeyword {
			return false
		}
	}
	return true
}

func constantArrayBound(identifier *ast.Node, typeChecker *checker.Checker, bound model.BoundFunction, allowAliases bool) int {
	var valueDeclaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(identifier); symbol != nil {
		valueDeclaration = symbol.ValueDeclaration
	}
	declaredType := DeclaredTypeNode(valueDeclaration)
	if HasSmallReadonlyTuple(declaredType) {
		return len(declaredType.AsTypeOperatorNode().Type.AsTupleTypeNode().Elements.Nodes)
	}
	constant := UnchangedConstant(identifier, typeChecker)
	if constant == nil {
		return infinity
	}
	binding, scope, imported := constant.Binding, constant.Scope, constant.Imported
	initializer := ast.SkipOuterExpressions(binding.Initializer(), ast.OEKAll)
	limit := bound(binding.Initializer())
	if limit > SmallLiteralLimit &&
		isModuleLevel(binding) &&
		initializer.Kind == ast.KindArrayLiteralExpression &&
		IsLiteralList(initializer, listLimit(imported)) {
		limit = SmallLiteralLimit
	}
	if limit > SmallLiteralLimit {
		return infinity
	}
	if !allowAliases && WrittenBindings(scope, typeChecker).Aliases.Has(identifier.Text()) {
		return infinity
	}
	return limit
}

// listLimit is `imported ? constantTableLimit : constantListLimit`.
func listLimit(imported bool) int {
	if imported {
		return ConstantTableLimit
	}
	return ConstantListLimit
}

// constantObjectLiteral takes the TS default maxProperties = Infinity as math.MaxInt; it returns an
// ObjectLiteralExpression node or nil.
func constantObjectLiteral(expression *ast.Node, typeChecker *checker.Checker, maxProperties int) *ast.Node {
	identifier := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if identifier.Kind != ast.KindIdentifier {
		return nil
	}
	constant := UnchangedConstant(identifier, typeChecker)
	if constant == nil {
		return nil
	}
	initializer := ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
	if initializer.Kind == ast.KindObjectLiteralExpression && len(initializer.AsObjectLiteralExpression().Properties.Nodes) <= maxProperties {
		return initializer
	}
	return nil
}

// Reading one entry from a hand-written lookup table (TABLE[key]) yields one of its literal lists.
func constantTableEntryBound(access *ast.Node, typeChecker *checker.Checker, bound model.BoundFunction) int {
	table := constantObjectLiteral(access.Expression(), typeChecker, infinity)
	if table == nil {
		return infinity
	}
	largest := 0
	for _, property := range table.AsObjectLiteralExpression().Properties.Nodes {
		if property.Kind != ast.KindPropertyAssignment {
			return infinity
		}
		largest = max(largest, bound(property.Initializer()))
	}
	return largest
}

// Reading framework decorator metadata (@Roles(...), @SetMetadata) returns what a developer wrote
// on the handler.
func isDecoratorMetadataRead(call model.MethodCall) bool {
	callee := call.Expression()
	if metadataReaders.Has(callee.Name().Text()) {
		return true
	}
	if callee.Name().Text() != "get" {
		return false
	}
	receiver := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	receiverName := ""
	hasReceiverName := false
	if receiver.Kind == ast.KindPropertyAccessExpression {
		receiverName, hasReceiverName = receiver.Name().Text(), true
	} else if receiver.Kind == ast.KindIdentifier || ast.IsStringLiteralLike(receiver) {
		receiverName, hasReceiverName = receiver.Text(), true
	}
	return hasReceiverName && reflectorSuffix.Test(receiverName)
}

func isShortLiteralList(list *ast.Node) bool {
	elements := list.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) <= SmallLiteralLimit {
		for _, element := range elements {
			if element.Kind == ast.KindSpreadElement {
				return false
			}
		}
		return true
	}
	if len(elements) > ConstantListLimit {
		return false
	}
	for _, element := range elements {
		if !ast.IsStringLiteralLike(element) && !ast.IsNumericLiteral(element) {
			return false
		}
	}
	return true
}

func enumMemberCount(enumSymbol *ast.Symbol) int {
	// A merged namespace can add enumerable properties outside the enum declarations.
	declarations := enumSymbol.Declarations
	for _, declaration := range declarations {
		if declaration.Kind != ast.KindEnumDeclaration {
			return infinity
		}
	}
	var members []*ast.Node
	for _, declaration := range declarations {
		members = append(members, declaration.Members()...)
	}
	if len(members) == 0 {
		return infinity
	}
	allStrings := true
	for _, member := range members {
		initializer := member.Initializer()
		if initializer == nil || !ast.IsStringLiteralLike(initializer) {
			allStrings = false
			break
		}
	}
	// A numeric enum also exposes reverse-mapped names.
	count := len(members) * 2
	if allStrings {
		count = len(members)
	}
	// Enum values are literal constants, so they share the constant-list allowance.
	if count <= ConstantListLimit {
		return min(count, SmallLiteralLimit)
	}
	return count
}

func IterationInput(owner model.RepeatOwner) *ast.Node {
	if owner.Kind == ast.KindForOfStatement {
		return owner.AsForInOrOfStatement().Expression
	}
	if !ast.IsFunctionLike(owner) {
		return nil
	}
	parent := tsx.Parent(sharedmisc.OutermostExpression(owner))
	if (parent.Kind == ast.KindCallExpression || parent.Kind == ast.KindNewExpression) && IsAccessExpression(parent.Expression()) {
		return parent.Expression().Expression()
	}
	return nil
}

func propertyReceiverOwner(call model.MethodCall, receiver *ast.Node, typeChecker *checker.Checker) model.RepeatOwner {
	// Only a pure, direct predicate over a declared data property. A getter or another
	// expression in the callback can change which array subsequent iterations observe.
	callParent := tsx.Parent(call)
	if receiver.Kind != ast.KindPropertyAccessExpression ||
		receiver.Expression().Kind != ast.KindIdentifier ||
		callParent.Kind != ast.KindArrowFunction ||
		tsx.Unreparse(callParent.Body()) != call ||
		len(tsx.Parameters(callParent)) != 1 {
		return nil
	}
	callback := callParent
	item := tsx.Parameters(callback)[0].Name()
	var binding *ast.Symbol
	if item.Kind == ast.KindIdentifier {
		binding = typeChecker.GetSymbolAtLocation(item)
	}
	arguments := tsx.Arguments(call)
	if binding == nil ||
		len(arguments) == 0 ||
		tsx.Unreparse(arguments[0]).Kind != ast.KindIdentifier ||
		binding != typeChecker.GetSymbolAtLocation(tsx.Unreparse(arguments[0])) ||
		ExternalBinding(receiver.Expression(), callback, typeChecker) == nil {
		return nil
	}
	var declarations []*ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(receiver.Name()); symbol != nil {
		declarations = symbol.Declarations
	}
	if len(declarations) == 0 {
		return nil
	}
	for _, property := range declarations {
		if property.Kind != ast.KindPropertySignature || HasSmallReadonlyTuple(tsx.DeclaredType(property)) {
			return nil
		}
	}
	iteration := FindRepeatOwner(call, typeChecker)
	if iteration == callback &&
		IsStandardArrayCall(call, typeChecker) &&
		ArraySizeBound(IterationInput(iteration), typeChecker, 0, false) > SmallLiteralLimit {
		return iteration
	}
	return nil
}

func IsDotSplitCall(expr *ast.Node) bool {
	if expr.Kind != ast.KindCallExpression ||
		expr.Expression().Kind != ast.KindPropertyAccessExpression ||
		expr.Expression().Name().Text() != "split" {
		return false
	}
	arguments := tsx.Arguments(expr)
	return len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == "."
}

func ReusableArrayOwner(call model.MethodCall, typeChecker *checker.Checker) model.RepeatOwner {
	receiver := ast.SkipOuterExpressions(call.Expression().Expression(), ast.OEKAll)
	if receiver.Kind != ast.KindIdentifier {
		return propertyReceiverOwner(call, receiver, typeChecker)
	}
	owner := FindRepeatOwner(call, typeChecker)
	if owner == nil {
		return nil
	}
	symbol := ExternalBinding(receiver, owner, typeChecker)
	if symbol == nil {
		return nil
	}
	binding := symbol.ValueDeclaration
	if binding == nil {
		return nil
	}
	if binding.Kind == ast.KindVariableDeclaration && binding.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	// A lookup over a short literal or dotted path split already has a cheap default representation.
	// Exporting it or using it in a fixture tuple alone is no evidence it grew.
	var initial *ast.Node
	if binding.Kind == ast.KindVariableDeclaration && binding.Initializer() != nil {
		initial = ast.SkipOuterExpressions(binding.Initializer(), ast.OEKAll)
	}
	if initial != nil && ((initial.Kind == ast.KindArrayLiteralExpression && isShortLiteralList(initial)) || IsDotSplitCall(initial)) {
		scope := tsx.FindAncestor(binding, func(node *ast.Node) bool {
			return ast.IsFunctionLike(node) || node.Kind == ast.KindSourceFile
		})
		if scope != nil && !MayChange(symbol, scope, typeChecker) {
			return nil
		}
	}
	if ArraySizeBound(receiver, typeChecker, 0, false) <= SmallLiteralLimit {
		return nil
	}
	repeat := owner
	for ArraySizeBound(IterationInput(repeat), typeChecker, 0, false) <= SmallLiteralLimit {
		outer := FindRepeatOwner(repeat, typeChecker)
		if outer == nil || ExternalBinding(receiver, outer, typeChecker) == nil {
			return nil
		}
		repeat = outer
	}
	if IsStandardArrayCall(call, typeChecker) && !MayChange(symbol, repeat, typeChecker) {
		return owner
	}
	return nil
}
