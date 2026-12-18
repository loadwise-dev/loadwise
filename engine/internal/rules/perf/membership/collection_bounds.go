package membership

import (
	"math"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var metadataReaders = map[string]bool{"getAllAndOverride": true, "getAllAndMerge": true}

// hasSmallReadonlyTuple is hasSmallReadonlyTuple.
func hasSmallReadonlyTuple(typeNode *ast.Node) bool {
	if typeNode == nil || typeNode.Kind != ast.KindTypeOperator || typeNode.AsTypeOperatorNode().Operator != ast.KindReadonlyKeyword {
		return false
	}
	tuple := typeNode.AsTypeOperatorNode().Type
	if tuple.Kind != ast.KindTupleType {
		return false
	}
	elements := tuple.AsTupleTypeNode().Elements.Nodes
	if len(elements) > smallLiteralLimit {
		return false
	}
	for _, element := range elements {
		if element.Kind == ast.KindRestType || (element.Kind == ast.KindNamedTupleMember && element.AsNamedTupleMember().DotDotDotToken != nil) {
			return false
		}
	}
	return true
}

// arraySizeBound is arraySizeBound. Only expressions with a proven output bound are
// followed; a depth cap also stops circular initializers.
func arraySizeBound(context *rule.Context, expression *ast.Node, depth int, allowAliases bool) float64 {
	if expression == nil || depth >= maxBoundDepth {
		return math.Inf(1)
	}
	value := callsyntax.SkipOuterExpressions(expression)
	bound := func(child *ast.Node) float64 { return arraySizeBound(context, child, depth+1, allowAliases) }
	switch value.Kind {
	case ast.KindArrayLiteralExpression:
		elements := value.AsArrayLiteralExpression().Elements.Nodes
		if len(elements) > smallLiteralLimit {
			return math.Inf(1)
		}
		size := 0.0
		for _, element := range elements {
			if element.Kind == ast.KindSpreadElement {
				size += bound(element.Expression())
			} else {
				size++
			}
		}
		return size
	case ast.KindConditionalExpression:
		conditional := value.AsConditionalExpression()
		return math.Max(bound(conditional.WhenTrue), bound(conditional.WhenFalse))
	case ast.KindIdentifier:
		return constantArrayBound(context, value, bound, allowAliases)
	case ast.KindBinaryExpression:
		binary := value.AsBinaryExpression()
		if isFallbackOperator(binary.OperatorToken.Kind) {
			return math.Max(bound(binary.Left), bound(binary.Right))
		}
	case ast.KindElementAccessExpression, ast.KindPropertyAccessExpression:
		return constantTableEntryBound(context, value, bound)
	}
	if !isMemberCall(value) {
		return math.Inf(1)
	}
	return methodCallSizeBound(context, value, bound)
}

// enumeratedArgument is enumeratedArgument.
func enumeratedArgument(context *rule.Context, call *ast.Node) *ast.Node {
	if call.Kind != ast.KindCallExpression || len(tsx.Arguments(call)) != 1 || ast.IsOptionalChain(call) {
		return nil
	}
	callee := call.Expression()
	if callee.Kind != ast.KindPropertyAccessExpression {
		return nil
	}
	switch callee.Name().Text() {
	case "entries", "keys", "values":
	default:
		return nil
	}
	receiver := callee.Expression()
	if receiver.Kind != ast.KindIdentifier || receiver.Text() != "Object" {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	scope := ast.GetSourceFileOfNode(call).AsNode()
	if isDefaultLibrary(context, symbol.ValueDeclaration) &&
		standardInterface(context, call) == "ObjectConstructor" &&
		!mayChangeBefore(context, symbol, scope, float64(call.Pos())) &&
		!writtenBindings(context, scope).aliases[receiver.Text()] {
		return tsx.Arguments(call)[0]
	}
	return nil
}

// sliceIndex is sliceIndex.
func sliceIndex(context *rule.Context, argument *ast.Node) (float64, bool) {
	if argument == nil {
		return 0, false
	}
	raw := callsyntax.SkipOuterExpressions(argument)
	value := raw
	if raw.Kind == ast.KindIdentifier {
		value = constInitializer(context, raw)
	}
	if value == nil {
		return 0, false
	}
	negative := value.Kind == ast.KindPrefixUnaryExpression && value.AsPrefixUnaryExpression().Operator == ast.KindMinusToken
	literal := value
	if negative {
		literal = callsyntax.SkipOuterExpressions(value.AsPrefixUnaryExpression().Operand)
	}
	if literal.Kind != ast.KindNumericLiteral {
		return 0, false
	}
	index, err := strconv.ParseFloat(literal.Text(), 64)
	if err != nil || index != math.Trunc(index) || math.Abs(index) > 1<<53-1 {
		return 0, false
	}
	if negative {
		return -index, true
	}
	return index, true
}

// sliceSizeBound is sliceSizeBound. A negative start limits the suffix, a nonnegative
// end caps the prefix, and two indices measured from the same end bound the window by their difference.
func sliceSizeBound(context *rule.Context, call *ast.Node) float64 {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return math.Inf(1)
	}
	for _, argument := range arguments {
		if argument.Kind == ast.KindSpreadElement {
			return math.Inf(1)
		}
	}
	start, hasStart := sliceIndex(context, arguments[0])
	var end float64
	hasEnd := false
	if len(arguments) > 1 {
		end, hasEnd = sliceIndex(context, arguments[1])
	}
	suffix := hasStart && start < 0
	limit := math.Inf(1)
	if suffix {
		limit = -start
	}
	if hasEnd && end >= 0 {
		limit = math.Min(limit, end)
	}
	if hasStart && hasEnd && suffix == (end < 0) {
		limit = math.Max(0, end-start)
	}
	if limit > smallLiteralLimit || !isStandardArrayCall(context, call) {
		return math.Inf(1)
	}
	method := context.Checker.GetSymbolAtLocation(call.Expression().Name())
	if method != nil && method.ValueDeclaration != nil && !isDefaultLibrary(context, method.ValueDeclaration) {
		return math.Inf(1)
	}
	return limit
}

// methodCallSizeBound is methodCallSizeBound.
func methodCallSizeBound(context *rule.Context, value *ast.Node, bound func(*ast.Node) float64) float64 {
	callee := value.Expression()
	if callee.Expression().Kind == ast.KindThisKeyword && len(tsx.Arguments(value)) == 0 {
		symbol := context.Checker.GetSymbolAtLocation(callee.Name())
		if symbol != nil && symbol.ValueDeclaration != nil {
			declaration := symbol.ValueDeclaration
			if declaration.Kind == ast.KindMethodDeclaration &&
				ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(value) &&
				hasModifierKind(declaration, ast.KindPrivateKeyword) &&
				!hasModifierKind(declaration, ast.KindDecorator) &&
				len(declaration.Parameters()) == 0 &&
				declaration.Body() != nil && len(declaration.Body().Statements()) == 1 {
				statement := declaration.Body().Statements()[0]
				if statement.Kind == ast.KindReturnStatement {
					return bound(statement.Expression())
				}
			}
		}
		return math.Inf(1)
	}
	if isDecoratorMetadataRead(value) {
		return smallLiteralLimit
	}
	method := callee.Name().Text()
	if argument := enumeratedArgument(context, value); argument != nil {
		if table := constantObjectLiteral(context, argument, constantTableLimit); table != nil && !hasSpreadAssignment(table) {
			return math.Min(float64(len(table.AsObjectLiteralExpression().Properties.Nodes)), smallLiteralLimit)
		}
		identifier := callsyntax.SkipOuterExpressions(argument)
		if identifier.Kind != ast.KindIdentifier {
			return math.Inf(1)
		}
		symbol := context.Checker.GetSymbolAtLocation(identifier)
		if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
			symbol = context.Checker.GetAliasedSymbol(symbol)
		}
		if symbol != nil && symbol.Flags&ast.SymbolFlagsEnum != 0 {
			return enumMemberCount(symbol)
		}
	}
	if method == "slice" {
		return sliceSizeBound(context, value)
	}
	if method == "map" || method == "filter" {
		limit := bound(callee.Expression())
		if limit <= smallLiteralLimit && isStandardArrayCall(context, value) {
			return limit
		}
	}
	return math.Inf(1)
}

