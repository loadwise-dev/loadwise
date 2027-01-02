package exposurecors

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposurefrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// FrontendSecurityNamespace names the frontend security checks (see CorsNamespace).
var FrontendSecurityNamespace model.SecurityCheckModule

// Frontend security rules covering React, Angular, Vue and vanilla DOM code.
// Receivers are recognised by their DOM library types or imports, never by variable names.
// The browser has no request object, so a value counts as untrusted when it traces to the URL,
// the referrer, cookies, a postMessage payload or a form field; other dynamic values are contextual.
var reactTypesPath = jsre.MustCompile(`\/node_modules\/(?:@types\/)?(?:react|preact)\/`, "")
var lowerCaseTag = jsre.MustCompile(`^[a-z]`, "")

const storageAdvice = "Store session credentials in `HttpOnly`, `Secure`, `SameSite` cookies instead, so scripts on the page cannot read them."
const deviceStorageAdvice = "Keep credentials in the platform keystore instead, for example with `expo-secure-store` or `react-native-keychain`."
const wildcardReason = "Posting to '*' is harmless for public data; confirm the message carries nothing sensitive, or name the recipient origin."

type sinkReport struct {
	ruleID       string
	sink         string
	advice       string
	hasDomPurify bool
	value        *ast.Node
}

func reportAssessment(node *ast.Node, context *model.SecurityRuleContext, report sinkReport, assessment *exposurefrontend.Assessment) {
	if assessment == nil {
		return
	}
	var details *rule.Object
	if report.hasDomPurify {
		details = rule.NewObject().Set("hasDomPurify", true)
	}
	context.Report(node, report.ruleID,
		assessment.Label+" reaches "+report.sink+" unsanitized, which allows XSS if it holds attacker-controlled input. "+report.advice,
		assessment.Reason, details)
}

func reportDynamicValue(node *ast.Node, context *model.SecurityRuleContext, report sinkReport) {
	reportAssessment(node, context, report, exposurefrontend.Assess(report.value, context, 0))
}

func assignedText(assignment *ast.Node) bool {
	operator := assignment.AsBinaryExpression().OperatorToken.Kind
	return operator == ast.KindEqualsToken || operator == ast.KindPlusEqualsToken
}

func isHtmlHolder(target exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) bool {
	interfaces := map[string]bool{"Element": true, "InnerHTML": true, "ShadowRoot": true}
	receiver := tsx.Unreparse(target.Access.Expression())
	return exposurefrontend.DeclaredInDomInterface(exposurefrontend.MemberDeclarations(target, context), context, interfaces) ||
		secexposure.IsAngularNativeElement(receiver, context.Checker, false) ||
		exposurefrontend.IsUnresolvedVueElementRef(receiver, context.Checker)
}

func frontendSecurityCheckAssignment(node *ast.Node, context *model.SecurityRuleContext) {
	if context.FileContext.IsTestSource || !assignedText(node) {
		return
	}
	assignment := node.AsBinaryExpression()
	target := exposurefrontend.FrontendAssessmentStaticMemberRead(secexposure.UnwrapAwaited(tsx.Unreparse(assignment.Left)))
	if target == nil {
		return
	}
	if target.Name == "onmessage" {
		checkMessageHandlerProperty(node, *target, context)
		return
	}
	if (target.Name != "innerHTML" && target.Name != "outerHTML") || !isHtmlHolder(*target, context) {
		return
	}
	reportDynamicValue(node, context, sinkReport{
		ruleID: "dom-xss-sink",
		sink:   "`" + target.Name + "`",
		value:  tsx.Unreparse(assignment.Right),
		advice: "Use `textContent` for plain text, or sanitize HTML with `DOMPurify.sanitize(...)` first.",
	})
}

func checkDomHtmlMethod(call *ast.Node, member exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) {
	var interfaceName string
	htmlArgument := 0
	switch member.Name {
	case "write", "writeln":
		interfaceName = "Document"
	case "insertAdjacentHTML":
		interfaceName = "Element"
		htmlArgument = 1
	case "createContextualFragment":
		interfaceName = "Range"
	default:
		return
	}
	onAngularElement := member.Name == "insertAdjacentHTML" && secexposure.IsAngularNativeElement(tsx.Unreparse(member.Access.Expression()), context.Checker, false)
	if !onAngularElement && !exposurefrontend.DeclaredInDomInterface(exposurefrontend.MemberDeclarations(member, context), context, map[string]bool{interfaceName: true}) {
		return
	}
	html := astkit.Argument(call, htmlArgument)
	if html == nil {
		return
	}
	reportDynamicValue(call, context, sinkReport{
		ruleID: "dom-xss-sink",
		sink:   "`" + member.Name + "()`",
		value:  html,
		advice: "Build DOM nodes safely or sanitize with `DOMPurify.sanitize(...)` first.",
	})
}

