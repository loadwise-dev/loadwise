// Port of lib/accessibility/jsx-state-repeats.ts.
// Detects wrappers whose click only repeats a state change that a nested child already performs.
package a11ycore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// jsxElementNode is `JsxElement | JsxSelfClosingElement`.
type jsxElementNode = *ast.Node

func isElementNode(node *ast.Node) bool {
	return ast.IsJsxElement(node) || ast.IsJsxSelfClosingElement(node)
}

// inlineHandler is the arrow function or function expression written in the attribute; nil for undefined.
func inlineHandler(attribute *ast.Node) *ast.Node {
	initializer := attribute.AsJsxAttribute().Initializer
	if initializer == nil || !ast.IsJsxExpression(initializer) || initializer.AsJsxExpression().Expression == nil {
		return nil
	}
	handler := unwrapExpression(initializer.AsJsxExpression().Expression)
	if ast.IsArrowFunction(handler) || ast.IsFunctionExpression(handler) {
		return handler
	}
	return nil
}

// jsxTextValue is `jsxText.text`. Go-only helper.
func jsxTextValue(node *ast.Node) string {
	return node.AsJsxText().Text
}

// jsxOpening is `ts.isJsxElement(node) ? node.openingElement : node`. Go-only helper.
func jsxOpening(node *ast.Node) *ast.Node {
	if ast.IsJsxElement(node) {
		return node.AsJsxElement().OpeningElement
	}
	return node
}

// jsxProperties is `opening.attributes.properties`. Go-only helper.
func jsxProperties(opening *ast.Node) []*ast.Node {
	return opening.Attributes().AsJsxAttributes().Properties.Nodes
}

// attributeNameText is `attribute.name.getText()`. Go-only helper.
func attributeNameText(attribute *ast.Node) string {
	name := attribute.Name()
	return tsx.Text(ast.GetSourceFileOfNode(name), name)
}

// stateReset returns the setter binding element; nil for undefined.
func stateReset(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	call := unwrapExpression(expression)
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	if tsx.Arguments(call)[0].Kind != ast.KindFalseKeyword {
		return nil
	}
	setter := valueDeclarationAt(tsx.Unreparse(call.Expression()), typeChecker)
	if setter != nil && ast.IsBindingElement(setter) {
		return setter
	}
	return nil
}

// valueDeclarationAt is `checker.getSymbolAtLocation(node)?.valueDeclaration`. Go-only helper.
func valueDeclarationAt(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

// hasConstFlag is `hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)`. Go-only helper.
func hasConstFlag(declaration *ast.Node) bool {
	return coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst)
}

// The state binding of a `const [state, setState] = useState(...)` setter imported from React; nil for undefined.
func useStateBinding(setter *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !isSecondElementOfArrayPattern(setter) {
		return nil
	}
	pattern := tsx.Parent(setter)
	declaration := pattern.Parent
	if !ast.IsVariableDeclaration(declaration) || !hasConstFlag(declaration) {
		return nil
	}
	initializer := declaration.Initializer()
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return nil
	}
	hook := coresyntaxast.ImportedMember(tsx.Unreparse(initializer.Expression()), typeChecker)
	state := pattern.Elements()[0]
	// An array binding hole (`const [, setState]`) is an OmittedExpression in TypeScript, which is not a binding
	// element; typescript-go makes it a binding element without a name.
	if hook == nil || hook.Module != "react" || hook.Exported == nil || *hook.Exported != "useState" ||
		!ast.IsBindingElement(state) || state.Name() == nil || !ast.IsIdentifier(state.Name()) {
		return nil
	}
	return state.Name()
}

type clickReset struct {
	setter *ast.Node
	state  *ast.Node
}

func reactClickReset(click *ast.Node, typeChecker *checker.Checker) *clickReset {
	handler := inlineHandler(click)
	if handler == nil || handler.BodyData().AsteriskToken != nil {
		return nil
	}
	parameters := tsx.Parameters(handler)
	if len(parameters) > 1 {
		return nil
	}
	if len(parameters) == 1 {
		event := parameters[0]
		if !ast.IsIdentifier(event.Name()) || event.Initializer() != nil || event.AsParameterDeclaration().DotDotDotToken != nil {
			return nil
		}
	}
	body := handler.Body()
	var call *ast.Node
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) == 1 && ast.IsExpressionStatement(statements[0]) {
			call = statements[0].AsExpressionStatement().Expression
		}
	} else {
		call = body
	}
	if call == nil {
		return nil
	}
	setter := stateReset(call, typeChecker)
	if setter == nil || !isSecondElementOfArrayPattern(setter) {
		return nil
	}
	state := useStateBinding(setter, typeChecker)
	if state == nil {
		return nil
	}
	return &clickReset{setter: setter, state: state}
}

