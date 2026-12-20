// Port of lib/security/exposure/message-effects.ts.
package exposurefrontend

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maximumAdvisoryPixels = 4096

var diagnosticMethods = map[string]bool{"debug": true, "info": true, "log": true, "warn": true, "error": true}

// Embedded widgets accept resize, scroll and readiness messages from any host page; these effects reach no
// privileged action, navigation or HTML sink.
var styleDimensions = map[string]bool{"height": true, "width": true, "minHeight": true, "maxHeight": true, "minWidth": true, "maxWidth": true}
var viewportMethods = map[string]bool{"scrollIntoView": true, "scrollTo": true, "scrollBy": true, "focus": true, "blur": true}
var stateSetter = jsre.MustCompile(`^set[A-Z]`, "")
var layoutState = jsre.MustCompile(`(?:Height|Width|Size|Dimensions?|Scroll\w*|Loading|Loaded|Ready|Open|Opened|Visible|Visibility)$`, "")
var pureMethods = map[string]bool{
	"toISOString": true,
	"toString":    true,
	"toFixed":     true,
	"slice":       true,
	"trim":        true,
	"stringify":   true,
	"round":       true,
	"floor":       true,
	"ceil":        true,
	"min":         true,
	"max":         true,
}
var pureGlobals = map[string]bool{"Number": true, "String": true, "Boolean": true, "Date": true}

var bundledLibraryName = jsre.MustCompile(`^lib\.[^/]*\.d\.ts$`, "")

// isDefaultLibrary is isDefaultLibrary(checker, sourceFile) of lib/shared/analysis/compiler.ts, which recognizes the
// bundled lib files by location. The signatures of this file carry no rule.Context, which
// reportcontextunit.IsDefaultLibrary needs for the program's lib file set.
// TODO(F-scan-program): a Checker method answering from the program's lib files.
func isDefaultLibrary(_ *checker.Checker, sourceFile *ast.SourceFile) bool {
	folder := bundled.LibPath() + "/"
	fileName := sourceFile.FileName()
	return strings.HasPrefix(fileName, folder) && bundledLibraryName.Test(fileName[len(folder):])
}

// MessageAdvisory is the `{ advisory?: string }` result.
type MessageAdvisory struct {
	Advisory *string
}