// Angular's `Renderer2.setProperty(el, 'innerHTML', html)` writes the property without sanitizing.
func checkRendererProperty(call *ast.Node, member exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) {
	write := secexposure.RendererHtmlProperty(call, tsx.Unreparse(member.Access.Expression()), context.Checker)
	if write == nil || (write.Property != "innerHTML" && write.Property != "outerHTML") {
		return
	}
	reportDynamicValue(call, context, sinkReport{
		ruleID: "dom-xss-sink",
		sink:   "`Renderer2.setProperty(..., '" + write.Property + "')`",
		value:  tsx.Unreparse(write.Value),
		advice: "Set `'textContent'` for plain text, or sanitize HTML with `DOMPurify.sanitize(...)` first.",
	})
}

// Lit renders `unsafeHTML(x)` and `unsafeSVG(x)` as markup instead of escaped text.
func checkLitDirective(call *ast.Node, context *model.SecurityRuleContext) {
	directive, ok := secexposure.LitUnsafeDirective(call, context.Checker)
	html := astkit.Argument(call, 0)
	if !ok || directive == "" || html == nil {
		return
	}
	reportDynamicValue(call, context, sinkReport{
		ruleID: "dom-xss-sink",
		sink:   "Lit `" + directive + "()`",
		value:  html,
		advice: "Interpolate plain text into the template directly, which Lit escapes, or sanitize with `DOMPurify.sanitize(...)` first.",
	})
}

func checkAngularBypass(call *ast.Node, member exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) {
	origin := exposurefrontend.OriginModule(tsx.Unreparse(call.Expression()), context, 0)
	if origin == nil || *origin != exposurefrontend.ANGULAR_SANITIZER_MODULE {
		return
	}
	report := sinkReport{
		ruleID: "angular-bypass-security-trust",
		sink:   "`" + member.Name + "()`",
		advice: "This disables Angular's built-in sanitization: sanitize the value with `DOMPurify.sanitize(...)` or avoid bypassing `DomSanitizer`.",
	}
	assessment, _ := secexposure.AssessFirstArgument(call, context.Checker, func(value *ast.Node) (*exposurefrontend.Assessment, bool) {
		result := exposurefrontend.Assess(tsx.Unreparse(value), context, 0)
		return result, result != nil
	}, &exposurefrontend.UnknownValue)
	reportAssessment(call, context, report, assessment)
}

func checkStorage(call *ast.Node, member exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) {
	onDevice := secexposure.IsAsyncStorage(tsx.Unreparse(member.Access.Expression()), context.Checker)
	webStorage := !onDevice && exposurefrontend.DeclaredInDomInterface(exposurefrontend.MemberDeclarations(member, context), context, map[string]bool{"Storage": true})
	if !onDevice && !webStorage {
		return
	}
	key := exposurefrontend.StoredCredentialKey(call, context.Checker)
	if key == nil || *key == "" {
		return
	}
	message := "Storing a credential under `" + *key + "`"
	if onDevice {
		message += " in AsyncStorage keeps it unencrypted on the device, where device backups and other code with file access can read it. " + deviceStorageAdvice
	} else {
		message += " in web storage exposes it to any script running on the page (XSS exfiltration). " + storageAdvice
	}
	var details *rule.Object
	if webStorage && storesSignInCredential(call, *key) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.SignInCredentialInWebStorage)
	}
	context.Report(call, "frontend-storage-secret-token", message, "", details)
}

var signInCredentialWords = jsre.MustCompile(`(?:token|jwt|passwd|password)$`, "")

// limitedCredentialWords are values that are not a sign-in credential: useless alone or short-lived (second factor,
// CSRF, page cursors, push registrations), meant to be public or given to guests, already encrypted, a crypto coin, a
// flag such as `showPassword`, or a key that holds a form draft.
var limitedCredentialWords = jsre.MustCompile(`mfa|2fa|otp|two_?factor|temp|tmp|partial|pending|csrf|xsrf|verif|captcha|invit|reset|cursor|page|push|device|fcm|expo|design|form|state|`+
	`publi[cs]|anon|guest|visitor|cart|share|embed|preview|upload|unsub|mapbox|encrypt|cipher|hash|mask|redact|select|swap|chain|wallet|coin|currency|continu|`+
	`(?:^|[^a-z0-9])(?:from|to|input|output|base|quote|last|next|prev|previous|sync|max|site|map|show|hide|has|is|remember|save|use|enable|need|require|no)_`, "")

