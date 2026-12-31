// Translates the JSX of a TypeScript or JavaScript source file into the element model.
package a11ycore

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/a11y"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var htmlNameByJsxProp = map[string]string{"htmlFor": "for", "className": "class"}

// Buttons, and the icon elements whose emptiness decides a button's name.
var textTrackedTags = map[string]bool{"button": true, "i": true, "span": true, "svg": true, "g": true,
	"defs": true, "clipPath": true, "mask": true, "linearGradient": true, "radialGradient": true}

// Component names mapped to the native element each renders, from the "accessibility" config section. A nil map is
// undefined.
type componentElements = map[string]string

func htmlAttributeName(jsxName string) string {
	name, mapped := htmlNameByJsxProp[jsxName]
	if !mapped {
		name = jskit.ToLowerCase(jsxName)
	}
	bubbling := name
	if strings.HasSuffix(name, "capture") {
		bubbling = name[:len(name)-len("capture")]
	}
	if bubbling == "onclick" || template.KeyboardHandlerNames.Has(bubbling) {
		return bubbling
	}
	return name
}

var nativeBooleans = map[string]bool{
	"autoplay": true, "controls": true, "disabled": true, "hidden": true, "inert": true, "muted": true, "open": true,
	"readonly": true,
}

// omittableProps is nativeBooleans plus the listed names; membership only.
var omittableProps = map[string]bool{
	"autoplay": true, "controls": true, "disabled": true, "hidden": true, "inert": true, "muted": true, "open": true,
	"readonly": true,
	"alt":      true, "title": true, "onchange": true, "oninput": true, "aria-label": true, "aria-labelledby": true,
	"lang": true, "type": true, "autocomplete": true, "aria-checked": true,
	"href": true, "form": true, "children": true,
	"aria-hidden": true, "tabindex": true, "role": true,
}

// React omits a native boolean set to numeric zero or an empty string, but not the string "0".
func isFalsyBooleanLiteral(literal *ast.Node) bool {
	text, isStatic := staticExpressionText(literal)
	if ast.IsStringLiteral(literal) || ast.IsNoSubstitutionTemplateLiteral(literal) {
		return isStatic && text == ""
	}
	if !isStatic {
		return false
	}
	number, isNumber := jskit.ToNumber(text)
	return isNumber && number == 0
}

type handlerEffect string

const (
	effectActivates handlerEffect = "activates"
	effectInert     handlerEffect = "inert"
	effectCancels   handlerEffect = "cancels"
)

func isInertValue(value *ast.Node, typeChecker *checker.Checker) bool {
	if _, isStatic := staticExpressionText(value); isStatic {
		return true
	}
	return ast.IsBigIntLiteral(value) ||
		value.Kind == ast.KindNullKeyword ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		(typeChecker != nil && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker))
}

// expressionEffect: event is "" for undefined (an identifier's text is never empty).
func expressionEffect(expression *ast.Node, event string, typeChecker *checker.Checker) handlerEffect {
	value := skipOuterExpressions(expression)
	for ast.IsVoidExpression(value) {
		value = skipOuterExpressions(value.Expression())
	}
	if isInertValue(value, typeChecker) {
		return effectInert
	}
	if event == "" || !ast.IsCallExpression(value) {
		return effectActivates
	}
	method := tsx.Unreparse(value.Expression())
	if !ast.IsPropertyAccessExpression(method) {
		return effectActivates
	}
	receiver := skipOuterExpressions(method.Expression())
	owner := receiver
	if ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "nativeEvent" {
		owner = skipOuterExpressions(receiver.Expression())
	}
	if !ast.IsIdentifier(owner) || owner.Text() != event {
		return effectActivates
	}
	// Event methods ignore extra arguments, but evaluating them can still perform work.
	for _, argument := range tsx.Arguments(value) {
		if !isInertValue(skipOuterExpressions(argument), typeChecker) {
			return effectActivates
		}
	}
	methodName := method.Name().Text()
	if methodName == "preventDefault" {
		return effectCancels
	}
	if methodName == "stopPropagation" || methodName == "stopImmediatePropagation" {
		return effectInert
	}
	return effectActivates
}

func keyTest(expression *ast.Node, event string) bool {
	value := skipOuterExpressions(expression)
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
			return keyTest(binary.Left, event) && keyTest(binary.Right, event)
		}
		if operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindExclamationEqualsEqualsToken {
			if !keyTest(binary.Left, event) {
				return false
			}
			_, isStatic := staticExpressionText(binary.Right)
			return isStatic
		}
	}
	if !ast.IsPropertyAccessExpression(value) || !ast.IsIdentifier(tsx.Unreparse(value.Expression())) ||
		tsx.Unreparse(value.Expression()).Text() != event {
		return false
	}
	switch value.Name().Text() {
	case "key", "code", "keyCode", "which":
		return true
	}
	return false
}