func defaultGlobal(node *ast.Node, name string, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(node) || node.Text() != name {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if isDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

type memberAccess struct {
	name     string
	receiver *ast.Node
}

func member(node *ast.Node) *memberAccess {
	if node == nil || (!ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node)) {
		return nil
	}
	name, ok := coresyntaxast.StaticMemberName(node)
	if !ok {
		return nil
	}
	return &memberAccess{name: name, receiver: node.Expression()}
}

func mathArguments(node *ast.Node, name string, typeChecker *checker.Checker) []*ast.Node {
	call := ast.SkipOuterExpressions(node, ast.OEKAll)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 2 {
		return nil
	}
	method := member(call.Expression())
	if method != nil && method.name == name && defaultGlobal(method.receiver, "Math", typeChecker) {
		return tsx.Arguments(call)
	}
	return nil
}

func dimensionInput(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if !ast.IsTemplateExpression(value) {
		return nil
	}
	template := value.AsTemplateExpression()
	if template.Head.Text() != "" || len(template.TemplateSpans.Nodes) != 1 {
		return nil
	}
	span := template.TemplateSpans.Nodes[0].AsTemplateSpan()
	if span.Literal.Text() != "px" {
		return nil
	}
	upper := mathArguments(span.Expression, "min", typeChecker)
	if upper == nil {
		return nil
	}
	capNode, lower := upper[0], upper[1]
	if !ast.IsNumericLiteral(capNode) {
		return nil
	}
	if capValue, ok := jskit.ToNumber(capNode.Text()); !ok || !(capValue <= maximumAdvisoryPixels) {
		return nil
	}
	minimum := mathArguments(lower, "max", typeChecker)
	if minimum == nil {
		return nil
	}
	floor, conversion := minimum[0], minimum[1]
	if !ast.IsNumericLiteral(floor) {
		return nil
	}
	if floorValue, ok := jskit.ToNumber(floor.Text()); !ok || floorValue != 0 || !ast.IsCallExpression(conversion) {
		return nil
	}
	conversionArguments := tsx.Arguments(conversion)
	if len(conversionArguments) == 1 && defaultGlobal(conversion.Expression(), "Number", typeChecker) {
		return conversionArguments[0]
	}
	return nil
}

func iframeDimension(node *ast.Node, typeChecker *checker.Checker) bool {
	dimension := member(node)
	if dimension == nil || (dimension.name != "height" && dimension.name != "width") {
		return false
	}
	style := member(dimension.receiver)
	if style == nil || style.name != "style" || !ast.IsIdentifier(style.receiver) {
		return false
	}
	symbol := typeChecker.GetTypeAtLocation(style.receiver).Symbol()
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		name := securitybindings.DeclaredNameOf(declaration)
		if name != nil && *name == "HTMLIFrameElement" && isDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

func recordDataBinding(pattern *ast.Node, typeChecker *checker.Checker, values map[*ast.Symbol]bool) bool {
	// Restrict this to a single static data property. Defaults and other reads may have their own effects.
	if len(pattern.Elements()) != 1 {
		return false
	}
	property := pattern.Elements()[0]
	name := property.PropertyNameOrName()
	if property.Initializer() != nil || property.AsBindingElement().DotDotDotToken != nil || !ast.IsIdentifier(property.Name()) {
		return false
	}
	if !(ast.IsIdentifier(name) || ast.IsStringLiteral(name)) || name.Text() != "data" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(property.Name())
	if symbol == nil {
		return false
	}
	values[symbol] = true
	return true
}

func messageEffectAdvisory(handler *ast.Node, typeChecker *checker.Checker) *string {
	body := securitybindings.BodyOf(handler)
	parameters := tsx.Parameters(handler)
	if body == nil || len(parameters) != 1 {
		return nil
	}
	parameter := parameters[0]
	if parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return nil
	}

	dataBindings := map[*ast.Symbol]bool{}
	pixelBindings := map[*ast.Symbol]bool{}
	var event *ast.Symbol
	if ast.IsIdentifier(parameter.Name()) {
		event = typeChecker.GetSymbolAtLocation(parameter.Name())
	}
	if event == nil && (!ast.IsObjectBindingPattern(parameter.Name()) || !recordDataBinding(parameter.Name(), typeChecker, dataBindings)) {
		return nil
	}

	logs := false
	resizes := false
	widget := false

	isEvent := func(node *ast.Node) bool {
		return event != nil && ast.IsIdentifier(node) && typeChecker.GetSymbolAtLocation(node) == event
	}

	var isMessageData func(node *ast.Node) bool
	isMessageData = func(node *ast.Node) bool {
		value := ast.SkipOuterExpressions(node, ast.OEKAll)
		if ast.IsIdentifier(value) {
			symbol := typeChecker.GetSymbolAtLocation(value)
			return symbol != nil && dataBindings[symbol]
		}
		access := member(value)
		return access != nil && ((access.name == "data" && isEvent(access.receiver)) || isMessageData(access.receiver))
	}

	var isReadOnlyValue func(node *ast.Node) bool
	isReadOnlyValue = func(node *ast.Node) bool {
		value := ast.SkipOuterExpressions(node, ast.OEKAll)
		switch value.Kind {
		case ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
			return true
		}
		if ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) {
			return true
		}
		if ast.IsTypeOfExpression(value) {
			return isMessageData(value.Expression())
		}
		if ast.IsBinaryExpression(value) {
			binary := value.AsBinaryExpression()
			operator := binary.OperatorToken.Kind
			return (operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindExclamationEqualsEqualsToken) &&
				isReadOnlyValue(binary.Left) &&
				isReadOnlyValue(binary.Right)
		}
		return isMessageData(value)
	}

	isBoundedSize := func(node *ast.Node) bool {
		value := ast.SkipOuterExpressions(node, ast.OEKAll)
		if ast.IsIdentifier(value) {
			symbol := typeChecker.GetSymbolAtLocation(value)
			return symbol != nil && pixelBindings[symbol]
		}
		input := dimensionInput(value, typeChecker)
		return input != nil && isReadOnlyValue(input)
	}

	// No assignment, update or call beyond pure built-ins; an updater callback passed to a setter must be pure too.
	var isPure func(node *ast.Node) bool
	isPure = func(node *ast.Node) bool {
		if ast.IsBinaryExpression(node) {
			operator := node.AsBinaryExpression().OperatorToken.Kind
			if operator >= ast.KindFirstAssignment && operator <= ast.KindLastAssignment {
				return false
			}
		}
		if ast.IsPrefixUnaryExpression(node) {
			operator := node.AsPrefixUnaryExpression().Operator
			if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
				return false
			}
		}
		if ast.IsPostfixUnaryExpression(node) {
			operator := node.AsPostfixUnaryExpression().Operator
			if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
				return false
			}
		}
		if ast.IsDeleteExpression(node) || ast.IsAwaitExpression(node) || ast.IsTaggedTemplateExpression(node) {
			return false
		}
		if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
			callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
			method := member(callee)
			var pure bool
			if method != nil {
				pure = pureMethods[method.name]
			} else {
				pure = ast.IsIdentifier(callee) && pureGlobals[callee.Text()] && defaultGlobal(callee, callee.Text(), typeChecker)
			}
			if !pure {
				return false
			}
		}
		return !tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return !isPure(child) })
	}

	var readsData func(node *ast.Node) bool
	readsData = func(node *ast.Node) bool {
		if ast.IsExpression(node) && isMessageData(node) {
			return true
		}
		return tsx.ForEachChildUntil(node, readsData)
	}

	// A state setter for layout or loading state, or a scroll or focus call that takes no message data. A setter
	// that collects messages grows without bound, so it is not a widget effect.
	widgetCall := func(call *ast.Node) bool {
		if !ast.IsCallExpression(call) {
			return false
		}
		for _, argument := range tsx.Arguments(call) {
			if !isPure(argument) {
				return false
			}
		}
		callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
		if ast.IsIdentifier(callee) && stateSetter.Test(callee.Text()) {
			return layoutState.Test(callee.Text())
		}
		method := member(callee)
		return method != nil && viewportMethods[method.name] && !readsData(call)
	}

	isStyleDimension := func(node *ast.Node) bool {
		dimension := member(node)
		if dimension == nil || !styleDimensions[dimension.name] {
			return false
		}
		style := member(dimension.receiver)
		return style != nil && style.name == "style"
	}

	recordDeclaration := func(node *ast.Node) bool {
		if !ast.IsVariableDeclaration(node) || node.Initializer() == nil {
			return false
		}
		if ast.IsObjectBindingPattern(node.Name()) {
			return isEvent(node.Initializer()) && recordDataBinding(node.Name(), typeChecker, dataBindings)
		}
		if !ast.IsIdentifier(node.Name()) {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(node.Name())
		if symbol == nil {
			return false
		}
		if isBoundedSize(node.Initializer()) {
			pixelBindings[symbol] = true
			return true
		}
		if !isPure(node.Initializer()) {
			return false
		}
		// A value computed from the message is message data for every later check.
		if readsData(node.Initializer()) {
			dataBindings[symbol] = true
		}
		return true
	}

	advisoryExpression := func(node *ast.Node) bool {
		expression := ast.SkipOuterExpressions(node, ast.OEKAll)
		if ast.IsCallExpression(expression) {
			method := member(expression.Expression())
			if method != nil && diagnosticMethods[method.name] && defaultGlobal(method.receiver, "console", typeChecker) {
				readOnly := true
				for _, argument := range tsx.Arguments(expression) {
					if !isReadOnlyValue(argument) {
						readOnly = false
						break
					}
				}
				if readOnly {
					logs = true
					return true
				}
			}
			if !widgetCall(expression) {
				return false
			}
			widget = true
			return true
		}
		if !ast.IsBinaryExpression(expression) || expression.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			return false
		}
		binary := expression.AsBinaryExpression()
		if iframeDimension(binary.Left, typeChecker) && isBoundedSize(binary.Right) {
			resizes = true
			return true
		}
		if !isStyleDimension(binary.Left) || !isPure(binary.Right) {
			return false
		}
		widget = true
		return true
	}

	// Unknown statements and nested effects keep the existing default classification.
	var advisoryNode func(node *ast.Node) bool
	advisoryNode = func(node *ast.Node) bool {
		if ast.IsBlock(node) {
			for _, statement := range tsx.Statements(node) {
				if !advisoryNode(statement) {
					return false
				}
			}
			return true
		}
		if ast.IsIfStatement(node) {
			statement := node.AsIfStatement()
			return isReadOnlyValue(statement.Expression) &&
				advisoryNode(statement.ThenStatement) &&
				(statement.ElseStatement == nil || advisoryNode(statement.ElseStatement))
		}
		if ast.IsReturnStatement(node) {
			return node.AsReturnStatement().Expression == nil
		}
		if ast.IsVariableStatement(node) {
			declarationList := node.AsVariableStatement().DeclarationList
			if declarationList.Flags&ast.NodeFlagsConst == 0 {
				return false
			}
			for _, declaration := range declarationList.AsVariableDeclarationList().Declarations.Nodes {
				if !recordDeclaration(declaration) {
					return false
				}
			}
			return true
		}
		if ast.IsExpressionStatement(node) {
			return advisoryExpression(node.Expression())
		}
		return ast.IsExpression(node) && advisoryExpression(node)
	}

	if !advisoryNode(body) {
		return nil
	}
	var advisory string
	switch {
	case widget:
		advisory = "This listener only updates widget layout, scroll position or loading state, which reach no privileged action, navigation or HTML sink."
	case resizes && logs:
		advisory = "This listener only updates a bounded layout dimension and records diagnostic output."
	case resizes:
		advisory = "This listener only updates a bounded layout dimension."
	case logs:
		advisory = "This listener only records diagnostic output."
	default:
		return nil
	}
	return &advisory
}

