package membership

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The limits and name sets exported by collection-bindings.ts.
const (
	smallLiteralLimit = 8
	// A literal list of plain values is as cheap to scan as a Set is to build up to roughly this length.
	constantListLimit = 16
	// Constant tables are authored by hand, so they stay short even past the inline limit.
	constantTableLimit = 20
	maxBoundDepth      = 8
)

var setTypes = map[string]bool{"Set": true, "ReadonlySet": true}

var mutatingMethods = map[string]bool{
	"add": true, "clear": true, "copyWithin": true, "delete": true, "fill": true, "pop": true, "push": true,
	"reverse": true, "set": true, "shift": true, "sort": true, "splice": true, "unshift": true,
}
var callbacksReceivingArray = map[string]bool{
	"every": true, "filter": true, "find": true, "findIndex": true, "findLast": true, "findLastIndex": true,
	"flatMap": true, "forEach": true, "map": true, "reduce": true, "reduceRight": true, "some": true,
}

// writtenBindingsRecord is the WrittenBindings record. A nil symbol is a legal key, as undefined is in the JavaScript Map
// and Set.
type writtenBindingsRecord struct {
	mutated    map[*ast.Symbol]bool
	passed     map[*ast.Symbol]float64
	reassigned map[*ast.Symbol]bool
	aliases    map[string]bool
}

// writesByChecker is `writesByChecker`: the program's checker plays the checker key, the owner node the inner one.
var writesByChecker = rule.NewKey[map[*ast.Node]*writtenBindingsRecord]("membership.written-bindings")

// isFallbackOperator is `fallbackOperators.has(kind)`.
func isFallbackOperator(kind ast.Kind) bool {
	return kind == ast.KindQuestionQuestionToken || kind == ast.KindBarBarToken
}

// isAccessExpression is isAccessExpression.
func isAccessExpression(node *ast.Node) bool {
	return node.Kind == ast.KindPropertyAccessExpression || node.Kind == ast.KindElementAccessExpression
}

// declaredTypeNode is declaredTypeNode: the type annotation of a variable, parameter or property, which is where a
// tuple type is written.
func declaredTypeNode(declaration *ast.Node) *ast.Node {
	if declaration == nil {
		return nil
	}
	switch declaration.Kind {
	case ast.KindVariableDeclaration, ast.KindParameter, ast.KindPropertyDeclaration, ast.KindPropertySignature:
		return declaration.Type()
	}
	return nil
}

// declaredInitializer is declaredInitializer: the value a variable, parameter or property starts with.
func declaredInitializer(declaration *ast.Node) *ast.Node {
	if declaration == nil {
		return nil
	}
	switch declaration.Kind {
	case ast.KindVariableDeclaration, ast.KindParameter, ast.KindPropertyDeclaration:
		return declaration.Initializer()
	}
	return nil
}

// typeParts is typeParts.
func typeParts(candidate *checker.Type) []*checker.Type {
	if candidate.Flags()&checker.TypeFlagsUnion != 0 {
		return candidate.Types()
	}
	return []*checker.Type{candidate}
}

// resolvedSymbol is resolvedSymbol.
func resolvedSymbol(context *rule.Context, identifier *ast.Node) *ast.Symbol {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return context.Checker.GetAliasedSymbol(symbol)
	}
	return symbol
}

// isModuleLevel is isModuleLevel.
func isModuleLevel(declaration *ast.Node) bool {
	parent := declaration.Parent
	if parent == nil || parent.Parent == nil || parent.Parent.Parent == nil {
		return false
	}
	return parent.Parent.Parent.Kind == ast.KindSourceFile
}

// isConstAssertion is isConstAssertion.
func isConstAssertion(initializer *ast.Node) bool {
	expression := initializer
	for expression.Kind == ast.KindParenthesizedExpression {
		expression = expression.Expression()
	}
	if expression.Kind != ast.KindAsExpression {
		return false
	}
	asserted := expression.AsAsExpression().Type
	return asserted.Kind == ast.KindTypeReference &&
		asserted.AsTypeReferenceNode().TypeName.Kind == ast.KindIdentifier &&
		asserted.AsTypeReferenceNode().TypeName.Text() == "const"
}

