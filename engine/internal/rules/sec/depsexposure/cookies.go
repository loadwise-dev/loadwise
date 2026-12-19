// Port of lib/security/exposure/cookies.ts.
// cookie-missing-security-flags: a session, token or auth cookie set without httpOnly, secure or
// sameSite.
package depsexposure

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const cookiesRuleId = "cookie-missing-security-flags"

// Matched against each word of a name, so `sid` in residence or `access` in accessibility_mode do
// not count. Joined forms such as PHPSESSID, sessionid and jwttoken are whole words here; no ordinary
// word ends in "token".
var sensitiveNameWord = jsre.MustCompile(
	`^(?:[a-z]*sess(?:ions?)?(?:id)?|sid|[a-z]*tokens?|auth(?:entication|orization)?|jwt|refresh|access)\d*$`, "")
var cookiesAcronymBoundary = jsre.MustCompile(`([A-Z])([A-Z][a-z])`, "g")
var camelCaseBoundary = jsre.MustCompile(`([a-z\d])([A-Z])`, "g")
var wordSeparator = jsre.MustCompile(`[^a-z\d]+`, "")

// Anti-forgery cookies are read by scripts on purpose.
var scriptReadableNamePattern = jsre.MustCompile(`csrf|xsrf`, "i")
var credentialNamePattern = jsre.MustCompile(
	`token|auth|jwt|refresh|access|secret|password|credential|(?:^|[_-])sid$|session(?:[_-]?id)?$`, "i")
var credentialValuePattern = jsre.MustCompile(
	`token|secret|password|passwd|pwd|credential|jwt|bearer|api[-_]?key|private[-_]?key|auth`, "i")
var responseNames = map[string]bool{"res": true, "response": true, "reply": true}
var sessionModules = map[string]bool{
	"express-session":         true,
	"cookie-session":          true,
	"@fastify/session":        true,
	"@fastify/secure-session": true,
	"koa-session":             true,
}

// cookie-session and koa-session read their flags from the options themselves; the other session
// libraries from `cookie`.
var flagsAtTopLevel = map[string]bool{"cookie-session": true, "koa-session": true}

// These restore their default when an option is explicitly `undefined`.
var undefinedKeepsDefaultModules = map[string]bool{"cookie-session": true, "koa-session": true}

const deploymentReason = "Only secure or sameSite is missing; confirm how the deployment sets them."

// cookieFlagContext is CookieFlagContext of cookies.ts.
type cookieFlagContext struct {
	CookieDefaults
	scriptReadable bool
}

// cookieAssessment is CookieAssessment of cookies.ts.
type cookieAssessment struct {
	missing  []string
	definite bool
}

func nameOf(expression *ast.Node) string {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil {
		return ""
	}
	if ast.IsStringLiteralLike(node) || ast.IsIdentifier(node) {
		return node.Text()
	}
	if ast.IsTemplateExpression(node) {
		return node.AsTemplateExpression().Head.Text()
	}
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text()
	}
	return ""
}

func isSensitiveName(name string) bool {
	spaced := cookiesAcronymBoundary.Replace(name, func(match *jsre.Match) string {
		first, _ := match.Group(1)
		second, _ := match.Group(2)
		return first + " " + second
	})
	spaced = camelCaseBoundary.Replace(spaced, func(match *jsre.Match) string {
		first, _ := match.Group(1)
		second, _ := match.Group(2)
		return first + " " + second
	})
	return slices.ContainsFunc(wordSeparator.Split(jskit.ToLowerCase(spaced)), sensitiveNameWord.Test)
}

// isSensitiveCookie: valueArgument is nil where the TS has undefined.
func isSensitiveCookie(nameArgument *ast.Node, valueArgument *ast.Node) bool {
	return isSensitiveName(nameOf(nameArgument)) || (valueArgument != nil && isSensitiveName(nameOf(valueArgument)))
}

