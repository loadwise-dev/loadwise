// Port of lib/accessibility/frame-spread-analysis.ts.
package corerules

import (
	"context"
	"iter"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	maxCallerDepth        = 3
	maxCallerAttempts     = 48
	maxMappedFrames       = 4
	maxRendererCharacters = 192 * 1024
	maxRendererNodes      = 12000
)

var transparentHtml = map[string]bool{"article": true, "aside": true, "div": true, "footer": true, "header": true, "main": true, "nav": true, "section": true}

// frameSpreadState is what the TypeScript keeps per program in module-level WeakMaps (the caller index of
// frame-spread-callers.ts, the manifest verdicts of frame-child-packages.ts), together with the arguments every
// helper reads from the program. Both caches only memoize pure functions of the program, so one state per
// FrameSpreadFindings call finds the same results.
type frameSpreadState struct {
	fileSystem      vfs.FS
	program         *compiler.Program
	typeChecker     *checker.Checker
	projectPackages map[string]bool
	callIndex       *callIndex
}

// compilerPaths is `Object.keys(program.getCompilerOptions().paths ?? {})`.
func (state *frameSpreadState) compilerPaths() iter.Seq[string] {
	// The loader emulates baseUrl with a wildcard. Only configured aliases can replace zod or kbar.
	if host, ok := state.program.Host().(interface{ ConfiguredPathPatterns() iter.Seq[string] }); ok {
		return host.ConfiguredPathPatterns()
	}
	return state.program.Options().Paths.Keys()
}

// parameterPath is `ParameterPath`.
type parameterPath struct {
	component *ast.Node
	path      []string
}

// upstreamOrigin is the union `ParameterPath | { call, path }`: call is set for the second shape (`'call' in origin`).
type upstreamOrigin struct {
	component *ast.Node
	call      *ast.Node
	path      []string
}

func directComponent(parameter *ast.Node) *ast.Node {
	if !ast.IsParameterDeclaration(parameter) {
		return nil
	}
	function := tsx.Parent(parameter)
	if tsx.Parameters(function)[0] != parameter {
		return nil
	}
	if ast.IsFunctionDeclaration(function) && ast.IsSourceFile(function.Parent) {
		return function
	}
	if ast.IsArrowFunction(function) &&
		ast.IsVariableDeclaration(tsx.Parent(function)) &&
		tsx.Unreparse(tsx.Parent(function).Initializer()) == function &&
		ast.IsSourceFile(tsx.Parent(function).Parent.Parent.Parent) {
		return tsx.Parent(function)
	}
	return nil
}

func propertyKey(node *ast.Node) (key string, ok bool) {
	if ast.IsIdentifier(node) || ast.IsStringLiteral(node) {
		return node.Text(), true
	}
	return "", false
}

func referenceHasOnlyUses(source *ast.Node, reference *ast.Node, binding *ast.Node, typeChecker *checker.Checker, allowed func(node *ast.Node) bool) bool {
	safe := true
	remaining := 8000
	relmisc.WalkNodes(source, func(node *ast.Node) bool {
		remaining--
		if remaining <= 0 {
			safe = false
		}
		if !safe {
			return true
		}
		if ast.IsIdentifier(node) &&
			node.Text() == reference.Text() &&
			node != reference &&
			declarationAt(node, typeChecker) == binding &&
			!(ast.IsBindingElement(tsx.Parent(node)) && tsx.Parent(node).Name() == node) &&
			!(ast.IsVariableDeclaration(tsx.Parent(node)) && tsx.Parent(node).Name() == node) &&
			!(ast.IsParameterDeclaration(tsx.Parent(node)) && tsx.Parent(node).Name() == node) {
			safe = allowed(node)
		}
		return false
	}, nil)
	return safe
}

func visibleHtml(opening *ast.Node) bool {
	if !transparentHtml[nodeText(opening.TagName())] {
		return false
	}
	for _, attribute := range opening.Attributes().Properties() {
		if ast.IsJsxSpreadAttribute(attribute) || iframePresentationProps[jskit.ToLowerCase(nodeText(attribute.Name()))] {
			return false
		}
	}
	return true
}