// statementExpression is `statement.expression` of a return or expression statement; nil for a bare `return`.
// Go-only helper.
func statementExpression(statement *ast.Node) *ast.Node {
	if ast.IsReturnStatement(statement) {
		return statement.AsReturnStatement().Expression
	}
	return statement.AsExpressionStatement().Expression
}

func passiveKeyBranch(statement *ast.Node, event string, typeChecker *checker.Checker) bool {
	if ast.IsBlock(statement) {
		for _, child := range tsx.Statements(statement) {
			if !passiveKeyBranch(child, event, typeChecker) {
				return false
			}
		}
		return true
	}
	if ast.IsIfStatement(statement) {
		ifStatement := statement.AsIfStatement()
		return keyTest(ifStatement.Expression, event) &&
			passiveKeyBranch(ifStatement.ThenStatement, event, typeChecker) &&
			(ifStatement.ElseStatement == nil || passiveKeyBranch(ifStatement.ElseStatement, event, typeChecker))
	}
	if ast.IsReturnStatement(statement) || ast.IsExpressionStatement(statement) {
		expression := statementExpression(statement)
		return expression == nil || expressionEffect(expression, event, typeChecker) != effectActivates
	}
	return ast.IsEmptyStatement(statement)
}

func activationHandlerNode(attribute *ast.Node, name string, typeChecker *checker.Checker) *ast.Node {
	inline := inlineHandler(attribute)
	if name != "onclick" {
		return inline
	}
	resolved := namedClickHandler(attribute, inline, typeChecker)
	if resolved != nil && (propagationOnly(resolved) || cancelsDefaultFirst(attribute, resolved, typeChecker)) {
		return resolved
	}
	return inline
}

// Resolve local bindings by declaration. A prop or a shadowing parameter can
// have the same name as another handler without sharing its effects.
func namedClickHandler(attribute, inline *ast.Node, typeChecker *checker.Checker) *ast.Node {
	initializer := attribute.AsJsxAttribute().Initializer
	if initializer == nil || !ast.IsJsxExpression(initializer) || initializer.Expression() == nil {
		return nil
	}
	reference := unwrapExpression(initializer.Expression())
	if inline != nil {
		// An adapter may forward exactly its event. Even an unused default or
		// an extra argument could run an action before the helper is called.
		if !ast.IsArrowFunction(inline) || !ast.IsCallExpression(inline.Body()) {
			return nil
		}
		parameters, arguments := tsx.Parameters(inline), tsx.Arguments(inline.Body())
		if len(parameters) != 1 || parameters[0].Initializer() != nil || parameters[0].AsParameterDeclaration().DotDotDotToken != nil ||
			!ast.IsIdentifier(parameters[0].Name()) || len(arguments) != 1 || !ast.IsIdentifier(arguments[0]) ||
			parameters[0].Name().Text() != arguments[0].Text() {
			return nil
		}
		reference = tsx.Unreparse(inline.Body().Expression())
	}
	if inline == nil && ast.IsPropertyAccessExpression(reference) {
		return cancellingButtonField(attribute, reference, typeChecker)
	}
	if typeChecker == nil || !ast.IsIdentifier(reference) {
		return nil
	}
	declaration := astkit.ValueDeclaration(reference, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !hasConstFlag(declaration) || declaration.Initializer() == nil {
		return nil
	}
	handler := unwrapExpression(declaration.Initializer())
	if !ast.IsArrowFunction(handler) {
		return nil
	}
	return handler
}

func propagationOnly(handler *ast.Node) bool {
	call := handler.Body()
	if ast.IsBlock(call) {
		statements := tsx.Statements(call)
		if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
			return false
		}
		call = statementExpression(statements[0])
	}
	if !ast.IsCallExpression(call) {
		return false
	}
	method := tsx.Unreparse(call.Expression())
	return ast.IsPropertyAccessExpression(method) && method.Name().Text() == "stopPropagation"
}

func handlerEffectOf(handler *ast.Node, typeChecker *checker.Checker, keyboard bool) handlerEffect {
	if handler == nil {
		return effectActivates
	}
	// Parameter defaults and destructuring can do work even with an empty body.
	parameters := tsx.Parameters(handler)
	for _, parameter := range parameters {
		if !ast.IsIdentifier(parameter.Name()) || parameter.Initializer() != nil {
			return effectActivates
		}
	}
	event := ""
	if len(parameters) > 0 && parameters[0].AsParameterDeclaration().DotDotDotToken == nil && ast.IsIdentifier(parameters[0].Name()) {
		event = parameters[0].Name().Text()
	}
	if !ast.IsBlock(handler.Body()) {
		return expressionEffect(handler.Body(), event, typeChecker)
	}
	effect := effectInert
	for _, statement := range tsx.Statements(handler.Body()) {
		if ast.IsEmptyStatement(statement) {
			continue
		}
		if keyboard && event != "" && ast.IsIfStatement(statement) && passiveKeyBranch(statement, event, typeChecker) {
			continue
		}
		if !ast.IsExpressionStatement(statement) && !ast.IsReturnStatement(statement) {
			return effectActivates
		}
		expression := statementExpression(statement)
		if expression == nil {
			break
		}
		next := expressionEffect(expression, event, typeChecker)
		if next == effectActivates {
			return next
		}
		if next == effectCancels {
			effect = next
		}
		if ast.IsReturnStatement(statement) {
			break
		}
	}
	return effect
}