// numberOfLiteral is Number(text) of a numeric literal; NaN is reported as ok false.
func numberOfLiteral(text string) (number float64, ok bool) {
	return jskit.ToNumber(text)
}

func isNonPositiveLiteral(expression *ast.Node) bool {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil {
		return false
	}
	if ast.IsNumericLiteral(node) {
		number, ok := numberOfLiteral(node.Text())
		return ok && number <= 0
	}
	if !ast.IsPrefixUnaryExpression(node) {
		return false
	}
	unary := node.AsPrefixUnaryExpression()
	return unary.Operator == ast.KindMinusToken && ast.IsNumericLiteral(sharedmisc.UnwrapExpression(unary.Operand))
}

func isEpochDate(expression *ast.Node) bool {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil || !ast.IsNewExpression(node) || !ast.IsIdentifier(node.Expression()) || node.Expression().Text() != "Date" {
		return false
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return false
	}
	first := sharedmisc.UnwrapExpression(arguments[0])
	if first == nil || !ast.IsNumericLiteral(first) {
		return false
	}
	number, ok := numberOfLiteral(first.Text())
	return ok && number == 0
}

// Clearing a cookie on logout (`res.cookie('sid', "", { maxAge: 0 })` or `expires: new Date(0)`)
// deletes the cookie rather than setting a session. options is nil where the TS has undefined.
func isClearingCookie(valueArgument *ast.Node, options *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(valueArgument)
	if (ast.IsStringLiteralLike(value) && value.Text() == "") ||
		value.Kind == ast.KindNullKeyword ||
		(ast.IsIdentifier(value) && value.Text() == "undefined") {
		return true
	}
	if options == nil {
		return false
	}
	if maxAge := secexposure.LiteralsFindProperty(options, "maxAge"); maxAge != nil && isNonPositiveLiteral(maxAge.Value) {
		return true
	}
	expires := secexposure.LiteralsFindProperty(options, "expires")
	return expires != nil && isEpochDate(expires.Value)
}

func isUndefinedLiteral(node *ast.Node) bool {
	return node != nil && ast.IsIdentifier(node) && node.Text() == "undefined"
}

// `false`, or an explicit `undefined`, which overrides the library default and drops the attribute.
func isUnset(node *ast.Node) bool {
	return secexposure.IsFalse(node) || isUndefinedLiteral(node)
}

// valueOf is `found?.value`.
func valueOf(found *secexposure.FoundProperty) *ast.Node {
	if found == nil {
		return nil
	}
	return found.Value
}

// What a cookie options literal leaves out. A `...Default` is true where the library already sets
// that flag. options is nil where the TS has undefined.
func assess(options *ast.Node, flagContext cookieFlagContext) cookieAssessment {
	missing := []string{}
	definite := false
	// An `undefined` option the library replaces with its default counts as not given.
	option := func(name string) *secexposure.FoundProperty {
		var found *secexposure.FoundProperty
		if options != nil {
			found = secexposure.LiteralsFindProperty(options, name)
		}
		if found != nil && flagContext.UndefinedKeepsDefault && isUndefinedLiteral(found.Value) {
			return nil
		}
		return found
	}
	httpOnly := option("httpOnly")
	if !flagContext.scriptReadable && (isUnset(valueOf(httpOnly)) || (httpOnly == nil && !flagContext.HttpOnlyDefault)) {
		missing = append(missing, "httpOnly")
		definite = true
	}
	secure := option("secure")
	if !flagContext.SecureForced && (isUnset(valueOf(secure)) || (secure == nil && !flagContext.SecureDefault)) {
		missing = append(missing, "secure")
	}
	if !flagContext.SecureForced && secexposure.IsFalse(valueOf(secure)) {
		definite = true
	}
	sameSite := option("sameSite")
	if isUnset(valueOf(sameSite)) || (sameSite == nil && !flagContext.SameSiteDefault) {
		missing = append(missing, "sameSite")
	}
	return cookieAssessment{missing: missing, definite: definite}
}

