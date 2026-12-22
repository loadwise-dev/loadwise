// Port of lib/security/exposure/jsx-url.ts.
//
// jsx-javascript-url: an untrusted value at the start of a JSX link, form action or frame source
// decides its scheme, so a `javascript:` URL runs script. Only React 18 and older, Preact and Solid
// render these URLs as written; react-version.ts reads the React or Preact version the project uses.
package scopedrizzle

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposurefrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var locationBases = []string{"location", "window.location", "self.location", "document.location"}

var schemeSafePaths = func() map[string]bool {
	paths := jskit.SetOf("document.URL", "document.documentURI", "document.referrer")
	for _, base := range locationBases {
		for _, member := range []string{"href", "pathname", "origin", "host", "hostname"} {
			paths[base+"."+member] = true
		}
	}
	return paths
}()

// A host name cannot hold a scheme, so even a slice of it stays safe; a slice of the full address or
// path can (`/javascript:alert(1)`.slice(1)).
var hostMembers = jskit.SetOf("origin", "host", "hostname")

// `?q=1` and `#x` are relative URLs; only a slice or parse of them can start with a scheme.
var relativePartMembers = jskit.SetOf("search", "hash")

// These keep what their input starts with: a decoded, case-converted or `String`-converted `#x`
// still starts with `#`, and `new URL(x)` keeps the scheme of `x`.
var prefixPreservingCalls = jskit.SetOf(
	"decodeURI",
	"decodeURIComponent",
	"unescape",
	"encodeURI",
	"String",
	"URL",
	"toLowerCase",
	"toUpperCase",
	"toLocaleLowerCase",
	"toLocaleUpperCase",
)

// These escape `:`, so their output can never be read as a scheme unless a decoder around them
// restores it.
var schemeEscapingCalls = jskit.SetOf("encodeURIComponent", "escape")
var colonDecodingCalls = jskit.SetOf("decodeURIComponent", "unescape")

// These can drop a constant start: `('/' + value).slice(1)` starts with `value`.
var prefixCuttingMethods = jskit.SetOf("slice", "substring", "substr", "split")
var substringMethods = jskit.SetOf("slice", "substring", "substr")

// The elements on which each attribute loads or navigates to its URL.
var urlAttributeTags = map[string]map[string]bool{
	"href":       jskit.SetOf("a", "area"),
	"xlinkHref":  jskit.SetOf("a"),
	"action":     jskit.SetOf("form"),
	"formAction": jskit.SetOf("button", "input"),
	"src":        jskit.SetOf("iframe", "frame", "embed"),
}
var searchParamReaders = jskit.SetOf("get", "getAll")
var searchParamsModules = jskit.SetOf("next/navigation", "react-router", "react-router-dom")

const nextRouterModule = "next/router"
const nextLinkModule = "next/link"
const urlStrippedCodePointLimit = 0x20
const javascriptScheme = "javascript:"

// URL parsing removes tabs and newlines anywhere in the input.
var urlRemovedCharacters = jsre.MustCompile(`[\t\n\r]`, "g")

const jsxUrlRuleId = "jsx-javascript-url"

func isIntrinsicTag(tagName string) bool {
	return len(tagName) > 0 && tagName[0] >= 'a' && tagName[0] <= 'z'
}

// Whether a constant start leaves the scheme open to what follows: `' '` is dropped by URL parsing,
// and `'java'` can still become `javascript:`. `/`, `#`, `?` or `https://` settle it.
func leavesSchemeOpen(text string) bool {
	firstKept := -1
	for index, character := range text {
		if int(character) > urlStrippedCodePointLimit {
			firstKept = index
			break
		}
	}
	if firstKept == -1 {
		return true
	}
	start := jskit.ToLowerCase(urlRemovedCharacters.Replace(text[firstKept:], func(match *jsre.Match) string { return "" }))
	// Once the scheme is complete, the rest of the URL cannot change it.
	return strings.HasPrefix(javascriptScheme, jskit.Slice(start, 0, utf16Length(javascriptScheme)))
}

func utf16Length(text string) int {
	return tsx.UTF16Len(text)
}

// Only a value at the start of a URL picks its scheme: `/search?q=${query}` can never become
// `javascript:`. The page's own address and referrer are always http(s) URLs, and an untouched
// `location.hash` or `location.search` starts with `#` or `?`.
// `transformed`: a call may have cut off the safe start of the page's own address. `prefixCut`: a
// call may have dropped a constant start, so the parts after it can lead. `decoded`: a decoder
// encloses the value and undoes an encoder's escaped `:`.
type traceState struct {
	transformed bool
	prefixCut   bool
	decoded     bool
}

