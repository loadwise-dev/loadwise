// How far a value reaching a DOM, framework or storage sink is from a trusted one: traces it through
// declarations, calls, members and templates to the URL, the referrer, a postMessage payload or a form field.
package exposurefrontend

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const unitID = "H-sec-exposure-frontend"

// Deep enough for `<b>${q}</b>` where `q` is `url.searchParams.get('q')` and `url` is `new URL(location.href)`.
const MAX_DEPTH = 8
const ANGULAR_SANITIZER_MODULE = "@angular/platform-browser"

var messageEventInterfaces = map[string]bool{"MessageEvent": true}
var formFieldInterfaces = map[string]bool{"HTMLInputElement": true, "HTMLTextAreaElement": true, "HTMLSelectElement": true}

// Calls into these modules return escaped, sanitized or translated text.
var safeOutputModules = map[string]bool{
	"dompurify":            true,
	"isomorphic-dompurify": true,
	"sanitize-html":        true,
	"xss":                  true,
	"escape-html":          true,
	"html-escaper":         true,
	"lodash/escape":        true,
	"lodash.escape":        true,
	"i18next":              true,
	"react-i18next":        true,
	"vue-i18n":             true,
	"@ngx-translate/core":  true,
	"next-intl":            true,
	"react-intl":           true,
}

// Translation libraries return their key verbatim when no translation exists, so the key is assessed too.
var translationModules = map[string]bool{
	"i18next":             true,
	"react-i18next":       true,
	"vue-i18n":            true,
	"@ngx-translate/core": true,
	"next-intl":           true,
	"react-intl":          true,
}

var escapingModules = map[string]bool{"lodash": true, "he": true, "validator": true, ANGULAR_SANITIZER_MODULE: true}
var escapeMethods = map[string]bool{"escape": true, "encode": true, "sanitize": true}

// `let` variables whose writes are being assessed, so `html = html.trim()` does not recurse forever.
var variablesInProgress = rule.NewKey[map[*ast.Node]bool]("exposurefrontend.variablesInProgress")

// String methods whose first argument is a search pattern rather than inserted text.
var patternMethods = map[string]bool{"replace": true, "replaceAll": true, "match": true, "matchAll": true, "search": true, "split": true}

// Methods a string result can call; derived from the runtime so the list matches the language
// (Object.getOwnPropertyNames(String.prototype) without `constructor` and `length`).
var stringMethods = map[string]bool{
	"anchor": true, "at": true, "big": true, "blink": true, "bold": true, "charAt": true, "charCodeAt": true,
	"codePointAt": true, "concat": true, "endsWith": true, "fontcolor": true, "fontsize": true, "fixed": true,
	"includes": true, "indexOf": true, "isWellFormed": true, "italics": true, "lastIndexOf": true, "link": true,
	"localeCompare": true, "match": true, "matchAll": true, "normalize": true, "padEnd": true, "padStart": true,
	"repeat": true, "replace": true, "replaceAll": true, "search": true, "slice": true, "small": true, "split": true,
	"strike": true, "sub": true, "substr": true, "substring": true, "sup": true, "startsWith": true, "toString": true,
	"toWellFormed": true, "trim": true, "trimStart": true, "trimLeft": true, "trimEnd": true, "trimRight": true,
	"toLocaleLowerCase": true, "toLocaleUpperCase": true, "toLowerCase": true, "toUpperCase": true, "valueOf": true,
}

var remoteModules = map[string]bool{"axios": true, "ky": true, "ofetch": true, "node-fetch": true, "cross-fetch": true, "@angular/common/http": true}

var routerModules = map[string]bool{"next/navigation": true, "react-router": true, "react-router-dom": true}

// Global members whose value an attacker can set through a link, a referrer or another page.
var urlControlledPaths = buildURLControlledPaths()

func buildURLControlledPaths() []string {
	paths := []string{}
	for _, base := range []string{"location", "window.location", "self.location", "document.location"} {
		for _, memberName := range []string{"search", "hash", "href", "pathname"} {
			paths = append(paths, base+"."+memberName)
		}
	}
	return append(paths, "document.URL", "document.documentURI", "document.referrer", "document.cookie", "window.name")
}

const remoteReason = "Fetched data is usually trusted when it comes from your own backend; confirm it cannot carry user-supplied markup."
const unknownReason = "The value is built at runtime; confirm it cannot contain untrusted input."

var markupEscapingReplacement = jsre.MustCompile(`^(?:&(?:lt|LT|#0*60|#[xX]0*3[cC]);|\\u003[cC])$`, "")
var markupOpenerPattern = jsre.MustCompile(`^\/(?:<|\[<\])\/[dimsuv]*g[dimsuv]*$`, "")