// flagGuidance is `flagGuidance[flag] ?? flag`.
func flagGuidance(flag string) string {
	switch flag {
	case "httpOnly":
		return "`httpOnly: true` so scripts cannot read it"
	case "secure":
		return "`secure: true` in production"
	case "sameSite":
		return "`sameSite: 'lax'` or stricter"
	}
	return flag
}

func joinList(items []string) string {
	if len(items) <= 1 {
		if len(items) == 0 {
			return ""
		}
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// IsScriptReadableCookieName is isScriptReadableCookieName of cookies.ts.
func IsScriptReadableCookieName(expression *ast.Node) bool {
	return scriptReadableNamePattern.Test(nameOf(expression))
}

func isNullishLiteral(expression *ast.Node) bool {
	node := sharedmisc.UnwrapExpression(expression)
	return node.Kind == ast.KindNullKeyword || (ast.IsIdentifier(node) && node.Text() == "undefined")
}

func propertyNameOf(name *ast.Node) string {
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) || ast.IsNumericLiteral(name) {
		return name.Text()
	}
	if ast.IsComputedPropertyName(name) {
		return nameOf(name.Expression())
	}
	return ""
}

func isNonCredentialMetadataValue(expression *ast.Node) bool {
	node := sharedmisc.UnwrapExpression(expression)
	if credentialValuePattern.Test(nameOf(node)) {
		return false
	}
	if !ast.IsObjectLiteralExpression(node) {
		return true
	}
	for _, property := range node.Properties() {
		if ast.IsPropertyAssignment(property) {
			propName := propertyNameOf(property.Name())
			if credentialValuePattern.Test(propName) || !isNonCredentialMetadataValue(property.Initializer()) {
				return false
			}
		} else if ast.IsShorthandPropertyAssignment(property) && credentialValuePattern.Test(property.Name().Text()) {
			return false
		} else if ast.IsSpreadAssignment(property) && !isNonCredentialMetadataValue(property.Expression()) {
			return false
		}
	}
	return true
}

// isSerializedMetadata: expression is nil where the TS has undefined.
func isSerializedMetadata(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if expression == nil || depth > 4 {
		return false
	}
	node := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(node) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(node); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
			return false
		}
		return isSerializedMetadata(declaration.Initializer(), typeChecker, depth+1)
	}
	if ast.IsConditionalExpression(node) {
		conditional := node.AsConditionalExpression()
		whenTrueNullish := isNullishLiteral(conditional.WhenTrue)
		whenFalseNullish := isNullishLiteral(conditional.WhenFalse)
		if whenTrueNullish && whenFalseNullish {
			return false
		}
		return (whenTrueNullish || isSerializedMetadata(conditional.WhenTrue, typeChecker, depth+1)) &&
			(whenFalseNullish || isSerializedMetadata(conditional.WhenFalse, typeChecker, depth+1))
	}
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(node.Expression())
	arguments := tsx.Arguments(node)
	if ast.IsIdentifier(callee) && callee.Text() == "encodeURIComponent" && len(arguments) >= 1 {
		return isSerializedMetadata(arguments[0], typeChecker, depth+1)
	}
	if ast.IsPropertyAccessExpression(callee) &&
		ast.IsIdentifier(callee.Expression()) &&
		callee.Expression().Text() == "JSON" &&
		callee.Name().Text() == "stringify" &&
		len(arguments) >= 1 {
		return isNonCredentialMetadataValue(arguments[0])
	}
	return false
}

func isScriptReadableMetadataCookie(nameArgument *ast.Node, valueArgument *ast.Node, options *ast.Node, typeChecker *checker.Checker) bool {
	if options == nil || !secexposure.IsFalse(valueOf(secexposure.LiteralsFindProperty(options, "httpOnly"))) {
		return false
	}
	if credentialNamePattern.Test(nameOf(nameArgument)) {
		return false
	}
	return isSerializedMetadata(valueArgument, typeChecker, 0)
}