func messageHandler(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	node := secexposure.UnwrapAwaited(expression)
	if ast.IsFunctionLike(node) {
		return node
	}
	symbolNode := node
	if ast.IsPropertyAccessExpression(node) {
		symbolNode = node.Name()
	}
	symbol := typeChecker.GetSymbolAtLocation(symbolNode)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	handler := declaration
	if ast.IsVariableDeclaration(declaration) {
		handler = secexposure.UnwrapAwaited(declaration.Initializer())
	}
	if handler != nil && ast.IsFunctionLike(handler) {
		return handler
	}
	return nil
}

func hasStableMessageHandler(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return true
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	return ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0
}

func bindingMembers(pattern *ast.Node) []string {
	file := ast.GetSourceFileOfNode(pattern)
	members := []string{}
	for _, element := range pattern.Elements() {
		members = append(members, tsx.Text(file, element.PropertyNameOrName()))
	}
	return members
}

// Members read from the event at one use, or ok false when the event itself escapes (passed on or
// aliased).
func membersUsed(use *ast.Node) (members []string, ok bool) {
	parent := tsx.Parent(use)
	// A computed key may name the sender check, so it falls through and counts as the event escaping.
	access := member(parent)
	if access != nil && access.receiver == use {
		return []string{access.name}, true
	}
	if ast.IsVariableDeclaration(parent) && ast.IsObjectBindingPattern(parent.Name()) {
		return bindingMembers(parent.Name()), true
	}
	return nil, false
}