// How far a value is from a trusted one: rank 0 is untrusted, 1 remote and 2 unknown; a reason
// makes it contextual.
type Assessment struct {
	Rank  int
	Label string
	// Reason is "" when the TS leaves it undefined.
	Reason string
}

func untrustedValue(label string) *Assessment {
	return &Assessment{Rank: 0, Label: label}
}

func remoteValue(label string) *Assessment {
	return &Assessment{Rank: 1, Label: label, Reason: remoteReason}
}

// UnknownValue is `unknownValue`; read-only, copy before changing.
var UnknownValue = Assessment{Rank: 2, Label: "A runtime value", Reason: unknownReason}

// strongest keeps the first lowest-ranked value, as the TS stable sort does.
func strongest(values []*Assessment) *Assessment {
	var best *Assessment
	for _, value := range values {
		if value != nil && (best == nil || value.Rank < best.Rank) {
			best = value
		}
	}
	return best
}

func assessAll(inputs []*ast.Node, context *model.SecurityRuleContext, depth int) *Assessment {
	assessed := make([]*Assessment, 0, len(inputs))
	for _, input := range inputs {
		assessed = append(assessed, Assess(input, context, depth+1))
	}
	return strongest(assessed)
}

func firstOf(declarations []*ast.Node) *ast.Node {
	if len(declarations) == 0 {
		return nil
	}
	return declarations[0]
}

func DeclarationsOf(node *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	var symbol *ast.Symbol
	if parent := tsx.Parent(node); parent != nil && ast.IsShorthandPropertyAssignment(parent) {
		symbol = context.Checker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = context.Checker.GetSymbolAtLocation(node)
	}
	if symbol == nil {
		return nil
	}
	return symbol.Declarations
}