// isSecondElementOfArrayPattern is `ts.isArrayBindingPattern(setter.parent) && setter.parent.elements[1] === setter`.
// Go-only helper.
func isSecondElementOfArrayPattern(setter *ast.Node) bool {
	pattern := tsx.Parent(setter)
	if !ast.IsArrayBindingPattern(pattern) {
		return false
	}
	elements := pattern.Elements()
	return len(elements) > 1 && elements[1] == setter
}

func presentationGuard(expression *ast.Node) bool {
	if ast.IsIdentifier(expression) {
		return true
	}
	if !ast.IsBinaryExpression(expression) {
		return false
	}
	binary := expression.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken && binary.OperatorToken.Kind != ast.KindExclamationEqualsEqualsToken {
		return false
	}
	if !ast.IsIdentifier(binary.Left) {
		return false
	}
	_, isStatic := staticExpressionText(binary.Right)
	return isStatic
}

// An enclosing component may control its open state while delegating its trigger to this wrapper.
// Do not accept arbitrary conditional JSX or calls on the right of a short circuit.
func controlsDelegatedHint(reference *ast.Node, wrapper *ast.Node) bool {
	trigger := tsx.Parent(wrapper)
	if !ast.IsJsxElement(trigger) || !ast.IsJsxElement(tsx.Parent(trigger)) {
		return false
	}
	delegates := false
	for _, prop := range jsxProperties(jsxOpening(trigger)) {
		if ast.IsJsxAttribute(prop) && attributeNameText(prop) == "asChild" && prop.AsJsxAttribute().Initializer == nil {
			delegates = true
			break
		}
	}
	if !delegates {
		return false
	}
	parent := tsx.Parent(reference)
	expression := reference
	if ast.IsBinaryExpression(parent) &&
		parent.AsBinaryExpression().Left == reference &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken &&
		presentationGuard(parent.AsBinaryExpression().Right) {
		expression = parent
	}
	for _, prop := range jsxProperties(jsxOpening(tsx.Parent(trigger))) {
		if !ast.IsJsxAttribute(prop) || attributeNameText(prop) != "open" {
			continue
		}
		initializer := prop.AsJsxAttribute().Initializer
		if initializer != nil && ast.IsJsxExpression(initializer) && initializer.AsJsxExpression().Expression == expression {
			return true
		}
	}
	return false
}

func stylesOnly(state *ast.Node, style *ast.Node, node *ast.Node, typeChecker *checker.Checker) bool {
	var classes *ast.Node
	if initializer := style.AsJsxAttribute().Initializer; initializer != nil && ast.IsJsxExpression(initializer) {
		classes = initializer.AsJsxExpression().Expression
	}
	if classes == nil || !ast.IsConditionalExpression(classes) || !ast.IsIdentifier(classes.AsConditionalExpression().Condition) {
		return false
	}
	symbol := sharedmisc.SymbolOf(state, typeChecker)
	if symbol == nil || sharedmisc.SymbolOf(classes.AsConditionalExpression().Condition, typeChecker) != symbol {
		return false
	}
	references, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(state).AsNode()).Get(state.Text())
	for _, reference := range references {
		if reference == state || sharedmisc.SymbolOf(reference, typeChecker) != symbol {
			continue
		}
		parent := tsx.Parent(reference)
		if !ast.IsConditionalExpression(parent) || parent.AsConditionalExpression().Condition != reference {
			if !controlsDelegatedHint(reference, node) {
				return false
			}
			continue
		}
		container := tsx.Parent(parent)
		_, whenTrueStatic := staticExpressionText(parent.AsConditionalExpression().WhenTrue)
		_, whenFalseStatic := staticExpressionText(parent.AsConditionalExpression().WhenFalse)
		if !(whenTrueStatic && whenFalseStatic &&
			ast.IsJsxExpression(container) &&
			ast.IsJsxAttribute(tsx.Parent(container)) &&
			attributeNameText(tsx.Parent(container)) == "className") {
			return false
		}
	}
	return true
}

func childResetsState(attribute *ast.Node, setter *ast.Node, typeChecker *checker.Checker) bool {
	handler := inlineHandler(attribute)
	if handler == nil || handler.BodyData().AsteriskToken != nil {
		return false
	}
	if !ast.IsBlock(handler.Body()) {
		return stateReset(handler.Body(), typeChecker) == setter
	}
	for _, statement := range tsx.Statements(handler.Body()) {
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		if stateReset(statement.AsExpressionStatement().Expression, typeChecker) == setter {
			return true
		}
	}
	return false
}