func hasModifierKind(declaration *ast.Node, kind ast.Kind) bool {
	for _, modifier := range declaration.ModifierNodes() {
		if modifier.Kind == kind {
			return true
		}
	}
	return false
}

func hasSpreadAssignment(table *ast.Node) bool {
	for _, property := range table.AsObjectLiteralExpression().Properties.Nodes {
		if property.Kind == ast.KindSpreadAssignment {
			return true
		}
	}
	return false
}

// isLiteralList is isLiteralList.
func isLiteralList(list *ast.Node, limit int) bool {
	elements := list.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) > limit {
		return false
	}
	for _, element := range elements {
		if !ast.IsStringLiteralLike(element) && element.Kind != ast.KindNumericLiteral &&
			element.Kind != ast.KindTrueKeyword && element.Kind != ast.KindFalseKeyword {
			return false
		}
	}
	return true
}

// constantArrayBound is constantArrayBound.
func constantArrayBound(context *rule.Context, identifier *ast.Node, bound func(*ast.Node) float64, allowAliases bool) float64 {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	var valueDeclaration *ast.Node
	if symbol != nil {
		valueDeclaration = symbol.ValueDeclaration
	}
	if declaredType := declaredTypeNode(valueDeclaration); hasSmallReadonlyTuple(declaredType) {
		return float64(len(declaredType.AsTypeOperatorNode().Type.AsTupleTypeNode().Elements.Nodes))
	}
	constant := unchangedConstant(context, identifier)
	if constant == nil {
		return math.Inf(1)
	}
	initializer := callsyntax.SkipOuterExpressions(constant.binding.Initializer())
	limit := bound(constant.binding.Initializer())
	listLimit := constantListLimit
	if constant.imported {
		listLimit = constantTableLimit
	}
	if limit > smallLiteralLimit && isModuleLevel(constant.binding) && initializer.Kind == ast.KindArrayLiteralExpression &&
		isLiteralList(initializer, listLimit) {
		limit = smallLiteralLimit
	}
	if limit > smallLiteralLimit {
		return math.Inf(1)
	}
	if !allowAliases && writtenBindings(context, constant.scope).aliases[identifier.Text()] {
		return math.Inf(1)
	}
	return limit
}