var camelWordBoundary = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")

func lowerWords(name string) string {
	return jskit.ToLowerCase(camelWordBoundary.Replace(name, func(match *jsre.Match) string {
		before, _ := match.Group(1)
		after, _ := match.Group(2)
		return before + "_" + after
	}))
}

// storesSignInCredential reports whether the stored expression itself is named as a token or password, and neither it
// nor the key names a limited one. A serialised object or a computed value proves nothing.
func storesSignInCredential(call *ast.Node, key string) bool {
	stored := astkit.Argument(call, 1)
	if stored == nil {
		return false
	}
	value := secexposure.UnwrapAwaited(tsx.Unreparse(stored))
	name := ""
	switch {
	case ast.IsIdentifier(value):
		name = value.Text()
	case ast.IsPropertyAccessExpression(value):
		name = value.Name().Text()
	}
	return signInCredentialWords.Test(lowerWords(name)) && !limitedCredentialWords.Test(lowerWords(key)) &&
		!limitedCredentialWords.Test(lowerWords(nodeText(value))) && !underEnvironmentCondition(call)
}

var postedCredentialWords = jsre.MustCompile(`(?:token|jwt|passwd|password|secret)$`, "")

// leaksPostedCredential reports whether the message gives the other window a credential it does not already hold. A
// page posting to itself reaches only itself, and an embedded page that returns the token of its own address or
// properties tells the embedding page what that page passed in. An opener gets there through any link.
func leaksPostedCredential(call *ast.Node, member exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) bool {
	target := secexposure.UnwrapAwaited(tsx.Unreparse(member.Access.Expression()))
	targetName := nodeText(target)
	if ast.IsPropertyAccessExpression(target) {
		targetName = target.Name().Text()
	}
	if targetName == "window" || targetName == "self" || targetName == "globalThis" {
		return false
	}
	pending := []*ast.Node{astkit.Argument(call, 0)}
	for len(pending) > 0 {
		payload := secexposure.UnwrapAwaited(pending[len(pending)-1])
		pending = pending[:len(pending)-1]
		if payload == nil || !ast.IsObjectLiteralExpression(payload) && !ast.IsArrayLiteralExpression(payload) {
			continue
		}
		for _, value := range secexposure.LiteralValues(payload) {
			pending = append(pending, value)
			property := tsx.Parent(value)
			if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
				continue
			}
			key := exposurefrontend.PropertyKey(property)
			words := ""
			if key != nil {
				words = lowerWords(*key)
			}
			if !postedCredentialWords.Test(words) || limitedCredentialWords.Test(words) || limitedCredentialWords.Test(lowerWords(nodeText(value))) {
				continue
			}
			if comesFromCallOrStorage(value, context, 0) || targetName == "opener" && namesValue(value) {
				return true
			}
		}
	}
	return false
}

func namesValue(value *ast.Node) bool {
	value = secexposure.UnwrapAwaited(value)
	return ast.IsIdentifier(value) && value.Text() != "undefined" || ast.IsPropertyAccessExpression(value)
}

const maxCredentialSteps = 5

// comesFromCallOrStorage follows a value to an awaited call or a storage read.
func comesFromCallOrStorage(expression *ast.Node, context *model.SecurityRuleContext, steps int) bool {
	value := unwrap(expression)
	if value == nil || steps > maxCredentialSteps {
		return false
	}
	switch value.Kind {
	case ast.KindAwaitExpression:
		return ast.IsCallExpression(unwrap(value.Expression()))
	case ast.KindCallExpression:
		method, _ := secexposure.MethodName(value)
		return method == "getItem"
	case ast.KindPropertyAccessExpression:
		return comesFromCallOrStorage(value.Expression(), context, steps+1)
	case ast.KindIdentifier:
		declaration := errorValueDeclaration(value, context.Checker)
		for declaration != nil && ast.IsBindingElement(declaration) {
			declaration = tsx.Parent(tsx.Parent(declaration))
		}
		return declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil &&
			comesFromCallOrStorage(declaration.Initializer(), context, steps+1)
	}
	return false
}

func checkPostMessageSender(call *ast.Node, member exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) {
	if !exposurefrontend.DeclaredInDomInterface(exposurefrontend.MemberDeclarations(member, context), context, map[string]bool{"Window": true}) ||
		!exposurefrontend.WildcardTargetOrigin(call) {
		return
	}
	reason := wildcardReason
	var details *rule.Object
	if exposurefrontend.CarriesSensitiveKey(astkit.Argument(call, 0)) {
		reason = ""
		if leaksPostedCredential(call, member, context) && !underEnvironmentCondition(call) {
			details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.CredentialPostedToAnyOrigin)
		}
	}
	context.Report(call, "postmessage-missing-origin-check",
		"Calling `postMessage(..., '*')` delivers the message to whatever origin currently occupies the target window. Name the exact recipient origin instead of `'*'`.",
		reason, details)
}