func isOmittedJsxAttribute(attribute *ast.Node, name string, typeChecker *checker.Checker) bool {
	initializer := attribute.AsJsxAttribute().Initializer
	nativeBoolean := nativeBooleans[name]
	aria := strings.HasPrefix(name, "aria-")
	if initializer == nil {
		return !nativeBoolean && !aria
	}
	if ast.IsStringLiteral(initializer) {
		return nativeBoolean && initializer.Text() == "" || name == "children" && jskit.Trim(initializer.Text()) == ""
	}
	if !ast.IsJsxExpression(initializer) || initializer.AsJsxExpression().Expression == nil {
		return false
	}
	value := skipOuterExpressions(initializer.AsJsxExpression().Expression)
	if name == "children" && ast.IsStringLiteralLike(value) && jskit.Trim(value.Text()) == "" {
		return true
	}
	// React serializes ARIA booleans as tokens. Only nullish values remove these attributes.
	if value.Kind == ast.KindTrueKeyword {
		return !nativeBoolean && !aria
	}
	if value.Kind == ast.KindFalseKeyword {
		return !aria
	}
	if nativeBoolean && isFalsyBooleanLiteral(value) {
		return true
	}
	return value.Kind == ast.KindNullKeyword ||
		ast.IsVoidExpression(value) ||
		(typeChecker != nil && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker))
}

// position is the 1-based line and column of the start of the node.
func position(sourceFile *ast.SourceFile, node *ast.Node) (line int, column int) {
	zeroBasedLine, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
	return zeroBasedLine + 1, character + 1
}

// Only these rules inspect explicit attributes on spread elements. Keep the last
// property assignment, or nil where a later spread could change a value.
func spreadWrites(nodes []*ast.Node, typeChecker *checker.Checker) map[string]*ast.Node {
	writes := map[string]*ast.Node{}
	unknown := func() {
		// A written role typo is still worth reporting unless a later role replaces it.
		writes["tabindex"], writes["name"], writes["content"] = nil, nil, nil
	}
	for _, node := range nodes {
		if ast.IsJsxAttribute(node) {
			if ast.IsIdentifier(node.Name()) {
				delete(writes, htmlAttributeName(node.Name().Text()))
			}
			continue
		}
		if !ast.IsJsxSpreadAttribute(node) {
			continue
		}
		spread := skipOuterExpressions(node.Expression())
		if !ast.IsObjectLiteralExpression(spread) {
			if !isInertValue(spread, typeChecker) && !ast.IsVoidExpression(spread) {
				unknown()
			}
			continue
		}
		for _, property := range spread.Properties() {
			key, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if !known {
				unknown()
				continue
			}
			switch name := htmlAttributeName(key); name {
			case "role", "tabindex", "name", "content":
				writes[name] = property
			}
		}
	}
	return writes
}

func applySpreadOverrides(sourceFile *ast.SourceFile, attributes []*template.MarkupAttribute, writes map[string]*ast.Node) []*template.MarkupAttribute {
	explicit := &template.MarkupElement{Attributes: attributes}
	for _, name := range []string{"role", "tabindex", "name", "content"} {
		property, replaced := writes[name]
		if !replaced {
			continue
		}
		attribute := template.AttributeNamed(explicit, name)
		if attribute != nil {
			attribute.Value = template.MarkupAttributeValue{Kind: template.MarkupValueDynamic}
		}
		if property == nil || !ast.IsPropertyAssignment(property) {
			continue
		}
		text, literal := staticExpressionText(skipOuterExpressions(property.Initializer()))
		if !literal {
			continue
		}
		if attribute == nil {
			attribute = &template.MarkupAttribute{Name: name}
			attributes = append(attributes, attribute)
		}
		attribute.Value = template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: text}
		attribute.Line, attribute.Column = position(sourceFile, property.Name())
	}
	return attributes
}