func hasDefaultLibraryDeclaration(declarations []*ast.Node, context *model.SecurityRuleContext) bool {
	for _, declaration := range declarations {
		if reportcontextunit.IsDefaultLibrary(context.Context, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

func DeclaredInDefaultLibrary(node *ast.Node, context *model.SecurityRuleContext) bool {
	return hasDefaultLibraryDeclaration(DeclarationsOf(node, context), context)
}

// `innerHTML` or `postMessage` resolved to one of the DOM library interfaces: a real DOM receiver,
// whatever it is named.
func DeclaredInDomInterface(declarations []*ast.Node, context *model.SecurityRuleContext, interfaces map[string]bool) bool {
	for _, declaration := range declarations {
		ownerName := securitybindings.DeclaredNameOf(tsx.Parent(declaration))
		if ownerName == nil || !interfaces[*ownerName] {
			continue
		}
		if reportcontextunit.IsDefaultLibrary(context.Context, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

func DeclaredInitializer(identifier *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	declaration := firstOf(DeclarationsOf(identifier, context))
	// A destructured parameter, as in `const View = ({ html }) => ...`, has no initializer of its own;
	// the enclosing variable holds the function, not the value.
	variable := declaration
	if declaration != nil && ast.IsBindingElement(declaration) {
		variable = nil
		for current := declaration; current != nil; current = tsx.Parent(current) {
			if ast.IsVariableDeclaration(current) {
				variable = current
				break
			}
			if ast.IsParameterDeclaration(current) {
				break
			}
		}
	}
	if variable != nil && ast.IsVariableDeclaration(variable) {
		return variable.Initializer()
	}
	return nil
}

func requiredModule(initializer *ast.Node) *string {
	if initializer == nil {
		return nil
	}
	call := secexposure.UnwrapAwaited(initializer)
	if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) {
		return nil
	}
	arguments := tsx.Arguments(call)
	if call.Expression().Text() != "require" || len(arguments) != 1 {
		return nil
	}
	if !ast.IsStringLiteralLike(arguments[0]) {
		return nil
	}
	name := securitybindings.ModuleName(arguments[0].Text())
	return &name
}

// The package an import or require binding comes from, read from the project's own syntax.
func ModuleOfDeclaration(declaration *ast.Node) *string {
	if declaration == nil {
		return nil
	}
	if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) || ast.IsNamespaceImport(declaration) {
		statement := tsx.FindAncestor(declaration, ast.IsImportDeclaration)
		if statement != nil && ast.IsStringLiteral(statement.ModuleSpecifier()) {
			name := securitybindings.ModuleName(statement.ModuleSpecifier().Text())
			return &name
		}
		return nil
	}
	if ast.IsVariableDeclaration(declaration) {
		return requiredModule(declaration.Initializer())
	}
	if !ast.IsBindingElement(declaration) {
		return nil
	}
	variable := tsx.Parent(tsx.Parent(declaration))
	if variable != nil && ast.IsVariableDeclaration(variable) {
		return requiredModule(variable.Initializer())
	}
	return nil
}

// `private sanitizer: DomSanitizer` -> the module `DomSanitizer` is imported from, for `sanitizer`
// and `this.sanitizer`.
func annotatedModule(node *ast.Node, context *model.SecurityRuleContext) *string {
	var memberOfThis *ast.Node
	if ast.IsPropertyAccessExpression(node) && node.Expression().Kind == ast.KindThisKeyword {
		memberOfThis = node
	}
	if !ast.IsIdentifier(node) && memberOfThis == nil {
		return nil
	}
	target := node
	if memberOfThis != nil {
		target = memberOfThis.Name()
	}
	declaration := firstOf(DeclarationsOf(target, context))
	if declaration == nil {
		return nil
	}
	annotation := securitybindings.TypeAnnotationOf(declaration)
	if annotation == nil || !ast.IsTypeReferenceNode(annotation) {
		return nil
	}
	typeName := annotation.AsTypeReferenceNode().TypeName
	if typeName == nil || !ast.IsIdentifier(typeName) {
		return nil
	}
	return ModuleOfDeclaration(firstOf(DeclarationsOf(typeName, context)))
}

func hasScalarType(node *ast.Node, typeChecker *checker.Checker) bool {
	const scalarFlags = checker.TypeFlagsNumberLike |
		checker.TypeFlagsBooleanLike |
		checker.TypeFlagsBigIntLike |
		checker.TypeFlagsStringLiteral |
		checker.TypeFlagsNull |
		checker.TypeFlagsUndefined
	var isScalar func(valueType *checker.Type) bool
	isScalar = func(valueType *checker.Type) bool {
		if valueType.IsUnion() {
			for _, member := range valueType.Types() {
				if !isScalar(member) {
					return false
				}
			}
			return true
		}
		return coresyntaxast.HasBitFlag(valueType.Flags(), scalarFlags)
	}
	return isScalar(typeChecker.GetTypeAtLocation(node))
}

// The module a value comes from: `DOMPurify.sanitize(x)`, `const { t } = useTranslation();
// t('key')`,
// `this.sanitizer.sanitize(...)` with an injected `DomSanitizer`.
// depth is the TS default parameter (0 when omitted).
func OriginModule(expression *ast.Node, context *model.SecurityRuleContext, depth int) *string {
	node := secexposure.UnwrapAwaited(expression)
	if node == nil || depth > MAX_DEPTH {
		return nil
	}
	if ast.IsCallExpression(node) {
		return OriginModule(node.Expression(), context, depth+1)
	}
	// `DOMPurify['sanitize']` names its member as surely as the dot form; `DOMPurify[name]` does not.
	var access *ast.Node
	if ast.IsPropertyAccessExpression(node) {
		access = node
	} else if read := FrontendAssessmentStaticMemberRead(node); read != nil {
		access = read.Access
	}
	if access != nil {
		if annotated := annotatedModule(node, context); annotated != nil {
			return annotated
		}
		return OriginModule(access.Expression(), context, depth+1)
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	bound := ModuleOfDeclaration(firstOf(DeclarationsOf(node, context)))
	if bound == nil {
		bound = annotatedModule(node, context)
	}
	if bound != nil && *bound != "" {
		return bound
	}
	initializer := DeclaredInitializer(node, context)
	if initializer == nil {
		return nil
	}
	return OriginModule(initializer, context, depth+1)
}

// i18next-style libraries escape interpolated values unless the call turns that off with
// `{ interpolation: { escapeValue: false } }`; the values it then inserts are the call's own output.
func unescapedInterpolationValues(call *ast.Node) []*ast.Node {
	values := []*ast.Node{}
	unescaped := false
	var collect func(literal *ast.Node)
	collect = func(literal *ast.Node) {
		for _, property := range literal.Properties() {
			if ast.IsShorthandPropertyAssignment(property) {
				values = append(values, property.Name())
				continue
			}
			if !ast.IsPropertyAssignment(property) {
				continue
			}
			value := secexposure.UnwrapAwaited(property.Initializer())
			if ast.IsIdentifier(property.Name()) && property.Name().Text() == "escapeValue" {
				unescaped = unescaped || secexposure.IsFalse(value)
			} else if value != nil && ast.IsObjectLiteralExpression(value) {
				collect(value)
			} else if value != nil {
				values = append(values, value)
			}
		}
	}
	arguments := tsx.Arguments(call)
	if len(arguments) > 1 {
		for _, option := range arguments[1:] {
			literal := secexposure.UnwrapAwaited(option)
			if literal != nil && ast.IsObjectLiteralExpression(literal) {
				collect(literal)
			}
		}
	}
	if unescaped {
		return values
	}
	return []*ast.Node{}
}

// `DomSanitizer.sanitize(SecurityContext.NONE, value)` returns the value unchanged; only a named context
// other than NONE sanitizes. An argument that is not a literal `SecurityContext.X` member is unproven.
func sanitizesNothing(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return true
	}
	securityContext := secexposure.UnwrapAwaited(arguments[0])
	if securityContext == nil || !ast.IsPropertyAccessExpression(securityContext) {
		return true
	}
	owner := secexposure.UnwrapAwaited(securityContext.Expression())
	return owner == nil || !ast.IsIdentifier(owner) || owner.Text() != "SecurityContext" || securityContext.Name().Text() == "NONE"
}

// calledMethod is `staticMemberRead(unwrap(call.expression))?.name ?? calleeName(call)`; ok is false when both are
// undefined.
func calledMethod(call *ast.Node) (string, bool) {
	if read := FrontendAssessmentStaticMemberRead(secexposure.UnwrapAwaited(call.Expression())); read != nil {
		return read.Name, true
	}
	return perfanalysis.CalleeName(call)
}

func isAngularSanitizeCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	method, _ := calledMethod(call)
	if method != "sanitize" {
		return false
	}
	module := OriginModule(call.Expression(), context, 0)
	return module != nil && *module == ANGULAR_SANITIZER_MODULE
}

func isSafeOutputCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	module := OriginModule(call.Expression(), context, 0)
	if module != nil && safeOutputModules[*module] {
		return true
	}
	method, hasMethod := calledMethod(call)
	if module != nil && *module == ANGULAR_SANITIZER_MODULE && hasMethod && method == "sanitize" {
		return !sanitizesNothing(call)
	}
	if hasMethod && (method == "replace" || method == "replaceAll") {
		return isDefaultLibraryCall(call, context) && isMarkupEscapingReplace(call, method)
	}
	return module != nil && *module != "" && hasMethod && method != "" && escapingModules[*module] && escapeMethods[method]
}

// A project-defined `replace(...)` is opaque; only the standard library method is known to escape.
func isDefaultLibraryCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := secexposure.UnwrapAwaited(call.Expression())
	member := FrontendAssessmentStaticMemberRead(callee)
	var declarations []*ast.Node
	if member != nil {
		declarations = MemberDeclarations(*member, context)
	} else {
		declarations = DeclarationsOf(callee, context)
	}
	return hasDefaultLibraryDeclaration(declarations, context)
}

// The arguments a standard library call inserts into its result: the pattern argument of a
// string search method is matched against, never inserted, when it is a regex literal.
func insertedArguments(call *ast.Node, method *string) []*ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return []*ast.Node{}
	}
	pattern, rest := arguments[0], arguments[1:]
	isRegexPattern := method != nil && *method != "" && patternMethods[*method] && ast.IsRegularExpressionLiteral(pattern)
	if isRegexPattern {
		return rest
	}
	return append([]*ast.Node{}, arguments...)
}