// `/^[A-Z]/`, `/^on[A-Z]\w*Success$/`: compiled once. Both use `\w`, so they go through jsre.
var (
	componentNamePattern = jsre.MustCompile(`^[A-Z]`, "")
	successHandlerName   = jsre.MustCompile(`^on[A-Z]\w*Success$`, "")
)

// A wrapper which only clears a visual hint may duplicate an action reachable through its child.
// Require the same React setter (including its binding), not just similar callback names.
func repeatsChildStateChange(node *ast.Node, typeChecker *checker.Checker) bool {
	props := jsxProperties(node.AsJsxElement().OpeningElement)
	var click, style *ast.Node
	for _, prop := range props {
		if click == nil && ast.IsJsxAttribute(prop) && attributeNameText(prop) == "onClick" {
			click = prop
		}
	}
	for _, prop := range props {
		if style == nil && ast.IsJsxAttribute(prop) && attributeNameText(prop) == "className" {
			style = prop
		}
	}
	if click == nil || style == nil {
		return false
	}
	reset := reactClickReset(click, typeChecker)
	if reset == nil {
		return false
	}
	children := []*ast.Node{}
	for _, child := range node.Children().Nodes {
		if ast.IsJsxText(child) {
			if jskit.Trim(jsxTextValue(child)) != "" {
				children = append(children, child)
			}
			continue
		}
		if !ast.IsJsxExpression(child) || child.AsJsxExpression().Expression != nil {
			children = append(children, child)
		}
	}
	if len(children) != 1 || !isElementNode(children[0]) {
		return false
	}
	child := jsxOpening(children[0])
	tagName := child.TagName()
	if !ast.IsIdentifier(tagName) {
		return false
	}
	component := componentNamePattern.Test(tagName.Text())
	if !component && tagName.Text() != "button" {
		return false
	}
	childProps := jsxProperties(child)
	for _, prop := range childProps {
		if ast.IsJsxSpreadAttribute(prop) {
			return false
		}
	}
	repeated := false
	for _, prop := range childProps {
		if !ast.IsJsxAttribute(prop) {
			continue
		}
		name := attributeNameText(prop)
		if (name == "onClick" || (component && successHandlerName.Test(name))) &&
			childResetsState(prop, reset.setter, typeChecker) {
			repeated = true
			break
		}
	}
	return repeated && stylesOnly(reset.state, style, node, typeChecker)
}

type setterCallResult struct {
	setter   *ast.Node
	argument *ast.Node
}

func setterCall(expression *ast.Node, typeChecker *checker.Checker) *setterCallResult {
	call := unwrapExpression(expression)
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	setter := valueDeclarationAt(tsx.Unreparse(call.Expression()), typeChecker)
	if setter == nil || !ast.IsBindingElement(setter) || useStateBinding(setter, typeChecker) == nil {
		return nil
	}
	return &setterCallResult{setter: setter, argument: tsx.Arguments(call)[0]}
}

// A handler written inline, or as a const arrow function in the same file, that makes only one state setter call.
func singleSetterCall(expression *ast.Node, typeChecker *checker.Checker) *setterCallResult {
	handler := unwrapExpression(expression)
	if ast.IsIdentifier(handler) {
		declaration := valueDeclarationAt(handler, typeChecker)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || !hasConstFlag(declaration) || declaration.Initializer() == nil {
			return nil
		}
		handler = unwrapExpression(declaration.Initializer())
	}
	if (!ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler)) || handler.BodyData().AsteriskToken != nil {
		return nil
	}
	if len(tsx.Parameters(handler)) > 0 {
		return nil
	}
	body := handler.Body()
	if !ast.IsBlock(body) {
		return setterCall(body, typeChecker)
	}
	statements := tsx.Statements(body)
	if len(statements) == 1 && ast.IsExpressionStatement(statements[0]) {
		return setterCall(statements[0].AsExpressionStatement().Expression, typeChecker)
	}
	return nil
}

// pureIdentifiers returns the identifiers of the expression, and false (undefined) when it can run code.
func pureIdentifiers(expression *ast.Node) ([]*ast.Node, bool) {
	identifiers := []*ast.Node{}
	pure := true
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) ||
			ast.IsNewExpression(node) ||
			(ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken) {
			pure = false
		} else if ast.IsIdentifier(node) {
			identifiers = append(identifiers, node)
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(expression)
	if !pure {
		return nil, false
	}
	return identifiers, true
}

