// Port of lib/performance/frontend/jsx-element-perf.ts.
package frontendjsx

// Frontend rules that read one JSX element and its attributes:
// - frontend-render-blocking-script
// - react-unthrottled-input-fetch

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// `type` values that still run as a classic script; anything else (module, JSON, templates) never blocks parsing.
var classicScriptTypes = jskit.NewSet("", "text/javascript", "application/javascript")

// nextHeadExport is one entry of the TS Map NEXT_HEAD_EXPORTS.
type nextHeadExport struct {
	module   string
	exported string
}

// `next/head` exports its component as the default; `next/document` exports `Head`. The order is the Map's.
var nextHeadExports = []nextHeadExport{
	{"next/head", "default"},
	{"next/document", "Head"},
}

// Input types the user types into, one change event per keystroke. Checkboxes, radios, files and
// pickers change once per deliberate action.
var typedInputTypes = jskit.NewSet("text", "search", "email", "url", "tel", "number", "password")
var typedChangeEvents = jskit.NewSet("onChange", "onInput")

// React Native's `TextInput` fires both on every keystroke; `onEndEditing` and `onSubmitEditing` fire once.
var nativeTextChangeEvents = jskit.NewSet("onChange", "onChangeText")

// attributeNamed returns the JsxAttribute node, or nil for the TS undefined.
func attributeNamed(element *ast.Node, name string) *ast.Node {
	for _, attribute := range element.Attributes().Properties() {
		if ast.IsJsxAttribute(attribute) && ast.IsIdentifier(attribute.Name()) && attribute.Name().Text() == name {
			return attribute
		}
	}
	return nil
}

func hasSpread(element *ast.Node) bool {
	for _, attribute := range element.Attributes().Properties() {
		if ast.IsJsxSpreadAttribute(attribute) {
			return true
		}
	}
	return false
}

// `async`, `async=""` or any expression but a literal `false`: a computed `async={isProd}` may be set.
func mayBeSetFlag(attribute *ast.Node) bool {
	if attribute == nil {
		return false
	}
	value := attribute.Initializer()
	if value == nil || ast.IsStringLiteral(value) {
		return true
	}
	if !ast.IsJsxExpression(value) {
		return false
	}
	unwrapped := sharedmisc.UnwrapExpression(value.Expression())
	return unwrapped == nil || unwrapped.Kind != ast.KindFalseKeyword
}

// literalAttributeKind tells which of the three results of the TS literalAttribute an attribute gave.
type literalAttributeKind int

const (
	// literalAbsent is the TS undefined: the attribute is not there.
	literalAbsent literalAttributeKind = iota
	// literalText is the literal text of a string attribute.
	literalText
	// literalComputed is the TS null: the value is computed.
	literalComputed
)

// literalAttribute: absent when the attribute is absent, the literal text when it is a string, computed otherwise.
func literalAttribute(attribute *ast.Node) (string, literalAttributeKind) {
	if attribute == nil {
		return "", literalAbsent
	}
	value := attribute.Initializer()
	if value == nil {
		return "", literalText
	}
	if ast.IsStringLiteral(value) {
		return value.Text(), literalText
	}
	var expression *ast.Node
	if ast.IsJsxExpression(value) && value.Expression() != nil {
		expression = sharedmisc.UnwrapExpression(value.Expression())
	}
	if expression != nil && ast.IsStringLiteralLike(expression) {
		return expression.Text(), literalText
	}
	return "", literalComputed
}

// React omits `src={null}`, `src={undefined}` and an empty `src`, so no URL is fetched.
func hasScriptUrl(attribute *ast.Node) bool {
	if attribute == nil {
		return false
	}
	value := attribute.Initializer()
	if value == nil {
		return false
	}
	if ast.IsStringLiteral(value) {
		return jskit.Trim(value.Text()) != ""
	}
	var expression *ast.Node
	if ast.IsJsxExpression(value) && value.Expression() != nil {
		expression = sharedmisc.UnwrapExpression(value.Expression())
	}
	if expression == nil {
		return false
	}
	if ast.IsStringLiteralLike(expression) {
		return jskit.Trim(expression.Text()) != ""
	}
	if expression.Kind == ast.KindNullKeyword {
		return false
	}
	return !(ast.IsIdentifier(expression) && expression.Text() == "undefined")
}

// The element the script is rendered inside, skipping fragments, conditionals and other expressions.
func enclosingElementTag(element *ast.Node) *ast.Node {
	own := element
	if ast.IsJsxOpeningElement(element) {
		own = tsx.Parent(element)
	}
	for node := tsx.Parent(own); node != nil && !ast.IsFunctionLike(node) && !ast.IsSourceFile(node); node = tsx.Parent(node) {
		if ast.IsJsxElement(node) {
			return node.AsJsxElement().OpeningElement.TagName()
		}
	}
	return nil
}