// A string method applied to a value, as in `DOMPurify.sanitize(html).concat(raw)` or `clean.concat(raw)`
// with `const clean = DOMPurify.sanitize(html)`: the receiver may come from the sanitizer, the method
// does not, so the method must not inherit its module. Only a member of the module binding itself
// (`DOMPurify.sanitize`) names the library.
func stringMethodOnValue(call *ast.Node, context *model.SecurityRuleContext) *StaticMemberRead {
	member := FrontendAssessmentStaticMemberRead(secexposure.UnwrapAwaited(call.Expression()))
	if member == nil || !stringMethods[member.Name] {
		return nil
	}
	// A project-defined `toString()` or `concat()` is opaque, so it takes the ordinary call path.
	declarations := MemberDeclarations(*member, context)
	if len(declarations) > 0 && !hasDefaultLibraryDeclaration(declarations, context) {
		return nil
	}
	if isModuleBinding(member.Access.Expression(), context) {
		return nil
	}
	return member
}

func isModuleBinding(expression *ast.Node, context *model.SecurityRuleContext) bool {
	node := secexposure.UnwrapAwaited(expression)
	if node == nil {
		return false
	}
	if annotated := annotatedModule(node, context); annotated != nil && *annotated != "" {
		return true
	}
	return ast.IsIdentifier(node) && ModuleOfDeclaration(firstOf(DeclarationsOf(node, context))) != nil
}

// The result carries its receiver and whatever the arguments insert, unless it escapes every tag opener.
func assessStringMethod(call *ast.Node, method StaticMemberRead, context *model.SecurityRuleContext, depth int) *Assessment {
	name := method.Name
	if (name == "replace" || name == "replaceAll") && isMarkupEscapingReplace(call, name) {
		return nil
	}
	inputs := append([]*ast.Node{method.Access.Expression()}, insertedArguments(call, &name)...)
	return strongest([]*Assessment{assessAll(inputs, context, depth), assessCallbackResults(tsx.Arguments(call), context, depth)})
}