// constantObjectLiteral is constantObjectLiteral.
func constantObjectLiteral(context *rule.Context, expression *ast.Node, maxProperties int) *ast.Node {
	identifier := callsyntax.SkipOuterExpressions(expression)
	if identifier.Kind != ast.KindIdentifier {
		return nil
	}
	constant := unchangedConstant(context, identifier)
	if constant == nil {
		return nil
	}
	initializer := callsyntax.SkipOuterExpressions(constant.binding.Initializer())
	if initializer.Kind == ast.KindObjectLiteralExpression && len(initializer.AsObjectLiteralExpression().Properties.Nodes) <= maxProperties {
		return initializer
	}
	return nil
}

// constantTableEntryBound is constantTableEntryBound: reading one entry from a
// hand-written lookup table yields one of its literal lists.
func constantTableEntryBound(context *rule.Context, access *ast.Node, bound func(*ast.Node) float64) float64 {
	table := constantObjectLiteral(context, access.Expression(), math.MaxInt)
	if table == nil {
		return math.Inf(1)
	}
	largest := 0.0
	for _, property := range table.AsObjectLiteralExpression().Properties.Nodes {
		if property.Kind != ast.KindPropertyAssignment {
			return math.Inf(1)
		}
		largest = math.Max(largest, bound(property.Initializer()))
	}
	return largest
}

// isDecoratorMetadataRead is isDecoratorMetadataRead.
func isDecoratorMetadataRead(call *ast.Node) bool {
	callee := call.Expression()
	name := callee.Name().Text()
	if metadataReaders[name] {
		return true
	}
	if name != "get" {
		return false
	}
	receiver := callsyntax.SkipOuterExpressions(callee.Expression())
	receiverName := ""
	switch {
	case receiver.Kind == ast.KindPropertyAccessExpression:
		receiverName = receiver.Name().Text()
	case receiver.Kind == ast.KindIdentifier || ast.IsStringLiteralLike(receiver):
		receiverName = receiver.Text()
	default:
		return false
	}
	return strings.HasSuffix(strings.ToLower(receiverName), "reflector")
}

// isShortLiteralList is isShortLiteralList.
func isShortLiteralList(list *ast.Node) bool {
	elements := list.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) <= smallLiteralLimit {
		for _, element := range elements {
			if element.Kind == ast.KindSpreadElement {
				return false
			}
		}
		return true
	}
	if len(elements) > constantListLimit {
		return false
	}
	for _, element := range elements {
		if !ast.IsStringLiteralLike(element) && element.Kind != ast.KindNumericLiteral {
			return false
		}
	}
	return true
}

// enumMemberCount is enumMemberCount.
func enumMemberCount(enumSymbol *ast.Symbol) float64 {
	// A merged namespace can add enumerable properties outside the enum declarations.
	if len(enumSymbol.Declarations) == 0 {
		return math.Inf(1)
	}
	members := []*ast.Node{}
	for _, declaration := range enumSymbol.Declarations {
		if declaration.Kind != ast.KindEnumDeclaration {
			return math.Inf(1)
		}
		members = append(members, declaration.Members()...)
	}
	if len(members) == 0 {
		return math.Inf(1)
	}
	allStrings := true
	for _, member := range members {
		if member.Initializer() == nil || !ast.IsStringLiteralLike(member.Initializer()) {
			allStrings = false
		}
	}
	// A numeric enum also exposes reverse-mapped names.
	count := len(members)
	if !allStrings {
		count *= 2
	}
	// Enum values are literal constants, so they share the constant-list allowance.
	if count <= constantListLimit {
		return math.Min(float64(count), smallLiteralLimit)
	}
	return float64(count)
}