// isObjectAssign is isObjectAssign.
func isObjectAssign(context *rule.Context, call *ast.Node) bool {
	callee := call.Expression()
	return callee.Kind == ast.KindPropertyAccessExpression &&
		callee.Name().Text() == "assign" &&
		callee.Expression().Kind == ast.KindIdentifier &&
		callee.Expression().Text() == "Object" &&
		!ast.IsOptionalChain(call) &&
		standardInterface(context, call) == "ObjectConstructor"
}

// nativeCollection is nativeCollection.
func nativeCollection(context *rule.Context, expression *ast.Node, names map[string]bool) bool {
	symbol := context.Checker.GetTypeAtLocation(expression).Symbol()
	if symbol == nil || !names[symbol.Name] {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if isDefaultLibrary(context, declaration) {
			return true
		}
	}
	return false
}

// writtenBindings is writtenBindings: bindings the owner mutates, passes on, reassigns or aliases. The result is
// cached by iteration site so multiple lookups in one loop share a single write scan.
func writtenBindings(context *rule.Context, owner *ast.Node) *writtenBindingsRecord {
	writesByOwner := writesByChecker.InProgram(context.Program, func() map[*ast.Node]*writtenBindingsRecord {
		return map[*ast.Node]*writtenBindingsRecord{}
	})
	if known, ok := writesByOwner[owner]; ok {
		return known
	}
	collector := &writeCollector{context: context, bindings: &writtenBindingsRecord{
		mutated:    map[*ast.Symbol]bool{},
		passed:     map[*ast.Symbol]float64{},
		reassigned: map[*ast.Symbol]bool{},
		aliases:    map[string]bool{},
	}}
	collector.visit(owner)
	writesByOwner[owner] = collector.bindings
	return collector.bindings
}

// writeCollector holds the closure state of writtenBindings: its nested alias, record, recordPassed,
// recordAssignment and visit functions are methods.
type writeCollector struct {
	context  *rule.Context
	bindings *writtenBindingsRecord
}

// alias is `alias`.
func (collector *writeCollector) alias(expression *ast.Node) {
	if expression == nil {
		return
	}
	value := callsyntax.SkipOuterExpressions(expression)
	if value.Kind == ast.KindIdentifier {
		// A same-named binding in a nested scope can only make this proof more conservative.
		collector.bindings.aliases[value.Text()] = true
	} else if value.Kind == ast.KindConditionalExpression {
		conditional := value.AsConditionalExpression()
		collector.alias(conditional.WhenTrue)
		collector.alias(conditional.WhenFalse)
	}
}

// record is `record`.
func (collector *writeCollector) record(expression *ast.Node) {
	target := callsyntax.SkipOuterExpressions(expression)
	if target.Kind == ast.KindIdentifier {
		collector.bindings.mutated[collector.context.Checker.GetSymbolAtLocation(target)] = true
	}
}

// recordPassed is `recordPassed`.
func (collector *writeCollector) recordPassed(expression *ast.Node, position int) {
	target := callsyntax.SkipOuterExpressions(expression)
	if target.Kind != ast.KindIdentifier {
		return
	}
	symbol := collector.context.Checker.GetSymbolAtLocation(target)
	earliest := float64(position)
	if known, ok := collector.bindings.passed[symbol]; ok {
		earliest = math.Min(earliest, known)
	}
	collector.bindings.passed[symbol] = earliest
}