func listPresent(listValue *ast.Node, binding *ast.Node, typeChecker *checker.Checker) bool {
	node := skipOuter(listValue)
	if declarationAt(node, typeChecker) == binding {
		return true
	}
	var declaration *ast.Node
	if ast.IsIdentifier(node) {
		declaration = declarationAt(node, typeChecker)
	}
	flag := node
	if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		flag = tsx.Unreparse(declaration.Initializer())
	}
	if flag == nil || !ast.IsBinaryExpression(flag) {
		return false
	}
	logical := flag.AsBinaryExpression()
	if logical.OperatorToken.Kind != ast.KindAmpersandAmpersandToken ||
		declarationAt(tsx.Unreparse(logical.Left), typeChecker) != binding ||
		!ast.IsBinaryExpression(tsx.Unreparse(logical.Right)) {
		return false
	}
	comparison := tsx.Unreparse(logical.Right).AsBinaryExpression()
	comparisonLeft, comparisonRight := tsx.Unreparse(comparison.Left), tsx.Unreparse(comparison.Right)
	if comparison.OperatorToken.Kind != ast.KindGreaterThanToken || !ast.IsNumericLiteral(comparisonRight) {
		return false
	}
	if number, parsed := jskit.ToNumber(comparisonRight.Text()); !parsed || number != 0 {
		return false
	}
	return ast.IsPropertyAccessExpression(comparisonLeft) &&
		comparisonLeft.Name().Text() == "length" &&
		declarationAt(tsx.Unreparse(comparisonLeft.Expression()), typeChecker) == binding
}

func jsxValueFlowsThrough(parent *ast.Node, child *ast.Node) bool {
	if ast.IsJsxElement(parent) {
		if parent.AsJsxElement().OpeningElement == child {
			return true
		}
		for _, entry := range parent.Children().Nodes {
			if entry == child {
				return true
			}
		}
		return false
	}
	if ast.IsJsxFragment(parent) {
		for _, entry := range parent.Children().Nodes {
			if entry == child {
				return true
			}
		}
		return false
	}
	if ast.IsParenthesizedExpression(parent) ||
		ast.IsAsExpression(parent) ||
		ast.IsTypeAssertion(parent) ||
		ast.IsSatisfiesExpression(parent) ||
		ast.IsNonNullExpression(parent) {
		return tsx.Unreparse(parent.Expression()) == child
	}
	return ast.IsJsxExpression(parent) && parent.AsJsxExpression().Expression == child && parent.AsJsxExpression().DotDotDotToken == nil
}

func componentFunction(component *ast.Node) *ast.Node {
	if ast.IsVariableDeclaration(component) {
		return tsx.Unreparse(component.Initializer())
	}
	return component
}

func renderedMap(mapCall *ast.Node, binding *ast.Node, owner *ast.Node, typeChecker *checker.Checker) bool {
	for current := mapCall; tsx.Parent(current) != nil; current = tsx.Parent(current) {
		parent := tsx.Parent(current)
		if ast.IsReturnStatement(parent) {
			return ownerScope(parent) == owner && reachableReturn(parent, typeChecker)
		}
		if ast.IsArrowFunction(parent) {
			return parent == owner && parent.Body() == current
		}
		if ast.IsJsxElement(parent) && !visibleHtml(parent.AsJsxElement().OpeningElement) {
			return false
		}
		if ast.IsConditionalExpression(parent) {
			conditional := parent.AsConditionalExpression()
			if conditional.WhenTrue != current || !listPresent(conditional.Condition, binding, typeChecker) {
				return false
			}
		}
		if ast.IsBinaryExpression(parent) {
			logical := parent.AsBinaryExpression()
			if logical.OperatorToken.Kind != ast.KindAmpersandAmpersandToken ||
				tsx.Unreparse(logical.Right) != current ||
				!listPresent(logical.Left, binding, typeChecker) {
				return false
			}
		}
		if !ast.IsConditionalExpression(parent) && !ast.IsBinaryExpression(parent) && !jsxValueFlowsThrough(parent, current) {
			return false
		}
	}
	return false
}