func isDocumentHead(tag *ast.Node, typeChecker *checker.Checker) bool {
	if tag == nil || !(ast.IsIdentifier(tag) || ast.IsPropertyAccessExpression(tag)) {
		return false
	}
	if ast.IsIdentifier(tag) && tag.Text() == "head" {
		return true
	}
	for _, head := range nextHeadExports {
		if name, ok := collections.ImportedName(tag, typeChecker, []string{head.module}); ok && name == head.exported {
			return true
		}
	}
	return false
}

func requiresNonProduction(expression *ast.Node, typeChecker *checker.Checker) bool {
	condition := sharedmisc.UnwrapExpression(expression)
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator == ast.KindAmpersandAmpersandToken {
		return requiresNonProduction(binary.Left, typeChecker) || requiresNonProduction(binary.Right, typeChecker)
	}
	variable := sharedmisc.UnwrapExpression(binary.Left)
	value := sharedmisc.UnwrapExpression(binary.Right)
	if !ast.IsPropertyAccessExpression(variable) || !ast.IsStringLiteralLike(value) {
		return false
	}
	env := variable.Expression()
	if !ast.IsPropertyAccessExpression(env) ||
		env.Name().Text() != "env" ||
		!coresyntaxast.IsUnshadowedGlobal(env.Expression(), "process", typeChecker) {
		return false
	}
	variableName := variable.Name().Text()
	if variableName != "NODE_ENV" && variableName != "VERCEL_ENV" {
		return false
	}
	if operator == ast.KindExclamationEqualsEqualsToken {
		return value.Text() == "production"
	}
	return operator == ast.KindEqualsEqualsEqualsToken &&
		(value.Text() == "development" || (variableName == "VERCEL_ENV" && value.Text() == "preview"))
}

// scriptContext returns "" for the TS undefined.
func scriptContext(element *ast.Node, typeChecker *checker.Checker) string {
	own := element
	if ast.IsJsxOpeningElement(element) {
		own = tsx.Parent(element)
	}
	for child := own; tsx.Parent(child) != nil && !ast.IsJsxElement(tsx.Parent(child)) && !ast.IsFunctionLike(tsx.Parent(child)); child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if ast.IsBinaryExpression(parent) &&
			tsx.Unreparse(parent.AsBinaryExpression().Right) == child &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken &&
			requiresNonProduction(parent.AsBinaryExpression().Left, typeChecker) {
			return "This script only blocks rendering in a non-production environment."
		}
	}
	return ""
}

func checkRenderBlockingScript(element *ast.Node, context *rule.Context) {
	if !ast.IsIdentifier(element.TagName()) || element.TagName().Text() != "script" || hasSpread(element) {
		return
	}
	if !hasScriptUrl(attributeNamed(element, "src")) {
		return
	}
	// Browsers that run modules skip a `noModule` script entirely, so it blocks only legacy browsers.
	for _, flag := range []string{"async", "defer", "noModule"} {
		if mayBeSetFlag(attributeNamed(element, flag)) {
			return
		}
	}
	text, kind := literalAttribute(attributeNamed(element, "type"))
	if kind == literalComputed || (kind != literalAbsent && !classicScriptTypes.Has(jskit.ToLowerCase(jskit.Trim(text)))) {
		return
	}
	if !isDocumentHead(enclosingElementTag(element), context.Checker) {
		return
	}
	context.Report(
		element,
		"frontend-render-blocking-script",
		"This `<script src>` in the document head has no `async` or `defer`, so the browser stops parsing the page and paints nothing until the script has downloaded and run, on every page load. Add `defer` (keeps execution order) or `async`, or load it with `next/script` and a non-blocking `strategy`.",
		scriptContext(element, context.Checker),
		nil,
	)
}

func isFunctionExpressionLike(node *ast.Node) bool {
	return ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)
}