func translateAttributes(
	sourceFile *ast.SourceFile,
	attributeNodes []*ast.Node,
	children []*ast.Node,
	typeChecker *checker.Checker,
) (attributes []*template.MarkupAttribute, hasSpreadAttributes bool) {
	attributes = []*template.MarkupAttribute{}
	for _, attribute := range attributeNodes {
		if !ast.IsJsxAttribute(attribute) {
			hasSpreadAttributes = true
			continue
		}
		writtenName := tsx.Text(sourceFile, attribute.Name())
		if writtenName == "children" && hasWrittenChildren(children) {
			continue
		}
		name := htmlAttributeName(writtenName)
		activationHandler := name == "onclick" || template.KeyboardHandlerNames.Has(name)
		if (activationHandler || omittableProps[name]) && isOmittedJsxAttribute(attribute, name, typeChecker) {
			continue
		}
		preventsDefault := false
		if activationHandler {
			handler := activationHandlerNode(attribute, name, typeChecker)
			effect := handlerEffectOf(handler, typeChecker, name != "onclick")
			// Stopping propagation does not prevent an untyped form button from submitting.
			if name == "onclick" && effect == effectInert {
				line, column := position(sourceFile, attribute.Name())
				attributes = append(attributes, &template.MarkupAttribute{
					Name:          name,
					Value:         template.MarkupAttributeValue{Kind: template.MarkupValueDynamic},
					NonActivating: true,
					Line:          line,
					Column:        column,
				})
			}
			if effect != effectActivates {
				continue
			}
			preventsDefault = name == "onclick" && cancelsDefaultFirst(attribute, handler, typeChecker)
		}
		capturePhase := name == "onclick" && strings.HasSuffix(writtenName, "Capture")
		line, column := position(sourceFile, attribute.Name())
		attributes = append(attributes, &template.MarkupAttribute{
			Name:                name,
			Value:               attributeValue(attribute, name),
			PreventsDefault:     preventsDefault,
			CapturePhase:        capturePhase,
			HandlerText:         handlerText(sourceFile, attribute, name),
			ForwardsParentClick: name == "onclick" && buttonForwardsParentClick(attribute, typeChecker),
			Line:                line,
			Column:              column,
		})
	}
	if hasSpreadAttributes {
		attributes = applySpreadOverrides(sourceFile, attributes, spreadWrites(attributeNodes, typeChecker))
	}
	return attributes, hasSpreadAttributes
}

func handlerText(sourceFile *ast.SourceFile, attribute *ast.Node, name string) string {
	initializer := attribute.AsJsxAttribute().Initializer
	if !strings.HasPrefix(name, "on") || initializer == nil || !ast.IsJsxExpression(initializer) || initializer.Expression() == nil {
		return ""
	}
	return tsx.Text(sourceFile, unwrapExpression(initializer.Expression()))
}

// Nullish values and booleans render no text as JSX children. Zero is a rendered number.
func renderedChildText(child *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if ast.IsJsxText(child) {
		return jsxTextValue(child), true
	}
	if !ast.IsJsxExpression(child) {
		return "", false
	}
	expression := child.AsJsxExpression().Expression
	if expression == nil {
		return "", true
	}
	value := skipOuterExpressions(expression)
	switch value.Kind {
	case ast.KindNullKeyword, ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindVoidExpression:
		return "", true
	}
	if typeChecker != nil && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return "", true
	}
	return staticExpressionText(value)
}

// Join the literal expressions and plain JSX text directly inside an element. The second result is false where the TS
// returns undefined.
func staticChildText(children []*ast.Node, typeChecker *checker.Checker) (string, bool) {
	if len(children) == 1 {
		return renderedChildText(children[0], typeChecker)
	}
	var text strings.Builder
	for _, child := range children {
		literal, isStatic := renderedChildText(child, typeChecker)
		if !isStatic {
			return "", false
		}
		text.WriteString(literal)
	}
	return text.String(), true
}

func childMaySupplyText(child *ast.Node, typeChecker *checker.Checker) bool {
	literal, isStatic := renderedChildText(child, typeChecker)
	if isStatic {
		return jskit.Trim(literal) != ""
	}
	return !isElementNode(child)
}

var transparentContainers = map[string]bool{
	"article": true, "aside": true, "div": true, "footer": true, "header": true, "main": true, "nav": true,
	"section": true,
}

// directChildExpression returns nil for undefined.
func directChildExpression(container *ast.Node) *ast.Node {
	var expression *ast.Node
	for _, child := range container.Children().Nodes {
		if ast.IsJsxText(child) && jskit.Trim(jsxTextValue(child)) == "" {
			continue
		}
		if expression != nil || !ast.IsJsxExpression(child) || child.AsJsxExpression().Expression == nil ||
			child.AsJsxExpression().DotDotDotToken != nil {
			return nil
		}
		expression = unwrapExpression(child.AsJsxExpression().Expression)
	}
	return expression
}