func cookiesReport(node *ast.Node, context *rule.Context, assessment cookieAssessment) {
	if len(assessment.missing) == 0 {
		return
	}
	flags := strings.Join(assessment.missing, ", ")
	guidanceParts := make([]string, len(assessment.missing))
	for index, flag := range assessment.missing {
		guidanceParts[index] = flagGuidance(flag)
	}
	message := "This session cookie is set without " + flags + ". Add " + joinList(guidanceParts) + "."
	reason := deploymentReason
	if assessment.definite {
		reason = ""
	}
	context.Report(node, cookiesRuleId, message, reason, nil)
}

// `res.cookie(name, value, options)`, `reply.setCookie(...)`, `ctx.cookies.set(...)`, Next's
// `cookies().set(...)`, `cookie.serialize(...)`.
func cookieCallForm(call *ast.Node, context *rule.Context) *CookieDefaults {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || len(tsx.Arguments(call)) < 2 {
		return serializeForm(call, context)
	}
	method := callee.Name().Text()
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if method == "cookie" {
		rootName, _ := secexposure.ChainRootName(receiver)
		if responseNames[rootName] {
			return &CookieDefaults{HttpOnlyDefault: false}
		}
	}
	if method == "setCookie" {
		return &CookieDefaults{HttpOnlyDefault: false}
	}
	if method == "set" {
		return cookieStoreDefaults(receiver, context)
	}
	return serializeForm(call, context)
}