type mappedSlot struct {
	component     *ast.Node
	label         string
	frameProperty string
}

// slotInMap returns nil where the TypeScript returns undefined.
func slotInMap(opening *ast.Node, typeChecker *checker.Checker) *mappedSlot {
	if nodeText(opening.TagName()) != "iframe" {
		return nil
	}
	var spreads []*ast.Node
	properties := opening.Attributes().Properties()
	for _, attribute := range properties {
		if ast.IsJsxSpreadAttribute(attribute) {
			spreads = append(spreads, attribute)
		}
	}
	if len(spreads) != 1 {
		return nil
	}
	for _, attribute := range properties {
		if ast.IsJsxAttribute(attribute) && iframePresentationProps[jskit.ToLowerCase(nodeText(attribute.Name()))] {
			return nil
		}
	}
	spread := skipOuter(spreads[0].Expression())
	if !ast.IsPropertyAccessExpression(spread) || spread.QuestionDotToken() != nil || !ast.IsIdentifier(tsx.Unreparse(spread.Expression())) {
		return nil
	}
	item := declarationAt(tsx.Unreparse(spread.Expression()), typeChecker)
	if item == nil ||
		!ast.IsParameterDeclaration(item) ||
		!ast.IsArrowFunction(tsx.Parent(item)) ||
		tsx.Parameters(tsx.Parent(item))[0] != item ||
		item.Initializer() != nil ||
		item.AsParameterDeclaration().DotDotDotToken != nil {
		return nil
	}
	arrow := tsx.Parent(item)
	body := arrow.Body()
	if ast.IsBlock(body) {
		return nil
	}
	mapCall := tsx.Parent(arrow)
	if !ast.IsCallExpression(mapCall) ||
		len(tsx.Arguments(mapCall)) == 0 || tsx.Arguments(mapCall)[0] != arrow ||
		len(tsx.Arguments(mapCall)) != 1 ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(mapCall.Expression())) ||
		tsx.Unreparse(mapCall.Expression()).Name().Text() != "map" ||
		!ast.IsIdentifier(tsx.Unreparse(tsx.Unreparse(mapCall.Expression()).Expression())) {
		return nil
	}
	conditionNode := skipOuter(body)
	if !ast.IsConditionalExpression(conditionNode) {
		return nil
	}
	condition := conditionNode.AsConditionalExpression()
	test := tsx.Unreparse(condition.Condition)
	if opening.Pos() < condition.WhenTrue.Pos() ||
		opening.End() > condition.WhenTrue.End() ||
		!ast.IsBinaryExpression(test) {
		return nil
	}
	typeTest := test.AsBinaryExpression()
	typeTestLeft, typeTestRight := tsx.Unreparse(typeTest.Left), tsx.Unreparse(typeTest.Right)
	if typeTest.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken ||
		!ast.IsTypeOfExpression(typeTestLeft) ||
		declarationAt(tsx.Unreparse(typeTestLeft.Expression()), typeChecker) != item ||
		!ast.IsStringLiteral(typeTestRight) ||
		typeTestRight.Text() != "object" {
		return nil
	}
	list := tsx.Unreparse(tsx.Unreparse(mapCall.Expression()).Expression())
	binding := declarationAt(list, typeChecker)
	if binding == nil ||
		!ast.IsBindingElement(binding) ||
		binding.AsBindingElement().DotDotDotToken != nil ||
		binding.Initializer() != nil ||
		!ast.IsObjectBindingPattern(tsx.Parent(binding)) {
		return nil
	}
	component := directComponent(tsx.Parent(tsx.Parent(binding)))
	labelNode := binding.PropertyName()
	if labelNode == nil {
		labelNode = binding.Name()
	}
	label, _ := propertyKey(labelNode)
	var owner *ast.Node
	if component != nil {
		owner = componentFunction(component)
	}
	if component == nil || label == "" || owner == nil || !renderedMap(mapCall, binding, owner, typeChecker) {
		return nil
	}
	typeGuardReceiver := tsx.Unreparse(typeTestLeft.Expression())

	slot := opening
	for parent := tsx.Parent(slot); parent != conditionNode; slot, parent = parent, tsx.Parent(parent) {
		if parent == nil {
			return nil
		}
		if ast.IsJsxElement(parent) && !visibleHtml(parent.AsJsxElement().OpeningElement) {
			return nil
		}
		if !jsxValueFlowsThrough(parent, slot) {
			return nil
		}
	}
	if slot != condition.WhenTrue {
		return nil
	}
	if !referenceHasOnlyUses(arrow, tsx.Unreparse(spread.Expression()), item, typeChecker, func(node *ast.Node) bool {
		if node == typeGuardReceiver {
			return true
		}
		if node.Pos() >= condition.WhenFalse.Pos() &&
			node.End() <= condition.WhenFalse.End() &&
			ast.IsJsxExpression(tsx.Parent(node)) &&
			ast.IsJsxAttribute(tsx.Parent(tsx.Parent(node))) {
			attributeName := nodeText(tsx.Parent(tsx.Parent(node)).Name())
			return attributeName == "key" || attributeName == "src"
		}
		return false
	}) {
		return nil
	}
	if !referenceHasOnlyUses(component, list, binding, typeChecker, func(node *ast.Node) bool {
		parent := tsx.Parent(node)
		if ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition == node {
			return true
		}
		if ast.IsBinaryExpression(parent) &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken &&
			tsx.Unreparse(parent.AsBinaryExpression().Left) == node {
			return true
		}
		return ast.IsPropertyAccessExpression(parent) &&
			tsx.Unreparse(parent.Expression()) == node &&
			parent.Name().Text() == "length" &&
			!ast.IsAssignmentTarget(parent) &&
			!ast.IsDeleteExpression(tsx.Parent(parent))
	}) {
		return nil
	}
	return &mappedSlot{component: component, label: label, frameProperty: spread.Name().Text()}
}