func isChildrenReference(expression *ast.Node, parameter *ast.Node, typeChecker *checker.Checker) bool {
	parameterName := parameter.Name()
	if ast.IsIdentifier(parameterName) {
		return ast.IsPropertyAccessExpression(expression) &&
			expression.QuestionDotToken() == nil &&
			expression.Name().Text() == "children" &&
			astkit.ValueDeclaration(tsx.Unreparse(expression.Expression()), typeChecker) == parameter
	}
	if !ast.IsObjectBindingPattern(parameterName) || !ast.IsIdentifier(expression) {
		return false
	}
	elements := parameterName.Elements()
	if len(elements) != 1 {
		return false
	}
	binding := elements[0]
	bindingElement := binding.AsBindingElement()
	if bindingElement.DotDotDotToken != nil || bindingElement.Initializer != nil || !ast.IsIdentifier(binding.Name()) {
		return false
	}
	propertyName := bindingElement.PropertyName
	if propertyName == nil {
		propertyName = binding.Name()
	}
	return nodeText(propertyName) == "children" && astkit.ValueDeclaration(expression, typeChecker) == binding
}

func passesChildrenThrough(opening *ast.Node, typeChecker *checker.Checker) bool {
	tagName := opening.TagName()
	if typeChecker == nil || !ast.IsIdentifier(tagName) || template.IntrinsicTagPattern.Test(tagName.Text()) ||
		len(jsxProperties(opening)) > 0 {
		return false
	}
	declaration := astkit.ValueDeclaration(tagName, typeChecker)
	if declaration == nil ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(tagName) ||
		!ast.IsVariableDeclaration(declaration) ||
		!hasConstFlag(declaration) ||
		declaration.Initializer() == nil {
		return false
	}
	initializer := unwrapExpression(declaration.Initializer())
	if !ast.IsArrowFunction(initializer) && !ast.IsFunctionExpression(initializer) {
		return false
	}
	if initializer.BodyData().AsteriskToken != nil || ast.HasSyntacticModifier(initializer, ast.ModifierFlagsAsync) {
		return false
	}
	parameters := tsx.Parameters(initializer)
	if len(parameters) != 1 {
		return false
	}
	parameter := parameters[0]
	if parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	container := returnedJSXElement(initializer)
	if container == nil {
		return false
	}
	wrapper := container.AsJsxElement().OpeningElement
	if !ast.IsIdentifier(wrapper.TagName()) || !transparentContainers[wrapper.TagName().Text()] ||
		len(jsxProperties(wrapper)) > 0 {
		return false
	}
	expression := directChildExpression(container)
	return expression != nil && isChildrenReference(expression, parameter, typeChecker)
}

func returnedJSXElement(function *ast.Node) *ast.Node {
	returned := function.Body()
	if returned != nil && ast.IsBlock(returned) {
		statements := tsx.Statements(returned)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
			return nil
		}
		returned = statements[0].AsReturnStatement().Expression
	}
	if returned == nil {
		return nil
	}
	element := unwrapExpression(returned)
	if !ast.IsJsxElement(element) {
		return nil
	}
	return element
}

// React ignores a children prop when JSX supplies children, including an explicit null.
func hasWrittenChildren(children []*ast.Node) bool {
	for _, child := range children {
		if ast.IsJsxExpression(child) && child.AsJsxExpression().Expression == nil {
			continue
		}
		if ast.IsJsxText(child) {
			// Multiline indentation disappears, but a single inline space is a real child.
			text := jsxTextValue(child)
			if text == "" || strings.ContainsAny(text, "\r\n") && strings.Trim(text, " \t\r\n") == "" {
				continue
			}
		}
		return true
	}
	return false
}

