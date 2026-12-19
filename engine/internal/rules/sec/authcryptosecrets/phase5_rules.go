// Port of lib/security/phase5-rules.ts.
//
// Phase 5 security rules: Next.js Server Actions, SSRF redirect bypass, VM sandbox escape,
// weak JWT secret literals, unbounded GraphQL batching, and cookie auth without CSRF.
package authcryptosecrets

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptoplaintext"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/filesindex"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/requestforgeryrootcookie"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreproject"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestforgeryupload"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var (
	authCallPattern = jsre.MustCompile(`^(?:getSession|getServerSession|auth|currentUser|requireAuth|verifySession|getAuth|requireSession|requireUser|authenticate|authorize|validateSession|verifyAuth|ensureAuth|checkAuth|withAuth)$`, "i")
	authHocPattern  = jsre.MustCompile(`^(?:withAuth|authAction|authenticatedAction|protectedAction)$`, "i")
	// A read name alone cannot establish that the action is safe to expose.
	publicAuthActionPattern = jsre.MustCompile(`^(?:log[-_]?in|sign[-_]?(?:in|up)|register|forgot[-_]?password|reset[-_]?password)(?:user|account)?(?:with[a-z]+)?(?:action)?$`, "i")
	readActionPattern       = jsre.MustCompile(`^(?:get|list|search|find|fetch|load|read|query|count)(?:[A-Z_]|$)`, "")
	readMethods             = map[string]bool{"findMany": true, "findFirst": true, "findUnique": true, "findOne": true, "findAll": true, "count": true, "aggregate": true}
	// An action that is itself a credential check (`verifyPassword`) is reachable before any session.
	credentialCheckActionPattern = jsre.MustCompile(`^(?:verify|check|validate)\w*(?:Password|Passcode|Pin|Otp|Code|Token|Grant)(?:Action)?$`, "")
	// A verification helper that receives one of the action's own arguments (`verifyGrant(grant)`).
	credentialVerifyCallPattern = jsre.MustCompile(`^verify\w*(?:Password|Token|Grant|Jwt|Signature|Credential)$`, "")
	vmUnsafeMethods             = map[string]bool{"runInNewContext": true, "runInThisContext": true, "runInContext": true, "compileFunction": true}
	vmConstructors              = map[string]bool{"Script": true, "SourceTextModule": true}
	vm2Classes                  = map[string]bool{"NodeVM": true, "VM": true}
	graphqlFactories            = map[string]bool{"createYoga": true, "graphqlHTTP": true}
	graphqlLimitPattern         = jsre.MustCompile(`(?:depthLimit|complexity|costAnalysis|queryComplexity|maxBatchSize|batchLimit)`, "i")
	// A single static parser call can receive untrusted data without executing it as JavaScript.
	// Keep it visible for review, since the parser itself can still execute code.
	parserCall = jsre.MustCompile(`^([\w$]+)((?:\.[\w$]+)*\.(?:parse|parseString|fromString))\(\s*([\w$]+)(?:\s*,\s*\{\s*([\w$]+)\s*\})?\s*\);?$`, "")

	jwtModules = map[string]bool{"jsonwebtoken": true, "jose": true, "@nestjs/jwt": true, "hono/jwt": true, "fast-jwt": true}
	// jwtCalleeNames keeps the TypeScript set's order, which nothing iterates.
	jwtCalleeNames = map[string]bool{
		"jwtVerify": true, "sign": true, "signAsync": true, "verify": true, "verifyAsync": true, "register": true,
		"forRoot": true, "createSigner": true, "createVerifier": true,
	}
	fastJwtFactories = map[string]bool{"createSigner": true, "createVerifier": true}
)

const (
	credentialCheckActionReason = "The action is itself a credential check that visitors reach before signing in. Confirm it limits attempts and returns nothing private."
	credentialVerifyCallReason  = "The action verifies a credential passed as its argument. Confirm that check gates everything the action returns or changes."
	readActionReason            = "This action appears read-only. Confirm that its response contains only public data."
)

var jwtWeakTokens = []string{"secret", "password", "changeme", "123456", "default", "testkey", "qwerty"}