// untrustedLabel returns "" for undefined.
func untrustedLabel(node *ast.Node, context *model.SecurityRuleContext) string {
	urlLabel := ""
	if label := exposurefrontend.UrlControlledLabel(node, context, true); label != nil {
		urlLabel = *label
	}
	if urlLabel != "" || !ast.IsPropertyAccessExpression(node) {
		return urlLabel
	}
	if label := exposurefrontend.UntrustedMemberLabel(node, context); label != nil {
		return *label
	}
	return ""
}

func isOwnAddress(node *ast.Node, context *model.SecurityRuleContext, transformed bool) bool {
	chain := exposurefrontend.MemberChain(node, true)
	if chain == nil || !exposurefrontend.DeclaredInDefaultLibrary(chain.Root, context) {
		return false
	}
	member := ""
	if access, ok := coresyntaxast.MemberAccess(node); ok {
		member = access.Name
	}
	if schemeSafePaths[chain.Path] {
		return !transformed || hostMembers[member]
	}
	return !transformed && relativePartMembers[member]
}

// `searchParams.get('next')` with `useSearchParams` from next/navigation or react-router, or
// `useRouter().query` from next/router. "" is undefined.
func routerQueryLabel(node *ast.Node, context *model.SecurityRuleContext) string {
	if ast.IsCallExpression(node) {
		reader, hasReader := coresyntaxast.MemberAccess(secexposure.UnwrapAwaited(expressionOf(node)))
		readsParam := hasReader && searchParamReaders[reader.Name]
		var module *string
		if readsParam {
			module = exposurefrontend.OriginModule(reader.Receiver, context, 0)
		}
		if module != nil && searchParamsModules[*module] {
			return "A URL search parameter"
		}
		return ""
	}
	member, hasMember := coresyntaxast.MemberAccess(node)
	if !hasMember || member.Name != "query" {
		return ""
	}
	if module := exposurefrontend.OriginModule(member.Receiver, context, 0); module != nil && *module == nextRouterModule {
		return "The router query"
	}
	return ""
}

// `' '`, `' ' + '\t'`: the text of a string built only from literals. ok is false for undefined.
func jsxUrlLiteralText(node *ast.Node) (string, bool) {
	value := secexposure.UnwrapAwaited(node)
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if !ast.IsBinaryExpression(value) || value.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken {
		return "", false
	}
	binary := value.AsBinaryExpression()
	left, hasLeft := jsxUrlLiteralText(binary.Left)
	if !hasLeft {
		return "", false
	}
	right, hasRight := jsxUrlLiteralText(binary.Right)
	if !hasRight {
		return "", false
	}
	return left + right, true
}

// protocolBinding returns nil for undefined.
func protocolBinding(node *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	member, hasMember := coresyntaxast.MemberAccess(node)
	if !hasMember || member.Name != "protocol" {
		return nil
	}
	parsed := secexposure.UnwrapAwaited(member.Receiver)
	if !ast.IsNewExpression(parsed) || !isGlobalUrl(expressionOf(parsed), context) {
		return nil
	}
	var input *ast.Node
	if first := argumentAt(tsx.Arguments(parsed), 0); first != nil {
		input = secexposure.UnwrapAwaited(first)
	}
	if input != nil && ast.IsIdentifier(input) {
		return firstDeclaration(exposurefrontend.DeclarationsOf(input, context))
	}
	return nil
}

// firstDeclaration is `declarations[0]`: nil for undefined.
func firstDeclaration(declarations []*ast.Node) *ast.Node {
	if len(declarations) == 0 {
		return nil
	}
	return declarations[0]
}

// approvedProtocolResult is the `{ binding, onTrue }` object approvedProtocol returns.
type approvedProtocolResult struct {
	binding *ast.Node
	onTrue  bool
}

func approvedProtocol(condition *ast.Node, context *model.SecurityRuleContext) *approvedProtocolResult {
	comparison := secexposure.UnwrapAwaited(condition)
	if !ast.IsBinaryExpression(comparison) {
		return nil
	}
	binary := comparison.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator != ast.KindEqualsEqualsEqualsToken && operator != ast.KindExclamationEqualsEqualsToken {
		return nil
	}

	comparedBinding := func(member *ast.Node, literal *ast.Node) *ast.Node {
		scheme := secexposure.UnwrapAwaited(literal)
		if ast.IsStringLiteralLike(scheme) && (scheme.Text() == "http:" || scheme.Text() == "https:") {
			return protocolBinding(secexposure.UnwrapAwaited(member), context)
		}
		return nil
	}
	binding := comparedBinding(binary.Left, binary.Right)
	if binding == nil {
		binding = comparedBinding(binary.Right, binary.Left)
	}
	if binding == nil {
		return nil
	}
	return &approvedProtocolResult{binding: binding, onTrue: operator == ast.KindEqualsEqualsEqualsToken}
}