// Only replacing every literal tag opener prevents HTML parsing. A match on an
// ampersand, a substring or a named capture alone leaves tag openers untouched.
func isMarkupEscapingReplace(call *ast.Node, name string) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return false
	}
	pattern, replacement := arguments[0], arguments[1]
	if !ast.IsStringLiteralLike(replacement) {
		return false
	}
	if !markupEscapingReplacement.Test(replacement.Text()) {
		return false
	}
	if ast.IsStringLiteralLike(pattern) {
		return name == "replaceAll" && pattern.Text() == "<"
	}
	return ast.IsRegularExpressionLiteral(pattern) && markupOpenerPattern.Test(pattern.Text())
}

type StaticMemberRead struct {
	Access *ast.Node
	Name   string
}

func FrontendAssessmentStaticMemberRead(node *ast.Node) *StaticMemberRead {
	if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return nil
	}
	name, ok := coresyntaxast.StaticMemberName(node)
	if !ok {
		return nil
	}
	return &StaticMemberRead{Access: node, Name: name}
}

func MemberDeclarations(member StaticMemberRead, context *model.SecurityRuleContext) []*ast.Node {
	access, name := member.Access, member.Name
	if ast.IsPropertyAccessExpression(access) {
		return DeclarationsOf(access.Name(), context)
	}
	// A wrapped bracket key may have no symbol at its literal node. Resolve it on the receiver.
	receiverType := context.Checker.GetTypeAtLocation(access.Expression())
	if ast.IsOptionalChain(access) {
		receiverType = context.Checker.GetNonNullableType(receiverType)
	}
	property := context.Checker.GetPropertyOfType(receiverType, name)
	if property == nil {
		return nil
	}
	return property.Declarations
}

// MemberChainResult is the `{ root, path }` object memberChain returns.
type MemberChainResult struct {
	Root *ast.Node
	Path string
}

// `window.location.hash` -> { root: <window identifier>, path: 'window.location.hash' }.
// includeBracket is the TS default parameter (false when omitted).
func MemberChain(node *ast.Node, includeBracket bool) *MemberChainResult {
	names := []string{}
	current := secexposure.UnwrapAwaited(node)
	for ast.IsPropertyAccessExpression(current) || (includeBracket && ast.IsElementAccessExpression(current)) {
		var name string
		if !includeBracket && ast.IsPropertyAccessExpression(current) {
			name = current.Name().Text()
		} else {
			staticName, ok := coresyntaxast.StaticMemberName(current)
			if !ok {
				return nil
			}
			name = staticName
		}
		if strings.Contains(name, ".") {
			return nil
		}
		names = append([]string{name}, names...)
		current = secexposure.UnwrapAwaited(current.Expression())
	}
	if !ast.IsIdentifier(current) {
		return nil
	}
	return &MemberChainResult{Root: current, Path: strings.Join(append([]string{current.Text()}, names...), ".")}
}

// includeBracket is the TS default parameter (false when omitted).
func UrlControlledLabel(node *ast.Node, context *model.SecurityRuleContext, includeBracket bool) *string {
	chain := MemberChain(node, includeBracket)
	if chain == nil || !DeclaredInDefaultLibrary(chain.Root, context) {
		return nil
	}
	for _, source := range urlControlledPaths {
		if chain.Path == source || strings.HasPrefix(chain.Path, source+".") {
			label := "`" + chain.Path + "`"
			return &label
		}
	}
	return nil
}

func isMessageEventData(member StaticMemberRead, context *model.SecurityRuleContext) bool {
	if member.Name != "data" {
		return false
	}
	if ast.IsElementAccessExpression(member.Access) {
		return DeclaredInDomInterface(MemberDeclarations(member, context), context, messageEventInterfaces)
	}
	symbol := context.Checker.GetTypeAtLocation(member.Access.Expression()).Symbol()
	if symbol == nil || symbol.Name != "MessageEvent" {
		return false
	}
	return hasDefaultLibraryDeclaration(symbol.Declarations, context)
}

func assessMember(node *ast.Node, context *model.SecurityRuleContext, depth int) *Assessment {
	if label := UntrustedMemberLabel(node, context); label != nil && *label != "" {
		return untrustedValue(*label)
	}
	member := FrontendAssessmentStaticMemberRead(node)
	var value *ast.Node
	isLiteral := false
	if member != nil {
		value, isLiteral = secexposure.LiteralMemberValue(node.Expression(), member.Name, context.Checker)
	}
	if isLiteral && value == nil {
		return &UnknownValue
	}
	if value != nil && member != nil && !keepsLiteralMember(node.Expression(), member.Name, context) {
		return &UnknownValue
	}
	if value == nil {
		value = node.Expression()
	}
	return Assess(value, context, depth+1)
}