type selectedPropResult struct {
	expression *ast.Node
	path       []string
}

// selectedProp returns nil where the TypeScript returns undefined.
func selectedProp(opening *ast.Node, path []string) *selectedPropResult {
	if len(path) > 0 && path[0] == "children" &&
		ast.IsJsxOpeningElement(opening) &&
		ast.IsJsxElement(tsx.Parent(opening)) {
		for _, childNode := range tsx.Parent(opening).Children().Nodes {
			if hasExplicitJsxChild(childNode) {
				return nil
			}
		}
	}
	attributes := opening.Attributes().Properties()
	if len(attributes) == 1 && ast.IsJsxSpreadAttribute(attributes[0]) {
		return &selectedPropResult{expression: attributes[0].Expression(), path: append([]string{}, path...)}
	}
	for _, attribute := range attributes {
		if ast.IsJsxSpreadAttribute(attribute) {
			return nil
		}
	}
	var matching []*ast.Node
	for _, attribute := range attributes {
		if ast.IsJsxAttribute(attribute) && len(path) > 0 && nodeText(attribute.Name()) == path[0] {
			matching = append(matching, attribute)
		}
	}
	if len(matching) != 1 || !ast.IsJsxAttribute(matching[0]) {
		return nil
	}
	initializer := matching[0].AsJsxAttribute().Initializer
	if initializer == nil || !ast.IsJsxExpression(initializer) || initializer.AsJsxExpression().Expression == nil {
		return nil
	}
	return &selectedPropResult{expression: initializer.AsJsxExpression().Expression, path: path[1:]}
}