func isGlobalUrl(callee *ast.Node, context *model.SecurityRuleContext) bool {
	name := secexposure.UnwrapAwaited(callee)
	return ast.IsIdentifier(name) && name.Text() == "URL" && exposurefrontend.DeclaredInDefaultLibrary(name, context)
}

// A branch that renders the very binding the condition checked the protocol of is guarded. "" is undefined.
func conditionalLeadSource(node *ast.Node, context *model.SecurityRuleContext, next func(part *ast.Node) string) string {
	conditional := node.AsConditionalExpression()
	guard := approvedProtocol(conditional.Condition, context)
	branchSource := func(branch *ast.Node, truth bool) string {
		value := secexposure.UnwrapAwaited(branch)
		if guard != nil && guard.onTrue == truth && ast.IsIdentifier(value) && firstDeclaration(exposurefrontend.DeclarationsOf(value, context)) == guard.binding {
			return ""
		}
		return next(branch)
	}
	if source := branchSource(conditional.WhenTrue, true); source != "" {
		return source
	}
	return branchSource(conditional.WhenFalse, false)
}

func templateLeadSource(node *ast.Node, state traceState, next func(part *ast.Node) string) string {
	template := node.AsTemplateExpression()
	if !state.prefixCut {
		if leavesSchemeOpen(template.Head.Text()) {
			return next(template.TemplateSpans.Nodes[0].Expression())
		}
		return ""
	}
	for _, span := range template.TemplateSpans.Nodes {
		if source := next(span.Expression()); source != "" {
			return source
		}
	}
	return ""
}

// The part of a template, conditional or operator expression that starts the value.
func compoundLeadSource(node *ast.Node, context *model.SecurityRuleContext, state traceState, next func(part *ast.Node) string) string {
	if ast.IsTemplateExpression(node) {
		return templateLeadSource(node, state, next)
	}
	if ast.IsConditionalExpression(node) {
		return conditionalLeadSource(node, context, next)
	}
	binary := node.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator == ast.KindPlusToken {
		left := secexposure.UnwrapAwaited(binary.Left)
		if state.prefixCut {
			if source := next(left); source != "" {
				return source
			}
			return next(binary.Right)
		}
		prefix, hasPrefix := jsxUrlLiteralText(left)
		if !hasPrefix {
			return next(left)
		}
		if leavesSchemeOpen(prefix) {
			return next(binary.Right)
		}
		return ""
	}
	// `a && b` yields `b` whenever `a` is truthy; a falsy `a` cannot hold a scheme.
	if operator == ast.KindAmpersandAmpersandToken {
		return next(binary.Right)
	}
	if operator == ast.KindQuestionQuestionToken || operator == ast.KindBarBarToken {
		if source := next(binary.Left); source != "" {
			return source
		}
		return next(binary.Right)
	}
	return ""
}

// The untrusted source that decides a URL's scheme, or "" (undefined) when the value starts with a
// constant, is opaque or comes from the app itself. Only untrusted sources are reported: a prop or
// fetched link is how most apps render links.
func urlLeadSource(expression *ast.Node, context *model.SecurityRuleContext, depth int, state traceState) string {
	node := secexposure.UnwrapAwaited(expression)
	if node == nil || depth > exposurefrontend.MAX_DEPTH || isOwnAddress(node, context, state.transformed) {
		return ""
	}
	next := func(part *ast.Node) string { return urlLeadSource(part, context, depth+1, state) }
	if ast.IsTemplateExpression(node) || ast.IsConditionalExpression(node) || ast.IsBinaryExpression(node) {
		return compoundLeadSource(node, context, state, next)
	}
	if routerLabel := routerQueryLabel(node, context); routerLabel != "" {
		return routerLabel
	}
	if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
		return leadOfLibraryCall(node, context, depth, state)
	}
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		if isParsedUrlHost(node, context) {
			return ""
		}
		if label := untrustedLabel(node, context); label != "" {
			return label
		}
		return next(expressionOf(node))
	}
	if !ast.IsIdentifier(node) || exposurefrontend.DeclaredInDefaultLibrary(node, context) {
		return ""
	}
	initializer := exposurefrontend.DeclaredInitializer(node, context)
	if initializer == nil {
		return ""
	}
	return next(initializer)
}