func eventUses(handler *ast.Node, parameter *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	parameterSymbol := typeChecker.GetSymbolAtLocation(parameter.Name())
	uses := []*ast.Node{}
	body := securitybindings.BodyOf(handler)
	if body == nil {
		return uses
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && typeChecker.GetSymbolAtLocation(node) == parameterSymbol {
			uses = append(uses, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	kept := []*ast.Node{}
	for _, use := range uses {
		if use != parameter.Name() {
			kept = append(kept, use)
		}
	}
	return kept
}

func eventMembers(handler *ast.Node, typeChecker *checker.Checker, eventIndex int) (members []string, escapes bool) {
	parameters := tsx.Parameters(handler)
	if eventIndex >= len(parameters) {
		return []string{}, false
	}
	parameter := parameters[eventIndex]
	if ast.IsObjectBindingPattern(parameter.Name()) {
		return bindingMembers(parameter.Name()), false
	}
	members = []string{}
	for _, use := range eventUses(handler, parameter, typeChecker) {
		used, ok := membersUsed(use)
		if !ok {
			escapes = true
			continue
		}
		members = append(members, used...)
	}
	return members, escapes
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// A handler passes when it checks who sent the message (`origin` or `source`) or hands the event to
// another function. eventIndex is 0 when the TS call omits it.
func readsMessageWithoutSenderCheck(handler *ast.Node, typeChecker *checker.Checker, eventIndex int) bool {
	if securitybindings.BodyOf(handler) == nil {
		return false
	}
	members, escapes := eventMembers(handler, typeChecker, eventIndex)
	return containsString(members, "data") && !escapes && !containsString(members, "origin") && !containsString(members, "source")
}

func AssessMessageListener(expression *ast.Node, typeChecker *checker.Checker) *MessageAdvisory {
	handler := messageHandler(expression, typeChecker)
	if handler == nil || !readsMessageWithoutSenderCheck(handler, typeChecker, 0) {
		return nil
	}
	if hasStableMessageHandler(expression, typeChecker) {
		return &MessageAdvisory{Advisory: messageEffectAdvisory(handler, typeChecker)}
	}
	return &MessageAdvisory{}
}

// An Angular `@HostListener('window:message', [...])` method, given the parameter that receives the
// event. A method is never rebound, so its effects can be read like a stable listener's.
func AssessMessageMethod(handler *ast.Node, typeChecker *checker.Checker, eventIndex int) *MessageAdvisory {
	if !readsMessageWithoutSenderCheck(handler, typeChecker, eventIndex) {
		return nil
	}
	if eventIndex == 0 {
		return &MessageAdvisory{Advisory: messageEffectAdvisory(handler, typeChecker)}
	}
	return &MessageAdvisory{}
}