// The function a handler attribute runs: inline, a local function, or a local `useCallback(fn)`. Nil is the TS
// undefined.
func handlerFunction(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	target := sharedmisc.UnwrapExpression(expression)
	if isFunctionExpressionLike(target) {
		return target
	}
	if !ast.IsIdentifier(target) {
		return nil
	}
	if symbol := typeChecker.GetSymbolAtLocation(target); symbol != nil && len(symbol.Declarations) > 0 {
		declaration := symbol.Declarations[0]
		if ast.IsFunctionDeclaration(declaration) && declaration.Body() != nil {
			return declaration
		}
	}
	initializer := perfanalysis.InitializerOf(target, typeChecker)
	if initializer == nil || ast.IsClassDeclaration(initializer) {
		return nil
	}
	value := sharedmisc.UnwrapExpression(initializer)
	if isFunctionExpressionLike(value) {
		return value
	}
	if !ast.IsCallExpression(value) {
		return nil
	}
	if name, ok := collections.ImportedName(value.Expression(), typeChecker, collections.REACT_MODULES); !ok || name != "useCallback" {
		return nil
	}
	arguments := tsx.Arguments(value)
	if len(arguments) == 0 {
		return nil
	}
	callback := sharedmisc.UnwrapExpression(arguments[0])
	if isFunctionExpressionLike(callback) {
		return callback
	}
	return nil
}

// A `fetch()` the handler itself makes; one inside a timer or another callback is deferred, not per keystroke.
func callsFetchDirectly(handler *ast.Node, typeChecker *checker.Checker) bool {
	calls := false
	collections.WalkSkippingFunctions(handler, func(node *ast.Node) {
		if ast.IsCallExpression(node) && coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(node.Expression()), "fetch", typeChecker) {
			calls = true
		}
	})
	return calls
}

// `Date.now()`, `performance.now()` or `event.timeStamp`: the handler compares times, which is how a hand-written
// rate limit (`if (now - last.current < 300) return;`) looks, so it may not fetch on every keystroke.
func readsClock(handler *ast.Node) bool {
	reads := false
	collections.WalkSkippingFunctions(handler, func(node *ast.Node) {
		if !ast.IsPropertyAccessExpression(node) {
			return
		}
		owner := ""
		if ast.IsIdentifier(node.Expression()) {
			owner = node.Expression().Text()
		}
		isNow := node.Name().Text() == "now" && (owner == "Date" || owner == "performance")
		if isNow || node.Name().Text() == "timeStamp" {
			reads = true
		}
	})
	return reads
}

func isTypedField(element *ast.Node) bool {
	if !ast.IsIdentifier(element.TagName()) || hasSpread(element) {
		return false
	}
	if element.TagName().Text() == "textarea" {
		return true
	}
	if element.TagName().Text() != "input" {
		return false
	}
	text, kind := literalAttribute(attributeNamed(element, "type"))
	return kind == literalAbsent || (kind != literalComputed && typedInputTypes.Has(jskit.ToLowerCase(jskit.Trim(text))))
}

func isNativeTextInput(element *ast.Node, typeChecker *checker.Checker) bool {
	tag := element.TagName()
	if hasSpread(element) || !(ast.IsIdentifier(tag) || ast.IsPropertyAccessExpression(tag)) {
		return false
	}
	name, ok := collections.ImportedName(tag, typeChecker, []string{"react-native"})
	return ok && name == "TextInput"
}

// The per-keystroke change events of the element, or nil when it is not a text field.
func textChangeEvents(element *ast.Node, typeChecker *checker.Checker) *jskit.Set[string] {
	if isTypedField(element) {
		return typedChangeEvents
	}
	if isNativeTextInput(element, typeChecker) {
		return nativeTextChangeEvents
	}
	return nil
}

func checkInputFetch(element *ast.Node, context *rule.Context) {
	changeEvents := textChangeEvents(element, context.Checker)
	if changeEvents == nil {
		return
	}
	for _, attribute := range element.Attributes().Properties() {
		if !ast.IsJsxAttribute(attribute) || !ast.IsIdentifier(attribute.Name()) {
			continue
		}
		if !changeEvents.Has(attribute.Name().Text()) {
			continue
		}
		value := attribute.Initializer()
		var expression *ast.Node
		if value != nil && ast.IsJsxExpression(value) {
			expression = value.Expression()
		}
		var handler *ast.Node
		if expression != nil {
			handler = handlerFunction(expression, context.Checker)
		}
		if handler == nil || readsClock(handler) || !callsFetchDirectly(handler, context.Checker) {
			continue
		}
		context.Report(
			attribute,
			"react-unthrottled-input-fetch",
			"This `"+attribute.Name().Text()+"` handler calls `fetch()` on every keystroke, so typing a word sends one request per character and responses can arrive out of order. Debounce the request (about 300 ms) or keep the text in state and fetch from an effect that aborts the previous request.",
			"",
			nil,
		)
	}
}

// CheckJsxElement is checkJsxElement.
func CheckJsxElement(element *ast.Node, context *rule.Context) {
	checkRenderBlockingScript(element, context)
	checkInputFetch(element, context)
}