// `new URL(x).origin` is `"null"` for a `javascript:` URL, and no host holds a scheme.
func isParsedUrlHost(node *ast.Node, context *model.SecurityRuleContext) bool {
	member, hasMember := coresyntaxast.MemberAccess(node)
	if !hasMember || !hostMembers[member.Name] {
		return false
	}
	symbol := context.Checker.GetTypeAtLocation(member.Receiver).Symbol()
	return symbol != nil && symbol.Name == "URL"
}

// calledBindingResult is the `{ name, declarations }` object calledBinding returns.
type calledBindingResult struct {
	name         string
	declarations []*ast.Node
}

func calledBinding(callee *ast.Node, context *model.SecurityRuleContext) *calledBindingResult {
	if ast.IsIdentifier(callee) {
		return &calledBindingResult{name: callee.Text(), declarations: exposurefrontend.DeclarationsOf(callee, context)}
	}
	if ast.IsPropertyAccessExpression(callee) && ast.IsIdentifier(callee.Name()) {
		return &calledBindingResult{name: callee.Name().Text(), declarations: exposurefrontend.DeclarationsOf(callee.Name(), context)}
	}
	if !ast.IsElementAccessExpression(callee) {
		return nil
	}
	name, hasName := coresyntaxast.StaticMemberName(callee)
	if !hasName {
		return nil
	}
	receiverType := context.Checker.GetTypeAtLocation(expressionOf(callee))
	var declarations []*ast.Node
	if property := context.Checker.GetPropertyOfType(receiverType, name); property != nil {
		declarations = property.Declarations
	}
	return &calledBindingResult{name: name, declarations: declarations}
}

func isStandardStringMethod(receiver *ast.Node, name string, declarations []*ast.Node, context *model.SecurityRuleContext) bool {
	// A type assertion cannot change which method is called at runtime.
	value := sharedmisc.UnwrapExpression(receiver)
	members := declarations
	if value != receiver {
		members = nil
		if property := context.Checker.GetPropertyOfType(context.Checker.GetTypeAtLocation(value), name); property != nil {
			members = property.Declarations
		}
	}
	return len(members) > 0 &&
		everyOf(members, func(declaration *ast.Node) bool {
			parent := tsx.Parent(declaration)
			return ast.IsInterfaceDeclaration(parent) &&
				parent.Name().Text() == "String" &&
				reportcontextunit.IsDefaultLibrary(context.Context, ast.GetSourceFileOfNode(declaration))
		})
}

// `decodeURIComponent(x)`, `x.slice(1)`, `new URL(x)`: standard library calls pass their first
// input through; project functions (a `safeUrl` helper) are opaque. "" is undefined.
func leadOfLibraryCall(call *ast.Node, context *model.SecurityRuleContext, depth int, state traceState) string {
	callee := secexposure.UnwrapAwaited(expressionOf(call))
	binding := calledBinding(callee, context)
	if binding == nil || !someOf(binding.declarations, func(declaration *ast.Node) bool {
		return reportcontextunit.IsDefaultLibrary(context.Context, ast.GetSourceFileOfNode(declaration))
	}) {
		return ""
	}
	name, declarations := binding.name, binding.declarations
	escapesColon := schemeEscapingCalls[name]
	// `encodeURI` keeps `:` but escapes `%`, so an outer decoder only undoes this layer.
	escapesPercent := name == "encodeURI"
	if escapesColon && !state.decoded {
		return ""
	}
	member, hasMember := coresyntaxast.MemberAccess(callee)
	isMethod := someOf(declarations, func(declaration *ast.Node) bool {
		return ast.IsMethodSignatureDeclaration(declaration) || ast.IsMethodDeclaration(declaration)
	})
	arguments := tsx.Arguments(call)
	var input *ast.Node
	if hasMember && isMethod {
		input = member.Receiver
	} else {
		input = argumentAt(arguments, 0)
	}
	if input == nil {
		return ""
	}
	// `call.arguments?.length === 0` is false for a `new` without an argument list.
	hasEmptyArguments := call.ArgumentList() != nil && len(arguments) == 0
	keepsWholeString := hasMember &&
		(name == "toString" || (name == "slice" && hasEmptyArguments)) &&
		isStandardStringMethod(member.Receiver, name, declarations, context)
	cutsStart := !keepsWholeString && cutsPrefix(call, name)
	// `location.hash.slice(0, 80)` still starts with `#`.
	keepsStart := substringMethods[name] && !cutsStart
	keepsPrefix := keepsWholeString || escapesColon || keepsStart || prefixPreservingCalls[name]
	decoded := state.decoded || colonDecodingCalls[name]
	if escapesColon || escapesPercent {
		decoded = false
	}
	return urlLeadSource(input, context, depth+1, traceState{
		transformed: state.transformed || !keepsPrefix,
		prefixCut:   state.prefixCut || cutsStart,
		decoded:     decoded,
	})
}