func serializeForm(call *ast.Node, context *rule.Context) *CookieDefaults {
	if len(tsx.Arguments(call)) < 2 {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() != "serialize" {
		return nil
	}
	info := securityContextOf(context).LibraryCall(call)
	isSerialize := info != nil && info.Module != nil && *info.Module == "cookie" &&
		((info.Method != nil && *info.Method == "serialize") || (info.Exported != nil && *info.Exported == "serialize"))
	if isSerialize {
		return &CookieDefaults{HttpOnlyDefault: false}
	}
	return nil
}

func checkCookieWrite(write *CookieWrite, context *rule.Context) {
	nameArgument, valueArgument, optionsArgument := write.Name, write.Value, write.Options
	if !write.AlwaysSensitive && (nameArgument == nil || !isSensitiveCookie(nameArgument, valueArgument)) {
		return
	}
	var options *ast.Node
	if optionsArgument != nil {
		options = secexposure.ObjectLiteralOf(optionsArgument, context.Checker)
		if options == nil || !secexposure.IsFullyLiteral(options) {
			return
		}
	}
	if valueArgument != nil && isClearingCookie(valueArgument, options) {
		return
	}
	scriptReadable := nameArgument != nil &&
		(scriptReadableNamePattern.Test(nameOf(nameArgument)) ||
			(valueArgument != nil && isScriptReadableMetadataCookie(nameArgument, valueArgument, options, context.Checker)))
	cookiesReport(write.Node, context, assess(options, cookieFlagContext{CookieDefaults: write.Defaults, scriptReadable: scriptReadable}))
}

func checkCookieCall(call *ast.Node, context *rule.Context) {
	if framework := FrameworkCookieWrite(call, context); framework != nil {
		checkCookieWrite(framework, context)
		return
	}
	defaults := cookieCallForm(call, context)
	if defaults == nil {
		return
	}
	arguments := tsx.Arguments(call)
	callee := sharedmisc.UnwrapExpression(call.Expression())
	node := callee
	if ast.IsPropertyAccessExpression(callee) {
		node = callee.Name()
	}
	checkCookieWrite(&CookieWrite{
		Node:     node,
		Name:     argumentAt(arguments, 0),
		Value:    argumentAt(arguments, 1),
		Options:  argumentAt(arguments, 2),
		Defaults: *defaults,
	}, context)
}

// sessionOptionsOf is `{ options, module }` of sessionOptions; found is false where the TS returns undefined.
type sessionOptionsOf struct {
	options *ast.Node
	module  string
}

func sessionOptions(call *ast.Node, context *rule.Context) (session sessionOptionsOf, found bool) {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	var factory *ast.Node
	if ast.IsIdentifier(callee) {
		factory = callee
	}
	arguments := tsx.Arguments(call)
	optionsArgument := argumentAt(arguments, 0)
	plugin := sharedmisc.UnwrapExpression(argumentAt(arguments, 0))
	if method, _ := secexposure.MethodName(call); method == "register" && plugin != nil && ast.IsIdentifier(plugin) {
		factory = plugin
		optionsArgument = argumentAt(arguments, 1)
	}
	module := ""
	if factory != nil {
		if binding := securitybindings.ImportedFrom(factory, context.Checker); binding != nil {
			module = binding.Module
		}
	}
	if module == "" || !sessionModules[module] {
		return sessionOptionsOf{}, false
	}
	// koa-session takes `session(options, app)` and, in older code, `session(app, options)`.
	options := secexposure.ObjectLiteralOf(optionsArgument, context.Checker)
	if options == nil && module == "koa-session" {
		options = secexposure.ObjectLiteralOf(argumentAt(arguments, 1), context.Checker)
	}
	return sessionOptionsOf{options: options, module: module}, true
}

// Session middleware options: `session({ cookie: { secure: false } })`.
func checkSessionCall(call *ast.Node, context *rule.Context) {
	session, found := sessionOptions(call, context)
	if !found || session.options == nil || !secexposure.IsFullyLiteral(session.options) {
		return
	}
	var flaggedNode, flaggedOptions *ast.Node
	if flagsAtTopLevel[session.module] {
		flaggedNode, flaggedOptions = call, session.options
	} else {
		cookie := secexposure.LiteralsFindProperty(session.options, "cookie")
		if cookie == nil && (session.module == "express-session" || session.module == "@fastify/session") {
			flaggedNode, flaggedOptions = call, nil
		} else {
			var options *ast.Node
			if cookie != nil {
				options = secexposure.ObjectLiteralOf(cookie.Value, context.Checker)
			}
			if options == nil {
				return
			}
			flaggedNode, flaggedOptions = cookie.Property, options
		}
	}
	if flaggedOptions != nil && !secexposure.IsFullyLiteral(flaggedOptions) {
		return
	}
	cookiesReport(flaggedNode, context, assess(flaggedOptions, cookieFlagContext{
		CookieDefaults: CookieDefaults{HttpOnlyDefault: true, UndefinedKeepsDefault: undefinedKeepsDefaultModules[session.module]},
	}))
}

// `cookie.stringifySetCookie({ name, value, ...flags })` (cookie v1) states the flags in one object.
func checkStringifySetCookie(call *ast.Node, context *rule.Context) {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	called := ""
	if ast.IsPropertyAccessExpression(callee) {
		called = callee.Name().Text()
	} else if ast.IsIdentifier(callee) {
		called = callee.Text()
	}
	if called != "stringifySetCookie" {
		return
	}
	info := securityContextOf(context).LibraryCall(call)
	if info == nil || info.Module == nil || *info.Module != "cookie" {
		return
	}
	// `(info.method ?? info.exported) !== 'stringifySetCookie'`
	target := info.Method
	if target == nil {
		target = info.Exported
	}
	if target == nil || *target != "stringifySetCookie" {
		return
	}
	options := secexposure.ObjectLiteralOf(argumentAt(tsx.Arguments(call), 0), context.Checker)
	if options == nil || !secexposure.IsFullyLiteral(options) {
		return
	}
	name := valueOf(secexposure.LiteralsFindProperty(options, "name"))
	value := valueOf(secexposure.LiteralsFindProperty(options, "value"))
	if name == nil || value == nil || !isSensitiveCookie(name, value) || isClearingCookie(value, options) {
		return
	}
	scriptReadable := scriptReadableNamePattern.Test(nameOf(name)) ||
		isScriptReadableMetadataCookie(name, value, options, context.Checker)
	cookiesReport(callee, context, assess(options, cookieFlagContext{
		CookieDefaults: CookieDefaults{HttpOnlyDefault: false},
		scriptReadable: scriptReadable,
	}))
}

var setCookieWriters = map[string]bool{"setHeader": true, "set": true, "header": true, "append": true, "appendHeader": true}
var koaContextNames = map[string]bool{"ctx": true, "context": true}
var clearingAttributePattern = jsre.MustCompile(`;\s*(?:max-age\s*=\s*(?:0|-\d+)\s*(?:;|$)|expires\s*=\s*thu,\s*0?1 jan 1970)`, "i")

// headerPiece is one element of `(string | undefined)[]`: literal text, or an unknown value (literal false).
type headerPiece struct {
	text    string
	literal bool
}

// The pieces of `'sid=' + id + '; HttpOnly'` or a template: literal text, or undefined for a value.
func stringPieces(expression *ast.Node) []headerPiece {
	node := sharedmisc.UnwrapExpression(expression)
	if ast.IsStringLiteralLike(node) {
		return []headerPiece{{text: node.Text(), literal: true}}
	}
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := node.AsBinaryExpression()
		return append(stringPieces(binary.Left), stringPieces(binary.Right)...)
	}
	if ast.IsTemplateExpression(node) {
		template := node.AsTemplateExpression()
		pieces := []headerPiece{{text: template.Head.Text(), literal: true}}
		for _, span := range template.TemplateSpans.Nodes {
			pieces = append(pieces, headerPiece{}, headerPiece{text: span.AsTemplateSpan().Literal.Text(), literal: true})
		}
		return pieces
	}
	return []headerPiece{{}}
}