func separatePropertyRead(node *ast.Node, protectedPath []string) bool {
	read := node
	var keys []string
	for ast.IsPropertyAccessExpression(tsx.Parent(read)) && tsx.Unreparse(tsx.Parent(read).Expression()) == read {
		access := tsx.Parent(read)
		keys = append(keys, access.Name().Text())
		read = access
	}
	different := false
	for index, key := range keys {
		if index < len(protectedPath) && key != protectedPath[index] {
			different = true
			break
		}
	}
	if !different {
		return false
	}
	parent := tsx.Parent(read)
	if ast.IsElementAccessExpression(parent) ||
		ast.IsDeleteExpression(parent) ||
		ast.IsPostfixUnaryExpression(parent) ||
		(ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken) {
		return false
	}
	if ast.IsBinaryExpression(parent) {
		assignment := parent.AsBinaryExpression()
		if tsx.Unreparse(assignment.Left) == read &&
			assignment.OperatorToken.Kind >= ast.KindFirstAssignment &&
			assignment.OperatorToken.Kind <= ast.KindLastAssignment {
			return false
		}
	}
	return true
}

func ownerScope(node *ast.Node) *ast.Node {
	owner := node
	for tsx.Parent(owner) != nil && !ast.IsFunctionLike(owner) && !ast.IsSourceFile(owner) {
		owner = tsx.Parent(owner)
	}
	return owner
}