// iterationInput is iterationInput.
func iterationInput(owner *ast.Node) *ast.Node {
	if owner.Kind == ast.KindForOfStatement {
		return owner.AsForInOrOfStatement().Expression
	}
	if !ast.IsFunctionLike(owner) {
		return nil
	}
	parent := outermostExpression(owner).Parent
	if (parent.Kind == ast.KindCallExpression || parent.Kind == ast.KindNewExpression) && isAccessExpression(parent.Expression()) {
		return parent.Expression().Expression()
	}
	return nil
}

// propertyReceiverOwner is propertyReceiverOwner. Only a pure, direct predicate over a
// declared data property counts: a getter or another expression in the callback can change which array
// subsequent iterations observe.
func propertyReceiverOwner(context *rule.Context, call *ast.Node, receiver *ast.Node) *ast.Node {
	callback := call.Parent
	if receiver.Kind != ast.KindPropertyAccessExpression || receiver.Expression().Kind != ast.KindIdentifier ||
		callback.Kind != ast.KindArrowFunction || callback.Body() != call || len(callback.Parameters()) != 1 {
		return nil
	}
	item := callback.Parameters()[0].Name()
	if item.Kind != ast.KindIdentifier {
		return nil
	}
	binding := context.Checker.GetSymbolAtLocation(item)
	argument := tsx.Arguments(call)[0]
	if binding == nil || argument.Kind != ast.KindIdentifier || binding != context.Checker.GetSymbolAtLocation(argument) ||
		externalBinding(context, receiver.Expression(), callback) == nil {
		return nil
	}
	property := context.Checker.GetSymbolAtLocation(receiver.Name())
	if property == nil || len(property.Declarations) == 0 {
		return nil
	}
	for _, declaration := range property.Declarations {
		if declaration.Kind != ast.KindPropertySignature || hasSmallReadonlyTuple(declaration.Type()) {
			return nil
		}
	}
	iteration := findRepeatOwner(context, call)
	if iteration == callback && isStandardArrayCall(context, call) && arraySizeBound(context, iterationInput(iteration), 0, false) > smallLiteralLimit {
		return iteration
	}
	return nil
}

// isDotSplitCall is isDotSplitCall.
func isDotSplitCall(expression *ast.Node) bool {
	if expression.Kind != ast.KindCallExpression || expression.Expression().Kind != ast.KindPropertyAccessExpression ||
		expression.Expression().Name().Text() != "split" {
		return false
	}
	arguments := tsx.Arguments(expression)
	return len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == "."
}

// reusableArrayOwner is reusableArrayOwner.
func reusableArrayOwner(context *rule.Context, call *ast.Node) *ast.Node {
	receiver := callsyntax.SkipOuterExpressions(call.Expression().Expression())
	if receiver.Kind != ast.KindIdentifier {
		return propertyReceiverOwner(context, call, receiver)
	}
	owner := findRepeatOwner(context, call)
	if owner == nil {
		return nil
	}
	symbol := externalBinding(context, receiver, owner)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	binding := symbol.ValueDeclaration
	if binding.Kind == ast.KindVariableDeclaration && binding.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	// A lookup over a short literal or dotted path split already has a cheap default representation.
	// Exporting it or using it in a fixture tuple alone is no evidence it grew.
	if binding.Kind == ast.KindVariableDeclaration && binding.Initializer() != nil {
		initial := callsyntax.SkipOuterExpressions(binding.Initializer())
		if (initial.Kind == ast.KindArrayLiteralExpression && isShortLiteralList(initial)) || isDotSplitCall(initial) {
			scope := ast.FindAncestor(binding, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || node.Kind == ast.KindSourceFile })
			if scope != nil && !mayChange(context, symbol, scope) {
				return nil
			}
		}
	}
	if arraySizeBound(context, receiver, 0, false) <= smallLiteralLimit {
		return nil
	}
	repeat := owner
	for arraySizeBound(context, iterationInput(repeat), 0, false) <= smallLiteralLimit {
		outer := findRepeatOwner(context, repeat)
		if outer == nil || externalBinding(context, receiver, outer) == nil {
			return nil
		}
		repeat = outer
	}
	if isStandardArrayCall(context, call) && !mayChange(context, symbol, repeat) {
		return owner
	}
	return nil
}