// recordAssignment is `recordAssignment`.
func (collector *writeCollector) recordAssignment(target *ast.Node) {
	switch target.Kind {
	case ast.KindArrayLiteralExpression:
		for _, element := range target.AsArrayLiteralExpression().Elements.Nodes {
			if element.Kind == ast.KindSpreadElement {
				element = element.Expression()
			}
			collector.recordAssignment(callsyntax.SkipOuterExpressions(element))
		}
		return
	case ast.KindObjectLiteralExpression:
		for _, property := range target.AsObjectLiteralExpression().Properties.Nodes {
			switch property.Kind {
			case ast.KindShorthandPropertyAssignment:
				collector.recordAssignment(property.Name())
			case ast.KindPropertyAssignment:
				collector.recordAssignment(callsyntax.SkipOuterExpressions(property.Initializer()))
			case ast.KindSpreadAssignment:
				collector.recordAssignment(callsyntax.SkipOuterExpressions(property.Expression()))
			}
		}
		return
	case ast.KindIdentifier:
		var symbol *ast.Symbol
		if target.Parent.Kind == ast.KindShorthandPropertyAssignment {
			symbol = collector.context.Checker.GetShorthandAssignmentValueSymbol(target.Parent)
		} else {
			symbol = collector.context.Checker.GetSymbolAtLocation(target)
		}
		// The JavaScript Map stores undefined for a second write; only the key's presence is read.
		collector.bindings.reassigned[symbol] = true
		return
	}
	accessed := target
	for isAccessExpression(accessed) {
		accessed = callsyntax.SkipOuterExpressions(accessed.Expression())
	}
	collector.record(accessed)
}

// isIncrementOrDecrement is `node.operator === PlusPlusToken || node.operator === MinusMinusToken`.
func isIncrementOrDecrement(operator ast.Kind) bool {
	return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
}

// visit is `visit`.
func (collector *writeCollector) visit(node *ast.Node) {
	switch {
	case node.Kind == ast.KindBinaryExpression && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind):
		binary := node.AsBinaryExpression()
		collector.recordAssignment(callsyntax.SkipOuterExpressions(binary.Left))
		collector.alias(binary.Right)
	case node.Kind == ast.KindVariableDeclaration || node.Kind == ast.KindPropertyAssignment:
		collector.alias(node.Initializer())
	case node.Kind == ast.KindShorthandPropertyAssignment:
		collector.alias(node.Name())
	case node.Kind == ast.KindExportSpecifier:
		if propertyName := node.AsExportSpecifier().PropertyName; propertyName != nil {
			collector.alias(propertyName)
		} else {
			collector.alias(node.Name())
		}
	case node.Kind == ast.KindArrayLiteralExpression:
		for _, element := range node.AsArrayLiteralExpression().Elements.Nodes {
			collector.alias(element)
		}
	case node.Kind == ast.KindReturnStatement:
		collector.alias(node.Expression())
	case node.Kind == ast.KindArrowFunction && node.Body().Kind != ast.KindBlock:
		collector.alias(node.Body())
	case node.Kind == ast.KindNewExpression:
		for _, argument := range tsx.Arguments(node) {
			collector.alias(argument)
		}
	case (node.Kind == ast.KindForOfStatement || node.Kind == ast.KindForInStatement) &&
		node.AsForInOrOfStatement().Initializer.Kind != ast.KindVariableDeclarationList:
		collector.recordAssignment(callsyntax.SkipOuterExpressions(node.AsForInOrOfStatement().Initializer))
	case node.Kind == ast.KindDeleteExpression:
		collector.recordAssignment(callsyntax.SkipOuterExpressions(node.Expression()))
	case node.Kind == ast.KindPrefixUnaryExpression && isIncrementOrDecrement(node.AsPrefixUnaryExpression().Operator):
		collector.recordAssignment(callsyntax.SkipOuterExpressions(node.AsPrefixUnaryExpression().Operand))
	case node.Kind == ast.KindPostfixUnaryExpression && isIncrementOrDecrement(node.AsPostfixUnaryExpression().Operator):
		collector.recordAssignment(callsyntax.SkipOuterExpressions(node.AsPostfixUnaryExpression().Operand))
	case node.Kind == ast.KindCallExpression:
		collector.visitCall(node)
	}
	tsx.ForEachChild(node, collector.visit)
}