// unwrapExpr is unwrapExpr of phase5-rules.ts: parentheses and `as`, nothing else. A nil expression returns nil.
func unwrapExpr(expression *ast.Node) *ast.Node {
	current := tsx.Unreparse(expression)
	for current != nil && (ast.IsParenthesizedExpression(current) || ast.IsAsExpression(current)) {
		current = tsx.Unreparse(current.Expression())
	}
	return current
}

// getCalleeName: "" is the TS undefined. `call` is a CallExpression or NewExpression.
func getCalleeName(call *ast.Node) string {
	callee := unwrapExpr(call.Expression())
	if callee == nil {
		return ""
	}
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}

// getCalleeObjectName: "" is the TS undefined.
func getCalleeObjectName(call *ast.Node) string {
	callee := unwrapExpr(call.Expression())
	if callee == nil || !ast.IsPropertyAccessExpression(callee) {
		return ""
	}
	target := unwrapExpr(callee.Expression())
	if target != nil && ast.IsIdentifier(target) {
		return target.Text()
	}
	return ""
}

// getStringLiteral: ok is false for the TS undefined.
func getStringLiteral(expression *ast.Node) (string, bool) {
	unwrapped := unwrapExpr(expression)
	if unwrapped == nil {
		return "", false
	}
	if ast.IsStringLiteral(unwrapped) || ast.IsNoSubstitutionTemplateLiteral(unwrapped) {
		return unwrapped.Text(), true
	}
	return "", false
}

func isStaticStringLike(expression *ast.Node) bool {
	unwrapped := unwrapExpr(expression)
	if unwrapped == nil {
		return false
	}
	if ast.IsStringLiteral(unwrapped) || ast.IsNoSubstitutionTemplateLiteral(unwrapped) {
		return true
	}
	if ast.IsBinaryExpression(unwrapped) && unwrapped.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		return isStaticStringLike(unwrapped.AsBinaryExpression().Left) && isStaticStringLike(unwrapped.AsBinaryExpression().Right)
	}
	return false
}

// resolveConstString: ok is false for the TS undefined.
func resolveConstString(expression *ast.Node, depth int) (string, bool) {
	if direct, ok := getStringLiteral(expression); ok {
		return direct, true
	}
	unwrapped := unwrapExpr(expression)
	if unwrapped == nil || !ast.IsIdentifier(unwrapped) || depth > 3 {
		return "", false
	}
	binding := securitybindings.FindLexicalDeclaration(unwrapped)
	if binding == nil || binding.Kind != securitybindings.LexicalDeclarationKindConst {
		return "", false
	}
	return resolveConstString(binding.Initializer, depth+1)
}

// getProperty: nil is the TS undefined.
func getProperty(object *ast.Node, name string) *ast.Node {
	for _, property := range object.Properties() {
		if ast.IsPropertyAssignment(property) {
			key := ""
			hasKey := false
			if ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name()) {
				key, hasKey = property.Name().Text(), true
			}
			if hasKey && key == name {
				return property.Initializer()
			}
		} else if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() == name {
			return property.Name()
		}
	}
	return nil
}

func isBooleanLiteral(expression *ast.Node, expected bool) bool {
	unwrapped := unwrapExpr(expression)
	if unwrapped == nil {
		return false
	}
	if expected {
		return unwrapped.Kind == ast.KindTrueKeyword
	}
	return unwrapped.Kind == ast.KindFalseKeyword
}

func hasDirective(statements []*ast.Node, directive string) bool {
	for _, statement := range statements {
		if !ast.IsExpressionStatement(statement) {
			break
		}
		text, ok := getStringLiteral(statement.Expression())
		if !ok {
			break
		}
		if text == directive {
			return true
		}
	}
	return false
}

func hasAsyncModifier(node *ast.Node) bool {
	return ast.CanHaveModifiers(node) && ast.HasSyntacticModifier(node, ast.ModifierFlagsAsync)
}

func hasExportModifier(node *ast.Node) bool {
	return ast.CanHaveModifiers(node) && ast.HasSyntacticModifier(node, ast.ModifierFlagsExport)
}