// `const out = { html: DOMPurify.sanitize(input) }` holds the literal's member only until code writes
// `out.html = input` or hands `out` to something that could; then the initializer no longer tells.
func keepsLiteralMember(receiver *ast.Node, name string, context *model.SecurityRuleContext) bool {
	container := secexposure.UnwrapAwaited(receiver)
	if !ast.IsIdentifier(container) {
		return true
	}
	return coreproject.IsOnlyRead(container, []string{name}, coreproject.ReadContext{
		Checker:        context.Checker,
		IsDeclaredCall: func(call *ast.Node) bool { return false },
	})
}

func UntrustedMemberLabel(node *ast.Node, context *model.SecurityRuleContext) *string {
	if urlLabel := UrlControlledLabel(node, context, true); urlLabel != nil && *urlLabel != "" {
		return urlLabel
	}
	member := FrontendAssessmentStaticMemberRead(node)
	if member == nil {
		return nil
	}
	if isMessageEventData(*member, context) {
		label := "The `postMessage` payload"
		return &label
	}
	if member.Name == "value" && DeclaredInDomInterface(MemberDeclarations(*member, context), context, formFieldInterfaces) {
		label := "A form field value"
		return &label
	}
	return nil
}

func assessIdentifier(identifier *ast.Node, context *model.SecurityRuleContext, depth int) *Assessment {
	declarations := DeclarationsOf(identifier, context)
	if len(declarations) == 0 {
		return &UnknownValue
	}
	if DeclaredInDefaultLibrary(identifier, context) {
		if identifier.Text() == "location" {
			return untrustedValue("`location`")
		}
		return nil
	}
	if isCallbackParameter(declarations[0], context) {
		return nil
	}
	initializer := DeclaredInitializer(identifier, context)
	if initializer == nil {
		return &UnknownValue
	}
	declaration := declarations[0]
	if !ast.IsVariableDeclaration(declaration) || coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return Assess(initializer, context, depth+1)
	}
	// `let html = ''; html = location.hash;`: a later write replaces the initializer's value.
	// `html = html.trim()` reads the variable it writes; the other values already decide its assessment.
	inProgress := variablesInProgress.InFile(context.Context, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	if inProgress[declaration] {
		return nil
	}
	writes, ok := writtenValues(declaration, context)
	if !ok {
		return &UnknownValue
	}
	inProgress[declaration] = true
	defer delete(inProgress, declaration)
	return assessAll(append([]*ast.Node{initializer}, writes...), context, depth)
}

func isRemoteCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := secexposure.UnwrapAwaited(call.Expression())
	if ast.IsIdentifier(callee) && callee.Text() == "fetch" {
		return DeclaredInDefaultLibrary(callee, context)
	}
	module := OriginModule(callee, context, 0)
	return module != nil && remoteModules[*module]
}

// The body of a project function a call names: a function declaration, or a const holding an arrow
// or function expression, followed through an import to the file that defines it.
func projectFunctionOf(callee *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(callee)
	if symbol != nil && coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) {
		if declaration.Body() != nil {
			return declaration
		}
		return nil
	}
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return nil
	}
	initializer := secexposure.UnwrapAwaited(declaration.Initializer())
	if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
		return initializer
	}
	return nil
}

// The values a function returns, skipping the returns of functions nested inside it.
func returnedValues(function *ast.Node) []*ast.Node {
	body := function.Body()
	if body == nil {
		return []*ast.Node{}
	}
	if !ast.IsBlock(body) {
		return []*ast.Node{body}
	}
	values := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) || ast.IsClassLike(node) {
			return
		}
		if ast.IsReturnStatement(node) && node.AsReturnStatement().Expression != nil {
			values = append(values, node.AsReturnStatement().Expression)
		}
		tsx.ForEachChild(node, visit)
	}
	tsx.ForEachChild(body, visit)
	return values
}

func isGenerator(function *ast.Node) bool {
	switch function.Kind {
	case ast.KindFunctionDeclaration:
		return function.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return function.AsFunctionExpression().AsteriskToken != nil
	}
	return false
}