func sameArgument(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	if nodeText(left) != nodeText(right) {
		return false
	}
	leftIdentifiers, leftPure := pureIdentifiers(left)
	rightIdentifiers, rightPure := pureIdentifiers(right)
	if !leftPure || !rightPure || len(leftIdentifiers) != len(rightIdentifiers) {
		return false
	}
	for index, identifier := range leftIdentifiers {
		symbol := sharedmisc.SymbolOf(identifier, typeChecker)
		if symbol == nil || symbol != sharedmisc.SymbolOf(rightIdentifiers[index], typeChecker) {
			return false
		}
	}
	return true
}

// nodeText is `node.getText()`. Go-only helper.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

var textInputTags = map[string]bool{"input": true, "textarea": true}

func textInputsIn(node *ast.Node, found []*ast.Node) []*ast.Node {
	tsx.ForEachChild(node, func(child *ast.Node) {
		if isElementNode(child) {
			opening := jsxOpening(child)
			if textInputTags[nodeText(opening.TagName())] {
				found = append(found, child)
			}
		}
		found = textInputsIn(child, found)
	})
	return found
}

// A wrapper whose click only enters an editing state that its sole nested text field already enters on focus.
// The field must set the same state to the same value after any spread, so the spread cannot replace the handler.
func inputRepeatsClick(node *ast.Node, typeChecker *checker.Checker) bool {
	var click *ast.Node
	for _, prop := range jsxProperties(node.AsJsxElement().OpeningElement) {
		if ast.IsJsxAttribute(prop) && attributeNameText(prop) == "onClick" {
			click = prop
			break
		}
	}
	var clicked *ast.Node
	if click != nil {
		if initializer := click.AsJsxAttribute().Initializer; initializer != nil && ast.IsJsxExpression(initializer) {
			clicked = initializer.AsJsxExpression().Expression
		}
	}
	var action *setterCallResult
	if clicked != nil {
		action = singleSetterCall(clicked, typeChecker)
	}
	if action == nil {
		return false
	}
	candidates := textInputsIn(node, nil)
	if len(candidates) != 1 {
		return false
	}
	input := candidates[0]
	properties := jsxProperties(jsxOpening(input))
	focusIndex := -1
	for index, prop := range properties {
		if ast.IsJsxAttribute(prop) && attributeNameText(prop) == "onFocus" {
			focusIndex = index
			break
		}
	}
	if focusIndex < 0 {
		return false
	}
	lastSpread := -1
	for index := len(properties) - 1; index >= 0; index-- {
		if ast.IsJsxSpreadAttribute(properties[index]) {
			lastSpread = index
			break
		}
	}
	if lastSpread > focusIndex {
		return false
	}
	focusAttribute := properties[focusIndex]
	var focus *ast.Node
	if ast.IsJsxAttribute(focusAttribute) {
		focus = inlineHandler(focusAttribute)
	}
	if focus == nil || focus.BodyData().AsteriskToken != nil {
		return false
	}
	body := focus.Body()
	calls := []*setterCallResult{}
	if ast.IsBlock(body) {
		for _, statement := range tsx.Statements(body) {
			if ast.IsExpressionStatement(statement) {
				calls = append(calls, setterCall(statement.AsExpressionStatement().Expression, typeChecker))
			}
		}
	} else {
		calls = append(calls, setterCall(body, typeChecker))
	}
	matches := false
	for _, call := range calls {
		if call != nil && call.setter == action.setter && sameArgument(call.argument, action.argument, typeChecker) {
			matches = true
			break
		}
	}
	if !matches {
		return false
	}
	var disabled *ast.Node
	for _, prop := range properties {
		if ast.IsJsxAttribute(prop) && attributeNameText(prop) == "disabled" {
			disabled = prop
			break
		}
	}
	if disabled == nil || !ast.IsJsxAttribute(disabled) {
		return true
	}
	// A disabled field is only equivalent when the click value depends on the same flag.
	var flag *ast.Node
	if initializer := disabled.AsJsxAttribute().Initializer; initializer != nil && ast.IsJsxExpression(initializer) {
		flag = initializer.AsJsxExpression().Expression
	}
	if flag == nil || !ast.IsIdentifier(flag) {
		return false
	}
	flagSymbol := sharedmisc.SymbolOf(flag, typeChecker)
	if flagSymbol == nil {
		return false
	}
	identifiers, _ := pureIdentifiers(action.argument)
	for _, identifier := range identifiers {
		if sharedmisc.SymbolOf(identifier, typeChecker) == flagSymbol {
			return true
		}
	}
	return false
}