// visitCall is the CallExpression arm of `visit`.
func (collector *writeCollector) visitCall(node *ast.Node) {
	access := node.Expression()
	arguments := tsx.Arguments(node)
	if access.Kind == ast.KindPropertyAccessExpression && mutatingMethods[access.Name().Text()] {
		collector.record(access.Expression())
	} else if access.Kind == ast.KindPropertyAccessExpression && callbacksReceivingArray[access.Name().Text()] && len(arguments) > 0 {
		// Built-in iteration callbacks can expose the source as their last argument.
		callback := callsyntax.SkipOuterExpressions(arguments[0])
		if !ast.IsFunctionLike(callback) || len(callback.Parameters()) >= 3 || hasRestParameter(callback) {
			collector.alias(access.Expression())
		}
	} else if access.Kind == ast.KindElementAccessExpression {
		key := callsyntax.SkipOuterExpressions(access.AsElementAccessExpression().ArgumentExpression)
		if !ast.IsStringLiteralLike(key) || mutatingMethods[key.Text()] {
			collector.record(access.Expression())
		}
	}
	// A callee taking the array can change membership through its argument, from the call onward. The built-in
	// Object.assign only reads its sources, so just its target counts.
	passedArguments := arguments
	if isObjectAssign(collector.context, node) && len(passedArguments) > 1 {
		passedArguments = passedArguments[:1]
	}
	for _, argument := range passedArguments {
		collector.recordPassed(argument, node.Pos())
	}
}

// hasRestParameter is `callback.parameters.some((parameter) => parameter.dotDotDotToken)`.
func hasRestParameter(callback *ast.Node) bool {
	for _, parameter := range callback.Parameters() {
		if parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return true
		}
	}
	return false
}

// externalBinding is externalBinding.
func externalBinding(context *rule.Context, identifier *ast.Node, owner *ast.Node) *ast.Symbol {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	binding := symbol.ValueDeclaration
	if binding.Kind != ast.KindParameter && binding.Kind != ast.KindVariableDeclaration {
		return nil
	}
	if ast.GetSourceFileOfNode(binding) == ast.GetSourceFileOfNode(owner) && binding.Pos() >= owner.Pos() && binding.End() <= owner.End() {
		return nil
	}
	return symbol
}

// mayChange is mayChange.
func mayChange(context *rule.Context, symbol *ast.Symbol, owner *ast.Node) bool {
	writes := writtenBindings(context, owner)
	_, passed := writes.passed[symbol]
	return writes.mutated[symbol] || passed || writes.reassigned[symbol]
}

// mayChangeBefore is mayChangeBefore: a call after the use cannot change what the use already read, so only earlier
// calls count there.
func mayChangeBefore(context *rule.Context, symbol *ast.Symbol, scope *ast.Node, usePosition float64) bool {
	writes := writtenBindings(context, scope)
	if writes.mutated[symbol] || writes.reassigned[symbol] {
		return true
	}
	passedAt, passed := writes.passed[symbol]
	if !passed {
		passedAt = math.Inf(1)
	}
	return passedAt < usePosition
}

// unchangedConstantResult is the UnchangedConstant record.
type unchangedConstantResult struct {
	binding  *ast.Node
	scope    *ast.Node
	imported bool
}

// unchangedConstant is unchangedConstant: a const declaration whose value nobody in this file or its declaring file
// changes before the use.
func unchangedConstant(context *rule.Context, identifier *ast.Node) *unchangedConstantResult {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	declarationSymbol := resolvedSymbol(context, identifier)
	if declarationSymbol == nil || declarationSymbol.ValueDeclaration == nil {
		return nil
	}
	binding := declarationSymbol.ValueDeclaration
	if binding.Kind != ast.KindVariableDeclaration || binding.Initializer() == nil || binding.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	imported := symbol != declarationSymbol
	exported := ast.GetCombinedModifierFlags(binding)&ast.ModifierFlagsExport != 0
	if exported && !imported && !isConstAssertion(binding.Initializer()) {
		return nil
	}
	scope := tsx.FindAncestor(binding, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || node.Kind == ast.KindSourceFile })
	if scope == nil {
		return nil
	}
	usePosition := math.Inf(1)
	if ast.GetSourceFileOfNode(scope) == ast.GetSourceFileOfNode(identifier) {
		usePosition = float64(identifier.Pos())
	}
	if mayChangeBefore(context, declarationSymbol, scope, usePosition) {
		return nil
	}
	if imported && mayChangeBefore(context, symbol, ast.GetSourceFileOfNode(identifier).AsNode(), float64(identifier.Pos())) {
		return nil
	}
	return &unchangedConstantResult{binding: binding, scope: scope, imported: imported}
}