func translateElement(
	sink *elementSink,
	node *ast.Node,
	isConditional bool,
	isTemplate bool,
) *template.MarkupElement {
	sourceFile, typeChecker := sink.sourceFile, sink.checker
	opening := jsxOpening(node)
	children := []*ast.Node{}
	if ast.IsJsxElement(node) {
		children = node.Children().Nodes
	}
	writtenName := tsx.Text(sourceFile, opening.TagName())
	// The one place a component becomes its native element, so every rule reads the mapped tag and its props.
	tagName := writtenName
	if mapped, isMapped := sink.componentElements[writtenName]; isMapped {
		tagName = mapped
	}
	attributes, hasSpreadAttributes := translateAttributes(sourceFile, jsxProperties(opening), children, typeChecker)
	nested := []*template.MarkupElement{}
	nestedSink := &elementSink{
		sourceFile: sourceFile, into: &nested, checker: typeChecker, componentElements: sink.componentElements,
		renderSlots:    sink.renderSlots,
		inClickWrapper: sink.inClickWrapper || clickWrapperTags[tagName] && slices.ContainsFunc(attributes, isClickAttribute),
	}
	for _, prop := range jsxProperties(opening) {
		start := len(nested)
		collectElements(nestedSink, prop, true, true)
		if start == len(nested) || !template.IntrinsicTagPattern.Test(writtenName) {
			continue
		}
		if ast.IsJsxAttribute(prop) && tsx.Text(sourceFile, prop.Name()) == "children" && !hasWrittenChildren(children) {
			continue
		}
		for index := start; index < len(nested); index++ {
			nested[index].IsNativePropValue = true
		}
	}
	firstChildIndex := len(nested)
	for _, child := range children {
		collectElements(nestedSink, child, false, false)
	}
	var staticText *string
	if tagName == "a" || tagName == "title" {
		if text, isStatic := staticChildText(children, typeChecker); isStatic {
			staticText = &text
		}
	}
	hasClickAttribute := slices.ContainsFunc(attributes, isClickAttribute)
	repeatsState := typeChecker != nil &&
		(tagName == "div" || tagName == "span") &&
		ast.IsJsxElement(node) &&
		len(attributes) == 2 &&
		hasClickAttribute &&
		repeatsChildStateChange(node, typeChecker)
	repeatsFocusState := typeChecker != nil &&
		(tagName == "div" || tagName == "span") &&
		ast.IsJsxElement(node) &&
		hasClickAttribute &&
		inputRepeatsClick(node, typeChecker)
	onlyElements := textTrackedTags[tagName] && !(writtenName == "button" && ast.IsJsxSelfClosingElement(node) &&
		wordpressButtonText(node, typeChecker))
	if onlyElements {
		onlyElements = !slices.ContainsFunc(children, func(child *ast.Node) bool {
			return childMaySupplyText(child, typeChecker)
		})
	}
	line, column := position(sourceFile, opening)
	element := &template.MarkupElement{
		TagName:                tagName,
		IsIntrinsic:            template.IntrinsicTagPattern.Test(tagName),
		FocusRepeatsClick:      !repeatsState && repeatsFocusState,
		PassesChildrenThrough:  ast.IsJsxOpeningElement(opening) && passesChildrenThrough(opening, typeChecker),
		Attributes:             attributes,
		HasSpreadAttributes:    hasSpreadAttributes,
		StaticText:             staticText,
		HasOnlyElementChildren: onlyElements,
		IsConditional:          isConditional,
		RendersAsWritten:       isConditional && !isTemplate,
		Children:               nested,
		Line:                   line,
		Column:                 column,
	}
	if tagName == "title" && template.MaySupplyName(element, "children") {
		element.StaticText = nil
	}
	if sink.inClickWrapper && !element.IsIntrinsic {
		element.RendersNativeButton = !hasSpreadAttributes && rendersNativeButton(opening.TagName(), typeChecker) ||
			rendersForwardingButton(opening, typeChecker)
	}
	if tagName == "audio" && ast.IsJsxSelfClosingElement(opening) && template.HasAttribute(element, "autoplay") &&
		!hasSpreadAttributes && !template.HasAttribute(element, "src") && !template.HasAttribute(element, "srcobject") {
		element.PlaybackChoice = audioPlaybackChoice(sourceFile, opening)
	}
	if repeatsState && firstChildIndex < len(nested) {
		element.RepeatedStateChild = nested[firstChildIndex]
	}
	return element
}

// Where collected elements go: the file being read, the list they are appended to, and the optional type checker.
type elementSink struct {
	sourceFile        *ast.SourceFile
	into              *[]*template.MarkupElement
	checker           *checker.Checker
	componentElements componentElements
	// renderSlots stands for renderSlotFactoriesByFile of the TS, which is keyed on the source file; one sink tree
	// reads one file, so the cache lives with the document.
	renderSlots *renderSlotCache
	// inClickWrapper: an enclosing div or the like has a click handler, so its components are worth reading.
	inClickWrapper bool
}

// The branches of `a ? <X /> : <Y />` and the right side of `a && <X />` may not render, and the two branches never
// render together.
func collectConditionalElements(sink *elementSink, node *ast.Node, isConditional bool, isTemplate bool) bool {
	if ast.IsConditionalExpression(node) {
		conditional := node.AsConditionalExpression()
		collectElements(sink, conditional.Condition, isConditional, isTemplate)
		collectElements(sink, conditional.WhenTrue, true, isTemplate)
		collectElements(sink, conditional.WhenFalse, true, isTemplate)
		return true
	}
	if ast.IsBinaryExpression(node) && isLogicalOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		binary := node.AsBinaryExpression()
		collectElements(sink, binary.Left, isConditional, isTemplate)
		collectElements(sink, binary.Right, true, isTemplate)
		return true
	}
	return false
}

// isLogicalOperator is `logicalOperators.has(kind)`.
func isLogicalOperator(kind ast.Kind) bool {
	return kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken || kind == ast.KindQuestionQuestionToken
}

// A Base UI style `render` prop takes an element template that the component fills with its own children and label,
// whether it is written as `render={<button />}`, as `{ render: <button /> }` in story args, or returned by a local
// function called as `render={owner()}`. Like any element passed as a prop, it renders only if the recipient uses it.
const renderSlotProp = "render"