// upstream returns nil where the TypeScript returns undefined.
func upstream(expression *ast.Node, path []string, typeChecker *checker.Checker, target *ast.Node) *upstreamOrigin {
	keys := append([]string{}, path...)
	node := skipOuter(expression)
	for ast.IsPropertyAccessExpression(node) {
		keys = append([]string{node.Name().Text()}, keys...)
		node = skipOuter(node.Expression())
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	binding := declarationAt(node, typeChecker)
	if binding == nil {
		return nil
	}
	safeUse := func(reference *ast.Node, protectedPath []string) bool {
		parent := tsx.Parent(reference)
		if ast.IsJsxSpreadAttribute(parent) {
			opening := tsx.Parent(tsx.Parent(parent))
			return ast.IsIdentifier(opening.TagName()) && componentDeclaration(opening.TagName(), typeChecker) == target
		}
		return separatePropertyRead(reference, protectedPath) ||
			(ast.IsPrefixUnaryExpression(parent) &&
				parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
				ast.IsIfStatement(tsx.Parent(parent)) &&
				tsx.Unreparse(tsx.Parent(parent).Expression()) == parent)
	}
	if !referenceHasOnlyUses(ownerScope(binding), node, binding, typeChecker, func(reference *ast.Node) bool {
		return safeUse(reference, keys)
	}) {
		return nil
	}
	if owner := directComponent(binding); owner != nil {
		return &upstreamOrigin{component: owner, path: keys}
	}
	if ast.IsVariableDeclaration(binding) &&
		binding.Parent.Flags&ast.NodeFlagsConst != 0 &&
		binding.Initializer() != nil &&
		ast.IsAwaitExpression(tsx.Unreparse(binding.Initializer())) {
		return &upstreamOrigin{call: tsx.Unreparse(binding.Initializer()).Expression(), path: keys}
	}
	if !ast.IsBindingElement(binding) ||
		binding.AsBindingElement().DotDotDotToken != nil ||
		binding.Initializer() != nil ||
		!ast.IsObjectBindingPattern(tsx.Parent(binding)) ||
		!ast.IsVariableDeclaration(tsx.Parent(tsx.Parent(binding))) {
		return nil
	}
	declaration := tsx.Parent(tsx.Parent(binding))
	incoming := tsx.Unreparse(declaration.Initializer())
	keyNode := binding.PropertyName()
	if keyNode == nil {
		keyNode = binding.Name()
	}
	key, _ := propertyKey(keyNode)
	if incoming == nil || !ast.IsIdentifier(incoming) || key == "" || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	parameter := declarationAt(incoming, typeChecker)
	var component *ast.Node
	if parameter != nil {
		component = directComponent(parameter)
	}
	parameterPathKeys := append([]string{key}, keys...)
	if parameter == nil || component == nil ||
		!referenceHasOnlyUses(component, incoming, parameter, typeChecker, func(reference *ast.Node) bool {
			return safeUse(reference, parameterPathKeys)
		}) {
		return nil
	}
	return &upstreamOrigin{component: component, path: parameterPathKeys}
}

// singleOpening returns nil where the TypeScript returns undefined.
func singleOpening(expression *ast.Node) *ast.Node {
	node := skipOuter(expression)
	if ast.IsJsxFragment(node) {
		var content []*ast.Node
		for _, childNode := range node.Children().Nodes {
			if !ast.IsJsxText(childNode) || jskit.Trim(childNode.AsJsxText().Text) != "" {
				content = append(content, childNode)
			}
		}
		if len(content) == 1 && (ast.IsJsxElement(content[0]) || ast.IsJsxSelfClosingElement(content[0])) {
			return singleOpening(content[0])
		}
		return nil
	}
	if ast.IsJsxSelfClosingElement(node) {
		return node
	}
	if ast.IsJsxElement(node) {
		return node.AsJsxElement().OpeningElement
	}
	return nil
}

func renderedCall(opening *ast.Node, expected *ast.Node, owner *ast.Node, state *frameSpreadState) bool {
	typeChecker := state.typeChecker
	child := opening
	for parent := tsx.Parent(child); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsJsxElement(parent) && parent.AsJsxElement().OpeningElement != child {
			if !visibleHtml(parent.AsJsxElement().OpeningElement) &&
				!proveFrameChildForwarding(parent.AsJsxElement().OpeningElement, typeChecker, knownProvider(state)) {
				return false
			}
		} else if ast.IsConditionalExpression(parent) {
			conditional := parent.AsConditionalExpression()
			if conditional.Condition == child {
				return false
			}
			alternativeSource := conditional.WhenTrue
			if conditional.WhenTrue == child {
				alternativeSource = conditional.WhenFalse
			}
			alternative := singleOpening(alternativeSource)
			if alternative == nil ||
				!ast.IsIdentifier(alternative.TagName()) ||
				componentDeclaration(alternative.TagName(), typeChecker) != expected ||
				jskit.Trim(nodeText(alternative.Attributes())) != jskit.Trim(nodeText(opening.Attributes())) {
				return false
			}
		} else if ast.IsReturnStatement(parent) {
			return ownerScope(parent) == owner && reachableReturn(parent, typeChecker)
		} else if ast.IsArrowFunction(parent) {
			return parent == owner && parent.Body() == child
		} else if !jsxValueFlowsThrough(parent, child) {
			return false
		}
	}
	return false
}

func defaultNextPage(opening *ast.Node, state *frameSpreadState) bool {
	file := ast.GetSourceFileOfNode(opening)
	if !isNextAppRoute(state.fileSystem, file.FileName()) {
		return false
	}
	owner := ownerScope(opening)
	if !ast.IsFunctionDeclaration(owner) || owner.Parent != file.AsNode() {
		return false
	}
	if ast.HasSyntacticModifier(owner, ast.ModifierFlagsDefault) {
		return true
	}
	for _, statement := range tsx.Statements(file.AsNode()) {
		if ast.IsExportAssignment(statement) &&
			!statement.AsExportAssignment().IsExportEquals &&
			declarationAt(tsx.Unreparse(statement.Expression()), state.typeChecker) == owner {
			return true
		}
	}
	return false
}