// `slice(1)` cuts; `slice(0, n)` keeps the start.
func cutsPrefix(call *ast.Node, name string) bool {
	if !prefixCuttingMethods[name] {
		return false
	}
	if _, hasMember := coresyntaxast.MemberAccess(secexposure.UnwrapAwaited(expressionOf(call))); !hasMember {
		return false
	}
	start := argumentAt(tsx.Arguments(call), 0)
	if start != nil && ast.IsNumericLiteral(start) {
		if number, ok := jskit.ToNumber(start.Text()); ok && number == 0 {
			return false
		}
	}
	if name != "substring" {
		return true
	}

	// substring clamps a negative start to zero. slice and substr count from the end.
	offset := secexposure.UnwrapAwaited(start)
	return !(offset != nil &&
		ast.IsPrefixUnaryExpression(offset) &&
		offset.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
		ast.IsNumericLiteral(secexposure.UnwrapAwaited(offset.AsPrefixUnaryExpression().Operand)))
}

// urlAttributeOf returns "" for undefined.
func urlAttributeOf(attribute *ast.Node) string {
	if !ast.IsIdentifier(attribute.Name()) {
		return ""
	}
	tagName := tsx.Parent(tsx.Parent(attribute)).TagName()
	if !ast.IsIdentifier(tagName) {
		return ""
	}
	name := attribute.Name().Text()
	if !isIntrinsicTag(tagName.Text()) {
		if name == "href" {
			return name
		}
		return ""
	}
	if tags, found := urlAttributeTags[name]; found && tags[tagName.Text()] {
		return name
	}
	return ""
}

// Component links count only when they render a plain anchor: `<Link>` from next/link.
func isUrlSink(attribute *ast.Node, context *model.SecurityRuleContext) bool {
	tagName := tsx.Parent(tsx.Parent(attribute)).TagName()
	if ast.IsIdentifier(tagName) && isIntrinsicTag(tagName.Text()) {
		return true
	}
	module := exposurefrontend.ModuleOfDeclaration(firstDeclaration(exposurefrontend.DeclarationsOf(tagName, context)))
	return module != nil && *module == nextLinkModule
}

func checkJsxUrlAttribute(attribute *ast.Node, context *model.SecurityRuleContext) {
	name := urlAttributeOf(attribute)
	initializer := attribute.Initializer()
	if context.FileContext.IsTestSource || name == "" || initializer == nil {
		return
	}
	if !ast.IsJsxExpression(initializer) || initializer.AsJsxExpression().Expression == nil {
		return
	}
	if !isUrlSink(attribute, context) {
		return
	}
	source := urlLeadSource(initializer.AsJsxExpression().Expression, context, 0, traceState{})
	if source == "" {
		return
	}
	if !authcryptoplaintext.RendersJavaScriptUrls(context.FS(), context.File.FileName()) && !secexposure.IsSolidJsxFile(context.FS(), context.File) {
		return
	}
	context.Report(
		attribute,
		jsxUrlRuleId,
		source+" decides the scheme of `"+name+"`, so a `javascript:` URL runs script when the link or form is used (XSS). Allow only http(s) or relative URLs, for example `new URL(value, location.origin).protocol === 'https:'`, before rendering it.",
		"",
		nil,
	)
}

// JsxUrlNamespace is the namespace import of jsx-url.ts (`import * as jsxUrl`). It exports `checkJsxUrlAttribute` for
// the `JsxAttribute` list of exposure/index.ts; the checks table holds it the way the other modules' tables do.
var JsxUrlNamespace = model.SecurityCheckModule{Checks: jsxAttributeChecks(checkJsxUrlAttribute)}

func jsxAttributeChecks(check model.SecurityCheck) *jskit.Map[string, []model.SecurityCheck] {
	checks := jskit.NewMap[string, []model.SecurityCheck]()
	checks.Set("JsxAttribute", []model.SecurityCheck{check})
	return checks
}