// renderSlotCache holds the names of renderSlotFactoryNames, computed on first use.
type renderSlotCache struct {
	computed bool
	names    map[string]bool
}

func renderSlotFactoryNames(sourceFile *ast.SourceFile, cache *renderSlotCache) map[string]bool {
	if cache.computed {
		return cache.names
	}
	names := map[string]bool{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsJsxAttribute(node) && tsx.Text(sourceFile, node.Name()) == renderSlotProp {
			initializer := node.AsJsxAttribute().Initializer
			if initializer != nil && ast.IsJsxExpression(initializer) && initializer.AsJsxExpression().Expression != nil {
				call := unwrapExpression(initializer.AsJsxExpression().Expression)
				if ast.IsCallExpression(call) && ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
					names[tsx.Unreparse(call.Expression()).Text()] = true
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	if strings.Contains(sourceFile.Text(), renderSlotProp+"=") {
		visit(sourceFile.AsNode())
	}
	cache.computed = true
	cache.names = names
	return names
}

func isRenderSlotFactory(sourceFile *ast.SourceFile, cache *renderSlotCache, node *ast.Node) bool {
	isFunctionVariable := false
	if ast.IsVariableDeclaration(node) && node.Initializer() != nil {
		initializer := tsx.Unreparse(node.Initializer())
		isFunctionVariable = ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)
	}
	if !isFunctionVariable && !ast.IsFunctionDeclaration(node) {
		return false
	}
	name := node.Name()
	return name != nil && ast.IsIdentifier(name) && renderSlotFactoryNames(sourceFile, cache)[name.Text()]
}

// A default button passed straight to a component's render slot can receive
// that component's children. A default returned on its own still needs a name.
func forwardedRenderButton(binding *ast.Node) bool {
	button := binding.AsBindingElement().Initializer
	if binding.AsBindingElement().PropertyName != nil || button == nil || !ast.IsJsxSelfClosingElement(button) ||
		nodeText(button.TagName()) != "button" || !ast.IsObjectBindingPattern(binding.Parent) {
		return false
	}
	parameter := binding.Parent.Parent
	if !ast.IsParameterDeclaration(parameter) || !(ast.IsFunctionDeclaration(parameter.Parent) || ast.IsArrowFunction(parameter.Parent)) {
		return false
	}
	component := returnedJSXElement(parameter.Parent)
	return component != nil && receivesRenderButton(component.AsJsxElement().OpeningElement) &&
		slices.ContainsFunc(component.Children().Nodes, renderSlotContent)
}

func renderSlotContent(child *ast.Node) bool {
	if ast.IsJsxText(child) {
		return childMaySupplyText(child, nil)
	}
	if !ast.IsJsxElement(child) || !visibleRenderComponent(child) {
		return false
	}
	return slices.ContainsFunc(child.Children().Nodes, func(nested *ast.Node) bool {
		return ast.IsJsxText(nested) && childMaySupplyText(nested, nil) || isElementNode(nested) && visibleRenderComponent(nested)
	})
}

func visibleRenderComponent(element *ast.Node) bool {
	opening := jsxOpening(element)
	tag := opening.TagName()
	if !ast.IsIdentifier(tag) || template.IntrinsicTagPattern.Test(tag.Text()) {
		return false
	}
	return !slices.ContainsFunc(jsxProperties(opening), func(attribute *ast.Node) bool {
		return ast.IsJsxAttribute(attribute) && nodeText(attribute.Name()) == "aria-hidden"
	})
}

func receivesRenderButton(opening *ast.Node) bool {
	tag := opening.TagName()
	properties := jsxProperties(opening)
	if !ast.IsIdentifier(tag) || template.IntrinsicTagPattern.Test(tag.Text()) || len(properties) == 0 {
		return false
	}
	// A later spread could replace the forwarded render prop.
	last := properties[len(properties)-1]
	if !ast.IsJsxAttribute(last) || nodeText(last.Name()) != renderSlotProp {
		return false
	}
	value := last.AsJsxAttribute().Initializer
	if value == nil || !ast.IsJsxExpression(value) {
		return false
	}
	expression := value.AsJsxExpression().Expression
	return expression != nil && ast.IsIdentifier(expression) && expression.Text() == renderSlotProp
}

func isRenderSlotValue(sourceFile *ast.SourceFile, cache *renderSlotCache, node *ast.Node) bool {
	if ast.IsBindingElement(node) {
		name := node.Name()
		return name != nil && ast.IsIdentifier(name) && name.Text() == renderSlotProp && forwardedRenderButton(node)
	}
	if ast.IsPropertyAssignment(node) {
		name := node.Name()
		return (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) && name.Text() == renderSlotProp
	}
	return isRenderSlotFactory(sourceFile, cache, node)
}

// A list-mapping callback, as in `items.map((item) => <li />)`, returns its elements as written; any other function in a
// JSX expression, such as a function child or a callback handed to an unknown helper, may be a render prop whose
// recipient fills in what it returns.
func isListMappingCallback(node *ast.Node) bool {
	call := tsx.Parent(node)
	if !ast.IsCallExpression(call) {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || arguments[0] != node || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return false
	}
	methodName := tsx.Unreparse(call.Expression()).Name().Text()
	return methodName == "map" || methodName == "flatMap"
}

// Fragments and expression wrappers are transparent: the elements inside them belong to the nearest enclosing element.
func collectElements(sink *elementSink, node *ast.Node, isConditional bool, isTemplate bool) {
	sourceFile := sink.sourceFile
	if isElementNode(node) {
		*sink.into = append(*sink.into, translateElement(sink, node, isConditional, isTemplate))
		return
	}
	if collectConditionalElements(sink, node, isConditional, isTemplate) {
		return
	}
	// A function produced inside a JSX expression may be called zero times, even when its enclosing element renders.
	isJsxCallback := (ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)) &&
		tsx.FindAncestor(node, ast.IsJsxExpression) != nil
	isRenderSlot := isRenderSlotValue(sourceFile, sink.renderSlots, node)
	childIsConditional := isConditional || isJsxCallback || isRenderSlot
	childIsTemplate := isTemplate || isRenderSlot || (isJsxCallback && !isListMappingCallback(node))
	tsx.ForEachChild(node, func(child *ast.Node) {
		collectElements(sink, child, childIsConditional, childIsTemplate)
	})
}

func importsImageResponse(statement *ast.Node) bool {
	if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) || statement.ModuleSpecifier().Text() != "next/og" {
		return false
	}
	clause := statement.ImportClause()
	if clause == nil || clause.IsTypeOnly() {
		return false
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings == nil || !ast.IsNamedImports(bindings) {
		return false
	}
	for _, binding := range bindings.Elements() {
		if !binding.IsTypeOnly() && binding.PropertyName() == nil && binding.Name().Text() == "ImageResponse" {
			return true
		}
	}
	return false
}

// A file can export a regular component alongside an image. Require a
// single JSX root passed directly to the framework's image constructor.
func nextImageResponse(file string, source *ast.SourceFile) bool {
	if !strings.HasSuffix(file, "-image.tsx") && !strings.HasSuffix(file, "-image.jsx") {
		return false
	}
	switch file[strings.LastIndexAny(file, `/\`)+1:] {
	case "opengraph-image.tsx", "opengraph-image.jsx", "twitter-image.tsx", "twitter-image.jsx":
	default:
		return false
	}
	// An additional declaration or parameter could shadow the import.
	if strings.Count(source.Text(), "ImageResponse") != 2 {
		return false
	}
	imported := false
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !imported {
			imported = importsImageResponse(statement)
			continue
		}
		if !ast.IsFunctionDeclaration(statement) || !tsx.HasModifier(statement, ast.KindDefaultKeyword) || statement.Body() == nil {
			continue
		}
		body := tsx.Statements(statement.Body())
		if len(body) == 0 || !ast.IsReturnStatement(body[len(body)-1]) {
			return false
		}
		result := tsx.SkipParentheses(body[len(body)-1].Expression())
		if result == nil || !ast.IsNewExpression(result) || !ast.IsIdentifier(result.Expression()) || result.Expression().Text() != "ImageResponse" {
			return false
		}
		args := tsx.Arguments(result)
		return len(args) > 0 && isElementNode(tsx.SkipParentheses(args[0]))
	}
	return false
}

// jsxDocument: checker and componentElements may be nil (the optional parameters).
func jsxDocument(
	sourceFile *ast.SourceFile,
	file string,
	typeChecker *checker.Checker,
	componentElements componentElements,
) *template.MarkupDocument {
	roots := []*template.MarkupElement{}
	collectElements(&elementSink{
		sourceFile: sourceFile, into: &roots, checker: typeChecker, componentElements: componentElements,
		renderSlots: &renderSlotCache{},
	}, sourceFile.AsNode(), false, false)
	return &template.MarkupDocument{
		File: file, SourcePath: sourceFile.FileName(), Roots: roots, Text: sourceFile.Text(),
		ImageResponse: len(roots) == 1 && nextImageResponse(file, sourceFile),
	}
}

func init() {
	rule.Register(rule.Entry{
		Hook:  a11y.HookDocuments,
		Name:  "jsx-elements#jsxDocument",
		Unit:  unitID,
		Rules: []string{},
		Guard: a11y.HasJsx,
		File: func(context *rule.Context) {
			a11y.AddDocument(context, jsxDocument(context.File, a11y.RelativeFile(context), context.Checker,
				componentElementsOf(context.Scan.Policy)))
		},
	})
}