// immediatePropGuards: ok is false where the TypeScript returns undefined (an empty list is a real result).
func immediatePropGuards(component *ast.Node, typeChecker *checker.Checker) (guards []frameGuard, ok bool) {
	function := component
	if ast.IsVariableDeclaration(component) {
		function = tsx.Unreparse(component.Initializer())
	}
	if function == nil || (!ast.IsFunctionDeclaration(function) && !ast.IsArrowFunction(function)) ||
		function.Body() == nil || !ast.IsBlock(function.Body()) {
		return nil, true
	}
	parameters := tsx.Parameters(function)
	if len(parameters) == 0 {
		return nil, true
	}
	first := parameters[0]
	statements := tsx.Statements(function.Body())
	if len(statements) == 0 {
		return guards, true
	}
	for _, statement := range statements[:len(statements)-1] {
		if !hasEarlyExit(statement) {
			continue
		}
		if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil || !hasEarlyExit(statement.AsIfStatement().ThenStatement) {
			return nil, false
		}
		condition := statement.AsIfStatement().Expression
		if coresyntaxast.StaticFalsy(condition, typeChecker) {
			continue
		}
		check := skipOuter(condition)
		if ast.IsIdentifier(check) {
			initializer := sharedmisc.ConstInitializer(check, typeChecker)
			if initializer != nil &&
				ast.GetSourceFileOfNode(initializer) == ast.GetSourceFileOfNode(check) &&
				initializer.End() < check.Pos() &&
				coresyntaxast.StaticFalsy(initializer, typeChecker) {
				continue
			}
		}
		truthy := ast.IsPrefixUnaryExpression(check) && check.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
		if truthy && ast.IsPrefixUnaryExpression(check) {
			check = skipOuter(check.AsPrefixUnaryExpression().Operand)
		}
		var keys []string
		for ast.IsPropertyAccessExpression(check) && check.QuestionDotToken() == nil {
			keys = append([]string{check.Name().Text()}, keys...)
			check = skipOuter(check.Expression())
		}
		if len(keys) == 0 || declarationAt(check, typeChecker) != first {
			return nil, false
		}
		guards = append(guards, frameGuard{path: keys, truthy: truthy})
	}
	return guards, true
}

// transferGuards: ok is false where the TypeScript returns undefined.
func transferGuards(opening *ast.Node, guards []frameGuard, origin *upstreamOrigin, typeChecker *checker.Checker, target *ast.Node) (transferred []frameGuard, ok bool) {
	for _, guard := range guards {
		selected := selectedProp(opening, guard.path)
		if selected == nil {
			return nil, false
		}
		from := upstream(selected.expression, selected.path, typeChecker, target)
		if from == nil {
			return nil, false
		}
		var sameOrigin bool
		if from.call != nil {
			sameOrigin = origin.call != nil && from.call == origin.call
		} else {
			sameOrigin = origin.component != nil && from.component == origin.component
		}
		if !sameOrigin {
			return nil, false
		}
		transferred = append(transferred, frameGuard{path: from.path, truthy: guard.truthy})
	}
	return transferred, true
}

// witnessSearch is `WitnessSearch`.
type witnessSearch struct {
	state             *frameSpreadState
	frameProperty     string
	remainingAttempts int
}

// witness returns nil where the TypeScript returns undefined.
func witness(search *witnessSearch, target parameterPath, earlierGuards []frameGuard, depth int) []model.FileLocation {
	if depth >= maxCallerDepth {
		return nil
	}
	state := search.state
	typeChecker := state.typeChecker
	localGuards, ok := immediatePropGuards(target.component, typeChecker)
	if !ok {
		return nil
	}
	guards := append(append([]frameGuard{}, earlierGuards...), localGuards...)
	for _, opening := range discoverFrameCallers(state, target.component) {
		search.remainingAttempts--
		if search.remainingAttempts < 0 {
			return nil
		}
		selected := selectedProp(opening, target.path)
		if selected == nil {
			continue
		}
		origin := upstream(selected.expression, selected.path, typeChecker, target.component)
		if origin == nil {
			continue
		}
		var owner *ast.Node
		if origin.call != nil {
			owner = ownerScope(origin.call)
		} else {
			owner = componentFunction(origin.component)
		}
		if owner == nil || !renderedCall(opening, target.component, owner, state) {
			continue
		}
		transferred, transferable := transferGuards(opening, guards, origin, typeChecker, target.component)
		if !transferable {
			continue
		}
		if origin.call != nil {
			if !defaultNextPage(opening, state) {
				continue
			}
			schema := proveUnnamedFrameSource(origin.call, origin.path, search.frameProperty, state, transferred)
			if schema != nil {
				return []model.FileLocation{perfanalysis.Location(opening), perfanalysis.Location(schema)}
			}
		} else {
			found := witness(search, parameterPath{component: origin.component, path: origin.path}, transferred, depth+1)
			if found != nil {
				return append([]model.FileLocation{perfanalysis.Location(opening)}, found...)
			}
		}
	}
	return nil
}