// `self` is the worker scope in worker files, which have no page to spoof; only a page's own window
// is checked.
func listensOnWindow(member exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext, interfaces map[string]bool) bool {
	receiver := secexposure.UnwrapAwaited(tsx.Unreparse(member.Access.Expression()))
	if ast.IsIdentifier(receiver) && receiver.Text() == "self" {
		return false
	}
	return exposurefrontend.DeclaredInDomInterface(exposurefrontend.MemberDeclarations(member, context), context, interfaces)
}

func checkMessageListener(call *ast.Node, member exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) {
	if len(tsx.Arguments(call)) < 2 || !listensOnWindow(member, context, map[string]bool{"Window": true}) {
		return
	}
	eventName := secexposure.UnwrapAwaited(astkit.Argument(call, 0))
	if !ast.IsStringLiteralLike(eventName) || eventName.Text() != "message" {
		return
	}
	reportMessageListener(call, context, exposurefrontend.AssessMessageListener(astkit.Argument(call, 1), context.Checker))
}

// `window.onmessage = (event) => ...`: the property every window inherits from `WindowEventHandlers`.
// Workers, ports and channels declare their own `onmessage` and are not windows.
func checkMessageHandlerProperty(node *ast.Node, target exposurefrontend.StaticMemberRead, context *model.SecurityRuleContext) {
	assignment := node.AsBinaryExpression()
	if assignment.OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	if !listensOnWindow(target, context, map[string]bool{"WindowEventHandlers": true}) {
		return
	}
	reportMessageListener(node, context, exposurefrontend.AssessMessageListener(tsx.Unreparse(assignment.Right), context.Checker))
}

func frontendSecurityCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	if context.FileContext.IsTestSource {
		return
	}
	callee := secexposure.UnwrapAwaited(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(callee) {
		checkLitDirective(call, context)
		checkHostMessageListener(call, context)
		return
	}
	member := exposurefrontend.FrontendAssessmentStaticMemberRead(callee)
	if member == nil {
		return
	}
	switch member.Name {
	case "bypassSecurityTrustHtml", "bypassSecurityTrustScript", "bypassSecurityTrustUrl", "bypassSecurityTrustResourceUrl", "bypassSecurityTrustStyle":
		checkAngularBypass(call, *member, context)
	case "setItem":
		checkStorage(call, *member, context)
	case "setProperty":
		checkRendererProperty(call, *member, context)
	case "postMessage":
		checkPostMessageSender(call, *member, context)
	case "addEventListener":
		checkMessageListener(call, *member, context)
	default:
		checkDomHtmlMethod(call, *member, context)
	}
}

func importedModules(sourceFile *ast.SourceFile) *jskit.Set[string] {
	modules := jskit.NewSet[string]()
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) && ast.IsStringLiteral(statement.ModuleSpecifier()) {
			modules.Add(statement.ModuleSpecifier().Text())
		}
	}
	return modules
}

var frontendImports = rule.NewKey[[]string]("exposurecors.frontend-imports")

func importsPackage(context *rule.Context, sourceFile *ast.SourceFile, packages []string) bool {
	readModules := func() []string { return importedModules(sourceFile).Values() }
	var modules []string
	if context.File == sourceFile {
		modules = frontendImports.InFile(context, readModules)
	} else {
		modules = readModules()
	}
	for _, module := range modules {
		for _, name := range packages {
			if module == name || strings.HasPrefix(module, name+"/") {
				return true
			}
		}
	}
	return false
}

func isReactAttribute(attribute *ast.Node, context *model.SecurityRuleContext) bool {
	declarations := exposurefrontend.DeclarationsOf(attribute.Name(), context)
	for _, declaration := range declarations {
		if reactTypesPath.Test(system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName())) {
			return true
		}
	}
	sourceFile := ast.GetSourceFileOfNode(attribute)
	reactPackages := []string{"react", "preact"}
	if importsPackage(context.Context, sourceFile, reactPackages) {
		return true
	}
	// The automatic JSX runtime needs no React import. An attribute without resolved types declares
	// only itself; then the project's manifest tells React apart from other JSX.
	for _, declaration := range declarations {
		if ast.GetSourceFileOfNode(declaration) != sourceFile {
			return false
		}
	}
	for _, name := range reactPackages {
		if secexposure.ProjectDeclares(context.FS(), sourceFile.FileName(), name) {
			return true
		}
	}
	return false
}