func containsAuthCall(root *ast.Node) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsCallExpression(node) {
			name := getCalleeName(node)
			if name != "" && authCallPattern.Test(name) {
				found = true
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

func callsVerifierOnParameter(function *ast.Node) bool {
	body := function.Body()
	if body == nil {
		return false
	}
	parameterNames := map[string]bool{}
	for _, parameter := range tsx.Parameters(function) {
		if ast.IsIdentifier(parameter.Name()) {
			parameterNames[parameter.Name().Text()] = true
		}
	}
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsCallExpression(node) {
			name := getCalleeName(node)
			passesParameter := slices.ContainsFunc(tsx.Arguments(node), func(argument *ast.Node) bool {
				value := unwrapExpr(argument)
				return value != nil && ast.IsIdentifier(value) && parameterNames[value.Text()]
			})
			if name != "" && credentialVerifyCallPattern.Test(name) && passesParameter {
				found = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return found
}

func isWrappedInAuthHoc(function *ast.Node) bool {
	parent := tsx.Parent(function)
	if parent == nil || !ast.IsCallExpression(parent) {
		return false
	}
	name := getCalleeName(parent)
	return name != "" && authHocPattern.Test(name)
}

// actionName: ok is false for the TS undefined.
func actionName(function *ast.Node) (string, bool) {
	if name := function.Name(); name != nil {
		return name.Text(), true
	}
	parent := tsx.Parent(function)
	if parent != nil && ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		return parent.Name().Text(), true
	}
	return "", false
}

func hasUnverifiedCall(root *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		// A declaration by itself runs no code. Invoking a helper still requires verification.
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) {
			callee := sharedmisc.UnwrapExpression(node.Expression())
			if !ast.IsPropertyAccessExpression(callee) || !readMethods[callee.Name().Text()] {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(root)
}

func separateActionExports(sourceFile *ast.SourceFile, context *model.SecurityRuleContext) map[*ast.Node]bool {
	declarations := map[*ast.Node]bool{}
	addLocal := func(reference *ast.Node) {
		symbol := taintpath.ExportedLocal(reference, context.Checker)
		if symbol != nil && symbol.ValueDeclaration != nil {
			declarations[symbol.ValueDeclaration] = true
		}
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsExportAssignment(statement) && !statement.AsExportAssignment().IsExportEquals {
			value := sharedmisc.UnwrapExpression(statement.Expression())
			if ast.IsIdentifier(value) {
				addLocal(value)
			} else {
				declarations[value] = true
			}
		}
		if !ast.IsExportDeclaration(statement) || statement.AsExportDeclaration().IsTypeOnly || statement.AsExportDeclaration().ModuleSpecifier != nil {
			continue
		}
		clause := statement.AsExportDeclaration().ExportClause
		if clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		for _, entry := range clause.Elements() {
			if !entry.AsExportSpecifier().IsTypeOnly {
				propertyName := entry.AsExportSpecifier().PropertyName
				if propertyName == nil {
					propertyName = entry.Name()
				}
				addLocal(propertyName)
			}
		}
	}
	return declarations
}

// checkServerActionNode: a nil exports is the TS undefined.
func checkServerActionNode(function *ast.Node, exports map[*ast.Node]bool, context *model.SecurityRuleContext) {
	if !hasAsyncModifier(function) {
		return
	}
	name, _ := actionName(function)
	if isWrappedInAuthHoc(function) || publicAuthActionPattern.Test(name) {
		return
	}
	body := function.Body()
	functionUseServer := body != nil && ast.IsBlock(body) && hasDirective(tsx.Statements(body), "use server")
	if !functionUseServer {
		if exports == nil {
			return
		}
		isDirectExport := hasExportModifier(function) || exports[function]
		parent := tsx.Parent(function)
		isVarExport := false
		if parent != nil && ast.IsVariableDeclaration(parent) && parent.Parent != nil && parent.Parent.Parent != nil &&
			ast.IsVariableStatement(parent.Parent.Parent) {
			isVarExport = hasExportModifier(parent.Parent.Parent) || exports[parent]
		}
		if !isDirectExport && !isVarExport {
			return
		}
	}
	if body != nil && containsAuthCall(body) {
		return
	}
	appearsReadOnly := readActionPattern.Test(name) && body != nil && !hasUnverifiedCall(body)
	reason := ""
	if credentialCheckActionPattern.Test(name) {
		reason = credentialCheckActionReason
	} else if callsVerifierOnParameter(function) {
		reason = credentialVerifyCallReason
	} else if appearsReadOnly {
		reason = readActionReason
	}
	context.Report(
		function,
		"server-action-missing-auth",
		"Exported Next.js Server Action has no authentication or session verification. Verify the caller session (e.g. `auth()`, `getServerSession()`, or `requireAuth()`) before returning private data or mutating state.",
		reason,
		nil,
	)
}

func checkServerActions(sourceFile *ast.SourceFile, context *model.SecurityRuleContext) {
	fileUseServer := hasDirective(tsx.Statements(sourceFile.AsNode()), "use server")
	if !fileUseServer && !strings.Contains(sourceFile.Text(), "use server") {
		return
	}
	var actionExports map[*ast.Node]bool
	if fileUseServer {
		actionExports = separateActionExports(sourceFile, context)
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionDeclaration(node) || ast.IsFunctionExpression(node) || ast.IsArrowFunction(node) {
			checkServerActionNode(node, actionExports, context)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
}

// resolveVmBinding: nil is the TS undefined. The node is a CallExpression or NewExpression.
func resolveVmBinding(node *ast.Node, context *model.SecurityRuleContext) *model.ModuleBinding {
	callee := sharedmisc.UnwrapExpression(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return coresyntaxast.ResolveImportedBinding(callee, context.Checker, nil)
	}
	member, ok := coresyntaxast.StaticMemberName(callee)
	if !ok || member == "" || !(vmConstructors[member] || vm2Classes[member] || vmUnsafeMethods[member]) {
		return nil
	}
	receiverExpression := sharedmisc.UnwrapExpression(callee.Expression())
	receiver := coresyntaxast.ResolveImportedBinding(receiverExpression, context.Checker, nil)
	if receiver == nil {
		receiver = coresyntaxast.ResolveRequiredModule(receiverExpression, context.Checker)
	}
	if receiver == nil || receiver.Exported == nil || (*receiver.Exported != "default" && *receiver.Exported != "*") {
		return nil
	}
	if (receiver.Module == "vm" || receiver.Module == "vm2") &&
		coreproject.HasVmMemberReplacement(node, receiverExpression, member, context.Checker) {
		return nil
	}
	return &model.ModuleBinding{Module: receiver.Module, Exported: &member}
}

const (
	parserKindNone    = ""
	parserKindUnknown = "unknown"
	parserKindXml     = "xml"
)

// parserInput: "" is the TS undefined; otherwise "unknown" or "xml". The code is nil when undefined.
func parserInput(code *string, sandbox *ast.Node, context *model.SecurityRuleContext) string {
	if code == nil || *code == "" {
		return parserKindNone
	}
	match := parserCall.Exec(jskit.Trim(*code))
	if match == nil {
		return parserKindNone
	}
	scope := secexposure.ResolveConstant(sandbox, context.Checker, 0)
	if !ast.IsObjectLiteralExpression(scope) || !secexposure.IsFullyLiteral(scope) {
		return parserKindNone
	}
	receiverName, _ := match.Group(1)
	method, _ := match.Group(2)
	inputName, _ := match.Group(3)
	optionName, _ := match.Group(4)
	receiverProperty, _ := secexposure.EffectiveDataProperty(scope, receiverName)
	inputProperty, _ := secexposure.EffectiveDataProperty(scope, inputName)
	var receiver, input *ast.Node
	if receiverProperty != nil {
		receiver = receiverProperty.Value
	}
	if inputProperty != nil {
		input = inputProperty.Value
	}
	if receiver == nil || input == nil || context.Taint.Trace(receiver, model.SinkKindCode, nil) != nil ||
		context.Taint.Trace(input, model.SinkKindCode, nil) == nil {
		return parserKindNone
	}
	expectedProperties := 2
	if optionName != "" {
		expectedProperties = 3
	}
	if method != ".XmlDocument.fromString" || len(scope.Properties()) != expectedProperties {
		return parserKindUnknown
	}
	if optionName != "" {
		optionProperty, _ := secexposure.EffectiveDataProperty(scope, optionName)
		var option *ast.Node
		if optionProperty != nil {
			option = optionProperty.Value
		}
		if optionName != "option" || option == nil || context.Taint.Trace(option, model.SinkKindCode, nil) != nil {
			return parserKindUnknown
		}
	}
	if coreproject.FixedXmlParser(receiver, sandbox, context) {
		return parserKindXml
	}
	return parserKindUnknown
}

// checkVmCall: the node is a CallExpression or NewExpression.
func checkVmCall(node *ast.Node, context *model.SecurityRuleContext) {
	// Avoid resolving bindings in files that cannot reference a VM module; cached per file, since this
	// runs on every call.
	if !secexposure.FileMentions(context.File, []string{"vm"}) {
		return
	}
	binding := resolveVmBinding(node, context)
	// Instance methods take context or options where module functions take code.
	if binding == nil || binding.Exported == nil || *binding.Exported == "" {
		return
	}
	calleeName := *binding.Exported

	if ast.IsNewExpression(node) && binding.Module == "vm2" && vm2Classes[calleeName] {
		context.Report(
			node,
			"vm-sandbox-escape",
			"`vm2` (`NodeVM`/`VM`) has known critical sandbox escape vulnerabilities. Remove `vm2` and use an OS-level sandbox or `isolated-vm`.",
			"",
			nil,
		)
		return
	}

	if binding.Module != "vm" {
		return
	}
	if ast.IsNewExpression(node) {
		if !vmConstructors[calleeName] {
			return
		}
	} else if !vmUnsafeMethods[calleeName] {
		return
	}

	arguments := tsx.Arguments(node)
	var codeArgument, contextArgument *ast.Node
	if len(arguments) > 0 {
		codeArgument = arguments[0]
	}
	if (calleeName == "runInNewContext" || calleeName == "runInContext") && len(arguments) > 1 {
		contextArgument = arguments[1]
	}
	code := unwrapExpr(codeArgument)
	var initializer *ast.Node
	if code != nil && ast.IsIdentifier(code) {
		if declaration := secmisc.ConstantDeclaration(code, context.Checker); declaration != nil {
			initializer = declaration.Initializer()
		}
	}
	var trace *model.Trace
	if codeArgument != nil {
		trace = context.Taint.Trace(codeArgument, model.SinkKindCode, nil)
	}
	if trace == nil && contextArgument != nil {
		trace = context.Taint.Trace(contextArgument, model.SinkKindCode, nil)
	}
	if trace == nil && (isStaticStringLike(code) || isStaticStringLike(initializer)) {
		return
	}
	parser := parserKindNone
	if trace != nil && contextArgument != nil {
		source := initializer
		if source == nil {
			source = code
		}
		var text *string
		if literal, ok := getStringLiteral(source); ok {
			text = &literal
		}
		parser = parserInput(text, contextArgument, context)
	}
	if trace != nil && parser != parserKindNone {
		reason := ""
		if parser == parserKindXml {
			reason = "The fixed script passes data to libxml2-wasm as XML. Review external entity and resource limits separately."
		}
		context.Report(
			node,
			"vm-sandbox-escape",
			"This fixed VM script forwards untrusted data to a parser. Check that the parser cannot execute it as code.",
			reason,
			rule.NewObject().Set("taint", trace),
		)
		return
	}

	reason := "The analysis could not trace the code or context to an untrusted source. Verify who supplies it."
	var details *rule.Object
	if trace != nil {
		reason = ""
		details = rule.NewObject().Set("taint", trace)
	}
	context.Report(
		node,
		"vm-sandbox-escape",
		"Node `vm` is not a security sandbox: executing dynamic code or untrusted context objects allows sandbox escape and host RCE.",
		reason,
		details,
	)
}

func isWeakJwtSecret(secret string) bool {
	if strings.HasPrefix(secret, "-----BEGIN ") {
		return false
	}
	if jskit.Length(secret) < 32 {
		return true
	}
	lower := jskit.ToLowerCase(secret)
	if slices.ContainsFunc(jwtWeakTokens, func(token string) bool { return strings.Contains(lower, token) }) {
		return true
	}
	// `new Set(secret)` iterates the string by code point.
	distinct := map[rune]bool{}
	for _, character := range secret {
		distinct[character] = true
	}
	return len(distinct) < 6
}

// `encoder.encode('...')`, also through `const key = new TextEncoder().encode('...')`. ok is false for the TS
// undefined.
func extractEncodedSecret(expression *ast.Node, context *model.SecurityRuleContext) (string, bool) {
	unwrapped := unwrapExpr(expression)
	if unwrapped == nil {
		return "", false
	}
	var binding *securitybindings.LexicalDeclaration
	if ast.IsIdentifier(unwrapped) {
		binding = securitybindings.FindLexicalDeclaration(unwrapped)
	}
	value := unwrapped
	if binding != nil && binding.Kind == securitybindings.LexicalDeclarationKindConst {
		value = unwrapExpr(binding.Initializer)
	}
	if value == nil || !ast.IsCallExpression(value) || getCalleeName(value) != "encode" {
		return resolveConstString(unwrapped, 0)
	}
	callee := sharedmisc.UnwrapExpression(value.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return "", false
	}
	encoder := secexposure.ResolveConstant(callee.Expression(), context.Checker, 0)
	if !ast.IsNewExpression(encoder) || !coresyntaxast.IsUnshadowedGlobal(encoder.Expression(), "TextEncoder", context.Checker) {
		return "", false
	}
	if requestforgeryupload.MayChangeBeforeUse(unwrapped, context, unwrapped, tsx.Parent(unwrapped), nil) {
		return "", false
	}
	var first *ast.Node
	if arguments := tsx.Arguments(value); len(arguments) > 0 {
		first = arguments[0]
	}
	return resolveConstString(first, 0)
}

func canOverrideSecret(property *ast.Node) bool {
	if ast.IsSpreadAssignment(property) {
		return true
	}
	name := property.Name()
	return name != nil && ast.IsComputedPropertyName(name)
}

type jwtSecretSite struct {
	node       *ast.Node
	secretExpr *ast.Node
}

type jwtCalleeInfo struct {
	module     string
	calleeName string
	// objName is "" when undefined.
	objName string
}

func jwtCallee(call *ast.Node, context *model.SecurityRuleContext) *jwtCalleeInfo {
	name := getCalleeName(call)
	if name == "" || (!jwtCalleeNames[name] && !secexposure.FileMentions(context.File, []string{"hono/jwt"})) {
		return nil
	}
	library := secexposure.LibraryInfo(call, context)
	if library == nil || library.Module == nil || *library.Module == "" || !jwtModules[*library.Module] {
		return nil
	}
	calleeName := name
	if *library.Module == "hono/jwt" {
		calleeName = ""
		if library.Method != nil {
			calleeName = *library.Method
		} else if library.Exported != nil {
			calleeName = *library.Exported
		}
	}
	if calleeName == "" || !jwtCalleeNames[calleeName] {
		return nil
	}
	return &jwtCalleeInfo{module: *library.Module, calleeName: calleeName, objName: getCalleeObjectName(call)}
}

func jwtKeyArgument(call *ast.Node) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return nil
	}
	second := unwrapExpr(arguments[1])
	if second != nil && ast.IsObjectLiteralExpression(second) {
		return getProperty(second, "secret")
	}
	return arguments[1]
}

// The key a JWT signing or verification call uses, or nil for any other call.
func findJwtSecretSite(call *ast.Node, context *model.SecurityRuleContext) *jwtSecretSite {
	library := jwtCallee(call, context)
	if library == nil {
		return nil
	}
	calleeName, objName := library.calleeName, library.objName
	arguments := tsx.Arguments(call)
	argumentAt := func(index int) *ast.Node {
		if index < len(arguments) {
			return arguments[index]
		}
		return nil
	}

	var secretExpr *ast.Node
	switch {
	case library.module == "fast-jwt":
		// fast-jwt takes the key only as `key` in the factory options.
		if !fastJwtFactories[calleeName] {
			return nil
		}
		secretExpr = literalOptionValue(argumentAt(0), "key")
	case library.module == "@nestjs/jwt" && objName != "JwtModule":
		// JwtService takes the payload/token first and the key only via options.secret.
		options := unwrapExpr(argumentAt(1))
		// A spread or computed key can overwrite `secret`, so the literal is not the effective key.
		if options != nil && ast.IsObjectLiteralExpression(options) && !slices.ContainsFunc(options.Properties(), canOverrideSecret) {
			secretExpr = getProperty(options, "secret")
		}
	case calleeName == "jwtVerify" || (calleeName == "sign" && len(arguments) == 1):
		secretExpr = argumentAt(1)
		if secretExpr == nil {
			secretExpr = argumentAt(0)
		}
	case (calleeName == "sign" || calleeName == "verify") &&
		// Both libraries take the key second under any import name.
		(objName == "jwt" || objName == "" || library.module == "jsonwebtoken" || library.module == "hono/jwt"):
		secretExpr = jwtKeyArgument(call)
	case objName == "JwtModule" && (calleeName == "register" || calleeName == "forRoot"):
		options := unwrapExpr(argumentAt(0))
		if options != nil && ast.IsObjectLiteralExpression(options) {
			secretExpr = getProperty(options, "secret")
		}
	case (calleeName == "sign" || calleeName == "signAsync" || calleeName == "verify" || calleeName == "verifyAsync") &&
		objName != "" && strings.Contains(jskit.ToLowerCase(objName), "jwt"):
		secretExpr = jwtKeyArgument(call)
	default:
		return nil
	}

	site := &jwtSecretSite{node: secretExpr, secretExpr: secretExpr}
	if site.node == nil {
		site.node = call
	}
	return site
}

func checkJwtWeakSecret(call *ast.Node, context *model.SecurityRuleContext) {
	if site := findJwtSecretSite(call, context); site != nil {
		reportWeakJwtSecret(site.node, site.secretExpr, context)
	}
}

func hasWeakJwtSecret(secretExpr *ast.Node, context *model.SecurityRuleContext) bool {
	literal, ok := extractEncodedSecret(secretExpr, context)
	return ok && isWeakJwtSecret(literal)
}

// ReportsWeakJwtSecret is reportsWeakJwtSecret of phase5-rules.ts. The call is a CallExpression.
// `hardcoded-secret` leaves this key to the more specific `jwt-weak-secret-literal`.
func ReportsWeakJwtSecret(call *ast.Node, context *model.SecurityRuleContext) bool {
	site := findJwtSecretSite(call, context)
	return site != nil && hasWeakJwtSecret(site.secretExpr, context)
}

// `name` in an options object literal that no spread or computed key can override; nil is the TS undefined.
func literalOptionValue(argument *ast.Node, name string) *ast.Node {
	options := unwrapExpr(argument)
	if options == nil || !ast.IsObjectLiteralExpression(options) || slices.ContainsFunc(options.Properties(), canOverrideSecret) {
		return nil
	}
	return getProperty(options, name)
}

func reportWeakJwtSecret(node *ast.Node, secretExpr *ast.Node, context *model.SecurityRuleContext) {
	if !hasWeakJwtSecret(secretExpr, context) {
		return
	}
	context.Report(
		node,
		"jwt-weak-secret-literal",
		"JWT signing/verification uses a short (< 32 chars) or weak literal secret, making tokens vulnerable to offline brute-force forgery. Load a >= 256-bit random secret from environment/KMS.",
		"",
		nil,
	)
}

// passport-jwt `secretOrKey`, in `new Strategy(options)` or a Nest strategy's `super(options)`. With
// `secretOrKeyProvider` the key is looked up at run time instead.
func checkPassportJwtSecret(node *ast.Node, context *model.SecurityRuleContext) {
	argument := requestforgeryupload.PassportJwtOptions(node, context)
	if argument == nil || literalOptionValue(argument, "secretOrKeyProvider") != nil {
		return
	}
	if secretExpr := literalOptionValue(argument, "secretOrKey"); secretExpr != nil {
		reportWeakJwtSecret(secretExpr, secretExpr, context)
	}
}

func hasBatchOrCostLimit(options *ast.Node) bool {
	batching := unwrapExpr(getProperty(options, "batching"))
	if batching != nil && ast.IsObjectLiteralExpression(batching) && getProperty(batching, "limit") != nil {
		return true
	}
	if getProperty(options, "maxBatchSize") != nil || getProperty(options, "batchLimit") != nil {
		return true
	}
	if validationRules := getProperty(options, "validationRules"); validationRules != nil && graphqlLimitPattern.Test(textOf(validationRules)) {
		return true
	}
	if plugins := getProperty(options, "plugins"); plugins != nil && graphqlLimitPattern.Test(textOf(plugins)) {
		return true
	}
	return false
}

// checkGraphqlBatching: the node is a CallExpression or NewExpression.
func checkGraphqlBatching(node *ast.Node, context *model.SecurityRuleContext) {
	calleeName := getCalleeName(node)
	objName := getCalleeObjectName(node)
	isServer := (ast.IsNewExpression(node) && calleeName == "ApolloServer") ||
		(ast.IsCallExpression(node) && graphqlFactories[calleeName]) ||
		(ast.IsCallExpression(node) && objName == "GraphQLModule" && (calleeName == "forRoot" || calleeName == "forRootAsync"))
	if !isServer {
		return
	}

	var firstArgument *ast.Node
	if arguments := tsx.Arguments(node); len(arguments) > 0 {
		firstArgument = unwrapExpr(arguments[0])
	}
	if firstArgument == nil || !ast.IsObjectLiteralExpression(firstArgument) {
		return
	}

	allowBatch := getProperty(firstArgument, "allowBatchedHttpRequests")
	batching := getProperty(firstArgument, "batching")
	batchEnabled := isBooleanLiteral(allowBatch, true) || isBooleanLiteral(batching, true)
	if !batchEnabled || hasBatchOrCostLimit(firstArgument) {
		return
	}

	context.Report(
		node,
		"graphql-batching-unbounded",
		"GraphQL batching is enabled without a batch size, query depth, or cost/complexity limit, allowing batching DoS and brute-force attacks.",
		"",
		nil,
	)
}

// checkPhase5SourceFile is the SourceFile arrow of `checks`.
func checkPhase5SourceFile(node *ast.Node, context *model.SecurityRuleContext) {
	if !ast.IsSourceFile(node) {
		return
	}
	sourceFile := node.AsSourceFile()
	checkServerActions(sourceFile, context)
	authcryptoplaintext.CheckRouteActions(sourceFile, context)
	requestforgeryrootcookie.CheckExpressCookieAuthCsrf(sourceFile, context)
	requestforgeryrootcookie.CheckFrameworkCookieAuthCsrf(sourceFile, context)
}

// checkPhase5Call is the CallExpression arrow of `checks`.
func checkPhase5Call(node *ast.Node, context *model.SecurityRuleContext) {
	if !ast.IsCallExpression(node) {
		return
	}
	filesindex.CheckSsrfRedirectCall(node, context)
	checkVmCall(node, context)
	filesindex.CheckUnsafeEvalLibraryCall(node, context)
	checkJwtWeakSecret(node, context)
	checkPassportJwtSecret(node, context)
	checkGraphqlBatching(node, context)
	filesindex.CheckMercuriusBatching(node, context)
}

// checkPhase5New is the NewExpression arrow of `checks`.
func checkPhase5New(node *ast.Node, context *model.SecurityRuleContext) {
	if !ast.IsNewExpression(node) {
		return
	}
	checkVmCall(node, context)
	filesindex.CheckUnsafeEvalLibraryCall(node, context)
	checkPassportJwtSecret(node, context)
	checkGraphqlBatching(node, context)
}

// Namespace is the `import * as` namespace of phase5-rules.ts (its `checks` export: SourceFile, CallExpression and
// NewExpression).
var Namespace = model.SecurityCheckModule{Checks: phase5Checks()}

func phase5Checks() *jskit.Map[string, []model.SecurityCheck] {
	checks := jskit.NewMap[string, []model.SecurityCheck]()
	checks.Set("SourceFile", []model.SecurityCheck{checkPhase5SourceFile})
	checks.Set("CallExpression", []model.SecurityCheck{checkPhase5Call})
	checks.Set("NewExpression", []model.SecurityCheck{checkPhase5New})
	return checks
}