// locationObject is the `{ file, line, column }` object `location` of ts-helpers.ts returns.
func locationObject(location model.FileLocation) *rule.Object {
	return rule.NewObject().Set("file", location.File).Set("line", location.Line).Set("column", location.Column)
}

// FrameSpreadFindings reads package manifests through knownProvider/isNextAppRoute (frame-child-packages.ts), so it
// takes the file system first. It takes a checker from the program's pool; a rule that runs in a scan job calls
// FrameSpreadFindingsWithChecker with the checker the job holds.
func FrameSpreadFindings(fileSystem vfs.FS, program *compiler.Program, file *ast.SourceFile) []*rule.Finding {
	typeChecker, releaseChecker := program.GetTypeChecker(context.Background())
	defer releaseChecker()
	return FrameSpreadFindingsWithChecker(fileSystem, program, typeChecker, file)
}

// FrameSpreadFindingsWithChecker is frameSpreadFindings of frame-spread-analysis.ts for the checker the scan job holds
// (program.getTypeChecker() of the TypeScript, which takes no lock).
func FrameSpreadFindingsWithChecker(fileSystem vfs.FS, program *compiler.Program, typeChecker *checker.Checker, file *ast.SourceFile) []*rule.Finding {
	text := file.Text()
	// The JS compiler already owns these trees. The native adapter exposes only names and would need to hydrate them.
	if tsx.UTF16Len(text) > maxRendererCharacters ||
		!strings.Contains(text, "<iframe") ||
		!strings.Contains(text, "{...") ||
		!strings.Contains(text, ".map(") {
		return nil
	}
	state := &frameSpreadState{
		fileSystem:      fileSystem,
		program:         program,
		typeChecker:     typeChecker,
		projectPackages: map[string]bool{},
	}
	if pathsMatchModule(state.compilerPaths(), "zod") {
		return nil
	}
	var findings []*rule.Finding
	remaining := maxRendererNodes
	mappedFrames := 0
	relmisc.WalkNodes(file.AsNode(), func(node *ast.Node) bool {
		remaining--
		if remaining <= 0 {
			return true
		}
		if !ast.IsJsxOpeningElement(node) && !ast.IsJsxSelfClosingElement(node) {
			return false
		}
		mapped := slotInMap(node, typeChecker)
		if mapped == nil {
			return false
		}
		mappedFrames++
		if mappedFrames > maxMappedFrames {
			return true
		}
		related := witness(
			&witnessSearch{state: state, frameProperty: mapped.frameProperty, remainingAttempts: maxCallerAttempts},
			parameterPath{component: mapped.component, path: []string{mapped.label}},
			nil,
			0,
		)
		if related == nil {
			return false
		}
		here := perfanalysis.Location(node)
		relatedObjects := make([]*rule.Object, 0, len(related))
		for _, location := range related {
			relatedObjects = append(relatedObjects, locationObject(location))
		}
		findings = append(findings, rule.NewFinding(
			here.File,
			here.Line,
			here.Column,
			"a11y-iframe-missing-title",
			"The iframe has no accessible name on this route. Its parsed attributes omit a name. Add a title that describes the embedded content.",
		).Set("related", relatedObjects))
		return false
	}, nil)
	return findings
}