func htmlProperty(object *ast.Node) *ast.Node {
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			continue
		}
		if key := exposurefrontend.PropertyKey(property); key != nil && *key == "__html" {
			return property
		}
	}
	return nil
}

// Solid sets an element's `innerHTML={html}` prop as written, with no sanitizing.
func checkSolidInnerHtml(attribute *ast.Node, context *model.SecurityRuleContext) {
	tagName := tsx.Parent(tsx.Parent(attribute)).TagName()
	initializer := attribute.Initializer()
	if initializer == nil || !ast.IsJsxExpression(initializer) {
		return
	}
	value := tsx.Unreparse(initializer.Expression())
	if value == nil || !ast.IsIdentifier(tagName) || !lowerCaseTag.Test(tagName.Text()) {
		return
	}
	if !secexposure.IsSolidJsxFile(context.FS(), ast.GetSourceFileOfNode(attribute)) {
		return
	}
	reportDynamicValue(attribute, context, sinkReport{
		ruleID: "dom-xss-sink",
		sink:   "the Solid `innerHTML` prop",
		value:  value,
		advice: "Render the text as a child, which Solid escapes, or sanitize HTML with `DOMPurify.sanitize(...)` first.",
	})
}

func checkJsxAttribute(attribute *ast.Node, context *model.SecurityRuleContext) {
	if context.FileContext.IsTestSource || !ast.IsIdentifier(attribute.Name()) {
		return
	}
	if attribute.Name().Text() == "innerHTML" {
		checkSolidInnerHtml(attribute, context)
		return
	}
	if attribute.Name().Text() != "dangerouslySetInnerHTML" {
		return
	}
	initializer := attribute.Initializer()
	if initializer == nil || !ast.IsJsxExpression(initializer) || initializer.Expression() == nil {
		return
	}
	object := secexposure.UnwrapAwaited(tsx.Unreparse(initializer.Expression()))
	if !ast.IsObjectLiteralExpression(object) {
		return
	}
	property := htmlProperty(object)
	if property == nil || !isReactAttribute(attribute, context) {
		return
	}
	jsonScript := exposurefrontend.IsJsonScript(attribute)
	report := sinkReport{
		ruleID:       "react-dangerously-set-inner-html",
		sink:         "`dangerouslySetInnerHTML`",
		hasDomPurify: !jsonScript && exposurefrontend.HasDomPurifyAt(attribute, context.Checker),
		advice:       "Sanitize with `DOMPurify.sanitize(...)` or render JSX elements instead.",
	}
	if ast.IsShorthandPropertyAssignment(property) {
		report.value = property.Name()
	} else {
		report.value = tsx.Unreparse(property.Initializer())
	}
	if jsonScript {
		report.advice = exposurefrontend.JsonScriptAdvice
	}
	reportDynamicValue(attribute, context, report)
}

// `h('div', { innerHTML })` with `h` imported from vue, or the Vue 2 `domProps: { innerHTML }` form
// in a vue file.
func isVueRenderOptions(property *ast.Node, context *model.SecurityRuleContext) bool {
	owner := tsx.Parent(tsx.Parent(property))
	if ast.IsPropertyAssignment(owner) {
		key := exposurefrontend.PropertyKey(owner)
		return key != nil && *key == "domProps" && importsPackage(context.Context, ast.GetSourceFileOfNode(property), []string{"vue"})
	}
	if !ast.IsCallExpression(owner) || !ast.IsIdentifier(tsx.Unreparse(owner.Expression())) {
		return false
	}
	declarations := exposurefrontend.DeclarationsOf(tsx.Unreparse(owner.Expression()), context)
	if len(declarations) == 0 {
		return false
	}
	module := exposurefrontend.ModuleOfDeclaration(declarations[0])
	return module != nil && *module == "vue"
}

func frontendSecurityCheckProperty(property *ast.Node, context *model.SecurityRuleContext) {
	if context.FileContext.IsTestSource || !ast.IsPropertyAssignment(property) {
		return
	}
	key := exposurefrontend.PropertyKey(property)
	if key == nil || *key != "innerHTML" || !isVueRenderOptions(property, context) {
		return
	}
	reportDynamicValue(property, context, sinkReport{
		ruleID: "vue-v-html-unsanitized",
		sink:   "a Vue render function `innerHTML`",
		value:  tsx.Unreparse(property.Initializer()),
		advice: "Sanitize the HTML with `DOMPurify.sanitize(...)` or render plain text children.",
	})
}