// A project wrapper such as `sanitizeHtml(html) { return DOMPurify.sanitize(html); }`: every value it
// returns is sanitized, escaped or constant, so its result is as safe as the library call inside. A
// wrapper that can hand back its input unchanged is not.
func returnsOnlySafeValues(callee *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	function := projectFunctionOf(callee, context)
	if function == nil || isGenerator(function) || coresyntaxast.HasBitFlag(ast.GetCombinedModifierFlags(function), ast.ModifierFlagsAsync) {
		return false
	}
	returned := returnedValues(function)
	if len(returned) == 0 {
		return false
	}
	values, ok := reachingWrites(returned, context)
	if !ok {
		return false
	}
	for _, value := range values {
		if Assess(value, context, depth+1) != nil {
			return false
		}
	}
	return true
}

// The returned values plus every later write to a `let` or `var` they read: `assess` follows a
// variable through its initializer only, yet `let html = DOMPurify.sanitize(input); if (raw) html = input;
// return html;` can return the raw input. ok is false when such a variable is written in a form this
// cannot assess, such as destructuring or `++`.
func reachingWrites(returned []*ast.Node, context *model.SecurityRuleContext) (values []*ast.Node, ok bool) {
	values = append([]*ast.Node{}, returned...)
	// Initializers are only searched for further variables, as in `const out = html`; `assess` already
	// weighs them.
	searched := append([]*ast.Node{}, returned...)
	followed := map[*ast.Node]bool{}
	for index := 0; index < len(searched); index++ {
		for _, declaration := range readVariables(searched[index], context) {
			if followed[declaration] {
				continue
			}
			followed[declaration] = true
			if declaration.Initializer() != nil {
				searched = append(searched, declaration.Initializer())
			}
			if coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
				continue
			}
			writes, writesOk := writtenValues(declaration, context)
			if !writesOk {
				return nil, false
			}
			values = append(values, writes...)
			searched = append(searched, writes...)
		}
	}
	return values, true
}