// headerCookieOf is HeaderCookie of cookies.ts.
type headerCookieOf struct {
	name       string
	attributes string
	empty      bool
}

// A hand-built cookie whose name and attributes are all literal text; ok is false when any attribute
// could come from a variable. A second value carries attributes whatever literal text precedes it
// (`'sid=' + id + flags`, `'sid=' + id + '-' + flags` with `flags = '; HttpOnly'`).
func headerCookie(expression *ast.Node) (cookie headerCookieOf, ok bool) {
	pieces := stringPieces(expression)
	first := pieces[0]
	nameEnd := -1
	if first.literal {
		nameEnd = strings.Index(first.text, "=")
	}
	if !first.literal || nameEnd <= 0 {
		return headerCookieOf{}, false
	}
	text := first.text
	attributesStarted := strings.Contains(first.text, ";")
	afterValue := false
	for _, piece := range pieces[1:] {
		if !piece.literal {
			if attributesStarted || afterValue {
				return headerCookieOf{}, false
			}
			text += "\x00"
			afterValue = true
			continue
		}
		text += piece.text
		attributesStarted = attributesStarted || strings.Contains(piece.text, ";")
	}
	valueEnd := strings.Index(text, ";")
	// JS slice yields "" when the end lies before the start (`'a;b=c'`); Go would panic.
	var value string
	if valueEnd < 0 {
		value = text[nameEnd+1:]
	} else if valueEnd > nameEnd+1 {
		value = text[nameEnd+1 : valueEnd]
	}
	attributes := ""
	if valueEnd >= 0 {
		attributes = text[valueEnd:]
	}
	trimmedValue := jskit.Trim(value)
	return headerCookieOf{
		name:       jskit.Trim(first.text[:nameEnd]),
		attributes: attributes,
		empty:      trimmedValue == "" || trimmedValue == `""`,
	}, true
}

var httpOnlyAttribute = jsre.MustCompile(`;\s*httponly\s*(?:;|$)`, "i")
var secureAttribute = jsre.MustCompile(`;\s*secure\s*(?:;|$)`, "i")
var sameSiteAttribute = jsre.MustCompile(`;\s*samesite\s*=`, "i")

func assessHeader(attributes string, scriptReadable bool) cookieAssessment {
	missing := []string{}
	httpOnly := httpOnlyAttribute.Test(attributes)
	if !scriptReadable && !httpOnly {
		missing = append(missing, "httpOnly")
	}
	if !secureAttribute.Test(attributes) {
		missing = append(missing, "secure")
	}
	if !sameSiteAttribute.Test(attributes) {
		missing = append(missing, "sameSite")
	}
	return cookieAssessment{missing: missing, definite: !scriptReadable && !httpOnly}
}

func checkHeaderCookie(node *ast.Node, value *ast.Node, context *rule.Context) {
	cookie, ok := headerCookie(value)
	if !ok || cookie.empty || clearingAttributePattern.Test(cookie.attributes) {
		return
	}
	if !isSensitiveName(cookie.name) {
		return
	}
	cookiesReport(node, context, assessHeader(cookie.attributes, scriptReadableNamePattern.Test(cookie.name)))
}

func checkHeaderValue(node *ast.Node, value *ast.Node, context *rule.Context) {
	values := sharedmisc.UnwrapExpression(value)
	if !ast.IsArrayLiteralExpression(values) {
		checkHeaderCookie(node, value, context)
		return
	}
	for _, element := range values.Elements() {
		checkHeaderCookie(node, element, context)
	}
}

func isSetCookieName(expression *ast.Node) bool {
	node := sharedmisc.UnwrapExpression(expression)
	return node != nil && ast.IsStringLiteralLike(node) && jskit.ToLowerCase(node.Text()) == "set-cookie"
}

// `res.setHeader('Set-Cookie', 'sid=' + id + '; HttpOnly')`, `ctx.set(...)`, `reply.header(...)` and
// `res.writeHead(200, { 'Set-Cookie': ... })`.
func checkSetCookieHeader(call *ast.Node, context *rule.Context) {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return
	}
	root, _ := secexposure.ChainRootName(callee.Expression())
	if !responseNames[root] && !koaContextNames[root] {
		return
	}
	method := callee.Name().Text()
	arguments := tsx.Arguments(call)
	if setCookieWriters[method] && isSetCookieName(argumentAt(arguments, 0)) && argumentAt(arguments, 1) != nil {
		checkHeaderValue(callee.Name(), arguments[1], context)
		return
	}
	if method != "writeHead" {
		return
	}
	var lastArgument *ast.Node
	if len(arguments) > 0 {
		lastArgument = arguments[len(arguments)-1]
	}
	headers := secexposure.ObjectLiteralOf(lastArgument, context.Checker)
	if headers == nil {
		return
	}
	// A spread or computed key could replace the Set-Cookie header; the last literal one wins otherwise.
	overridable := slices.ContainsFunc(headers.Properties(), func(property *ast.Node) bool {
		return ast.IsSpreadAssignment(property) || (property.Name() != nil && ast.IsComputedPropertyName(property.Name()))
	})
	if overridable {
		return
	}
	properties := headers.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsPropertyAssignment(property) && jskit.ToLowerCase(propertyNameOf(property.Name())) == "set-cookie" {
			checkHeaderValue(callee.Name(), property.Initializer(), context)
			return
		}
	}
}

// CookiesCheckCall is checkCall of cookies.ts (Namespace.checkCall).
func CookiesCheckCall(call *ast.Node, context *rule.Context) {
	checkCookieCall(call, context)
	checkSessionCall(call, context)
	checkStringifySetCookie(call, context)
	checkSetCookieHeader(call, context)
}