// The variable declarations an expression reads, outside the functions nested in it.
func readVariables(expression *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	declarations := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsIdentifier(node) {
			declaration := firstOf(DeclarationsOf(node, context))
			if declaration != nil && ast.IsVariableDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) {
				declarations = append(declarations, declaration)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(expression)
	return declarations
}

// The right-hand sides of every `=`-style write to a variable in its scope; ok is false when another
// kind of write, such as `[html] = parts` or `count++`, also reaches it.
func writtenValues(declaration *ast.Node, context *model.SecurityRuleContext) (writes []*ast.Node, ok bool) {
	symbol := context.Checker.GetSymbolAtLocation(declaration.Name())
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	if symbol == nil || scope == nil {
		return nil, false
	}
	writes = []*ast.Node{}
	unassessable := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if unassessable {
			return
		}
		if ast.IsIdentifier(node) && ast.IsAssignmentTarget(node) && firstOf(DeclarationsOf(node, context)) == declaration {
			assignment := tsx.Parent(node)
			isDirectWrite := false
			if ast.IsBinaryExpression(assignment) {
				binary := assignment.AsBinaryExpression()
				operator := binary.OperatorToken.Kind
				isDirectWrite = binary.Left == node && operator >= ast.KindFirstAssignment && operator <= ast.KindLastAssignment
			}
			if isDirectWrite {
				writes = append(writes, assignment.AsBinaryExpression().Right)
			} else {
				unassessable = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	if unassessable {
		return nil, false
	}
	return writes, true
}

// isRouterQuery is true for the parameters a router's `useSearchParams()` hands back: `params` in
// `const params = useSearchParams()` (Next.js) and in `const [params] = useSearchParams()` (React Router).
func isRouterQuery(expression *ast.Node, context *model.SecurityRuleContext) bool {
	value := secexposure.UnwrapAwaited(expression)
	if ast.IsIdentifier(value) {
		value = secexposure.UnwrapAwaited(DeclaredInitializer(value, context))
	}
	if value == nil || !ast.IsCallExpression(value) {
		return false
	}
	binding := securitybindings.ImportedFrom(secexposure.UnwrapAwaited(value.Expression()), context.Checker)
	return binding != nil && routerModules[binding.Module] && binding.Exported != nil && *binding.Exported == "useSearchParams"
}

// Standard library calls (`decodeURIComponent`, `slice`, `JSON.parse`) pass their inputs through;
// project functions are opaque, so they are never traced.
func assessCall(call *ast.Node, context *model.SecurityRuleContext, depth int) *Assessment {
	if stringMethod := stringMethodOnValue(call, context); stringMethod != nil {
		return assessStringMethod(call, *stringMethod, context, depth)
	}
	arguments := tsx.Arguments(call)
	if isSafeOutputCall(call, context) {
		module := OriginModule(call.Expression(), context, 0)
		key := []*ast.Node{}
		if module != nil && translationModules[*module] && len(arguments) > 0 {
			key = []*ast.Node{arguments[0]}
		}
		values := append(key, unescapedInterpolationValues(call)...)
		return assessAll(values, context, depth)
	}
	if isAngularSanitizeCall(call, context) && len(arguments) > 1 {
		return Assess(arguments[1], context, depth+1)
	}
	if isRemoteCall(call, context) {
		return remoteValue("Fetched data")
	}
	callee := secexposure.UnwrapAwaited(call.Expression())
	method := FrontendAssessmentStaticMemberRead(callee)
	if method == nil && !ast.IsIdentifier(callee) {
		return &UnknownValue
	}
	if method != nil && (method.Name == "get" || method.Name == "getAll") && isRouterQuery(method.Access.Expression(), context) {
		return untrustedValue("A URL query value")
	}
	if ast.IsIdentifier(callee) && returnsOnlySafeValues(callee, context, depth) {
		return nil
	}
	var declarations []*ast.Node
	if method != nil {
		declarations = MemberDeclarations(*method, context)
	} else {
		declarations = DeclarationsOf(callee, context)
	}
	if !hasDefaultLibraryDeclaration(declarations, context) {
		return &UnknownValue
	}
	var inputs []*ast.Node
	if method != nil {
		inputs = append([]*ast.Node{method.Access.Expression()}, insertedArguments(call, &method.Name)...)
	} else {
		inputs = append([]*ast.Node{}, arguments...)
	}
	return strongest([]*Assessment{assessAll(inputs, context, depth), assessCallbackResults(arguments, context, depth)})
}

// Callbacks whose results are being assessed. Their parameters are elements of the receiver, which is assessed itself.
var callbacksInProgress = rule.NewKey[map[*ast.Node]bool]("exposurefrontend.callbacksInProgress")

// assessCallbackResults is for what `items.map((item) => ...)` and `text.replace(pattern, () => ...)` put in their result.
func assessCallbackResults(arguments []*ast.Node, context *model.SecurityRuleContext, depth int) *Assessment {
	inProgress := callbacksInProgress.InFile(context.Context, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	results := []*Assessment{}
	for _, argument := range arguments {
		callback := secexposure.UnwrapAwaited(argument)
		if callback == nil || !(ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) || inProgress[callback] {
			continue
		}
		inProgress[callback] = true
		results = append(results, assessAll(returnedValues(callback), context, depth))
		delete(inProgress, callback)
	}
	return strongest(results)
}

// isCallbackParameter is true for a parameter, or a part of one, of a callback whose results are being assessed.
func isCallbackParameter(declaration *ast.Node, context *model.SecurityRuleContext) bool {
	for declaration != nil && (ast.IsBindingElement(declaration) || ast.IsBindingPattern(declaration)) {
		declaration = tsx.Parent(declaration)
	}
	return declaration != nil && ast.IsParameterDeclaration(declaration) &&
		callbacksInProgress.InFile(context.Context, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })[tsx.Parent(declaration)]
}

func assessCompound(node *ast.Node, context *model.SecurityRuleContext, depth int) *Assessment {
	parts := []*ast.Node{}
	switch {
	case ast.IsTemplateExpression(node):
		for _, span := range node.AsTemplateExpression().TemplateSpans.Nodes {
			parts = append(parts, span.AsTemplateSpan().Expression)
		}
	case ast.IsConditionalExpression(node):
		conditional := node.AsConditionalExpression()
		parts = append(parts, conditional.WhenTrue, conditional.WhenFalse)
	default:
		binary := node.AsBinaryExpression()
		parts = append(parts, binary.Left, binary.Right)
	}
	return assessAll(parts, context, depth)
}

// nil when the value is safe; otherwise { rank, label, reason? }: untrusted (no reason),
// remote or unknown. depth is the TS default parameter (0 when omitted).
func Assess(expression *ast.Node, context *model.SecurityRuleContext, depth int) *Assessment {
	node := secexposure.UnwrapAwaited(expression)
	if node == nil || depth > MAX_DEPTH {
		return &UnknownValue
	}
	if ast.IsStringLiteralLike(node) || ast.IsFunctionLike(node) || hasScalarType(node, context.Checker) {
		return nil
	}
	if ast.IsTemplateExpression(node) || ast.IsConditionalExpression(node) || ast.IsBinaryExpression(node) {
		return assessCompound(node, context, depth)
	}
	if ast.IsCallExpression(node) {
		return assessCall(node, context, depth)
	}
	if ast.IsObjectLiteralExpression(node) || ast.IsArrayLiteralExpression(node) {
		return assessAll(secexposure.LiteralValues(node), context, depth)
	}
	if ast.IsNewExpression(node) {
		return assessAll(tsx.Arguments(node), context, depth)
	}
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		return assessMember(node, context, depth)
	}
	if ast.IsIdentifier(node) {
		return assessIdentifier(node, context, depth)
	}
	return &UnknownValue
}
