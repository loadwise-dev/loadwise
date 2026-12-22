// Port of lib/security/auth-crypto/library-ciphers.ts.
//
// Weak ciphers through crypto-js and node-forge, and fixed IVs passed to WebCrypto `subtle.encrypt`.
package authcryptocomparison

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const ecbReason = "ECB mode encrypts equal blocks to equal output"
const fixedIvReason = "a fixed IV makes equal messages encrypt identically"

// The crypto-js helpers matching Node's `des`, `rc4` and `bf` algorithms.
var brokenCryptoJsCiphers = map[string]bool{"DES": true, "TripleDES": true, "RC4": true, "RC4Drop": true, "Blowfish": true}
var cryptoJsSubpathCiphers = map[string]string{
	"crypto-js/aes":       "AES",
	"crypto-js/tripledes": "TripleDES",
	"crypto-js/rc4":       "RC4",
	"crypto-js/blowfish":  "Blowfish",
}
var forgeWeakAlgorithm = jsre.MustCompile(`^(?:3?DES-\w+|AES-ECB)$`, "i")

// webCryptoNonceParameter holds the WebCrypto algorithms whose per-message value must never repeat, and the parameter
// carrying it; "" is undefined.
func webCryptoNonceParameter(algorithm string) string {
	switch algorithm {
	case "AES-CBC", "AES-GCM":
		return "iv"
	case "AES-CTR":
		return "counter"
	}
	return ""
}

// isArithmeticOperator is `arithmeticOperators.has(kind)`.
func isArithmeticOperator(kind ast.Kind) bool {
	switch kind {
	case ast.KindPlusToken, ast.KindMinusToken, ast.KindAsteriskToken, ast.KindSlashToken, ast.KindPercentToken, ast.KindAsteriskAsteriskToken:
		return true
	}
	return false
}

const maxFillExpressionDepth = 5

func reportWeakCipher(node *ast.Node, reason string, remedy string, context *model.SecurityRuleContext) {
	context.Report(node, "insecure-cipher", "This cipher setup is weak ("+reason+"). "+remedy, "", nil)
}

func isWholeModule(binding *model.ModuleBinding) bool {
	return binding.Exported != nil && (*binding.Exported == "default" || *binding.Exported == "*")
}

// The receiver of `.encrypt()` or `.createCipher()`, through const aliases such as
// `const des = CryptoJS.DES`.
func methodReceiver(call *ast.Node, methods []string, typeChecker *checker.Checker) *ast.Node {
	callee := ast.SkipOuterExpressions(calleeOf(call), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || !slices.Contains(methods, callee.Name().Text()) {
		return nil
	}
	return secexposure.ResolveConstant(receiverOf(callee), typeChecker, 0)
}

// `CryptoJS.DES` in `CryptoJS.DES.encrypt(...)`, `DES` imported from crypto-js, or a crypto-js
// cipher subpath, imported or required. "" is undefined.
func cryptoJsCipherName(call *ast.Node, context *model.SecurityRuleContext) string {
	receiver := methodReceiver(call, []string{"encrypt", "decrypt"}, context.Checker)
	if receiver == nil {
		return ""
	}
	direct := secexposure.ModuleBinding(receiver, context.Checker)
	if direct != nil && direct.Module == "crypto-js" {
		if isWholeModule(direct) {
			return ""
		}
		return stringValue(direct.Exported)
	}
	if direct != nil {
		if isWholeModule(direct) {
			return cryptoJsSubpathCiphers[direct.Module]
		}
		return ""
	}
	if !ast.IsPropertyAccessExpression(receiver) && !ast.IsElementAccessExpression(receiver) {
		return ""
	}
	owner := secexposure.ModuleBinding(ast.SkipOuterExpressions(receiverOf(receiver), ast.OEKAll), context.Checker)
	if owner != nil && owner.Module == "crypto-js" && isWholeModule(owner) {
		name, _ := coresyntaxast.StaticMemberName(receiver)
		return name
	}
	return ""
}

// The property that sets `key` once later properties and spreads apply; nil when a spread or
// accessor may change it.
func effectiveSetting(object *ast.Node, key string) *ast.Node {
	property, unknown := coresyntaxast.EffectiveProperty(object, key, nil, 0)
	if property != nil && !unknown && (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) {
		return property
	}
	return nil
}

func ecbBinding(value *ast.Node, typeChecker *checker.Checker) bool {
	direct := secexposure.ModuleBinding(value, typeChecker)
	if direct != nil && direct.Module == "crypto-js/mode-ecb" {
		return isWholeModule(direct)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	var binding *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
		binding = symbol.ValueDeclaration
	}
	if binding == nil || !ast.IsBindingElement(binding) || !ast.IsObjectBindingPattern(binding.Parent) {
		return false
	}
	name, hasName := value.Text(), true
	if propertyName := binding.AsBindingElement().PropertyName; propertyName != nil {
		name, hasName = coresyntaxast.StaticPropertyName(propertyName, nil)
	}
	variable := binding.Parent.Parent
	if !hasName || name != "ECB" ||
		!ast.IsVariableDeclaration(variable) ||
		variable.Initializer() == nil ||
		!coresyntaxast.HasBitFlag(variable.Parent.Flags, ast.NodeFlagsConst) {
		return false
	}
	modes := secexposure.ResolveConstant(variable.Initializer(), typeChecker, 0)
	modeBinding := secexposure.ModuleBinding(modes, typeChecker)
	if bindingIs(modeBinding, "crypto-js", "mode") {
		return true
	}
	if !ast.IsPropertyAccessExpression(modes) || modes.Name().Text() != "mode" {
		return false
	}
	library := secexposure.ModuleBinding(ast.SkipOuterExpressions(receiverOf(modes), ast.OEKAll), typeChecker)
	return library != nil && library.Module == "crypto-js" && isWholeModule(library)
}

// `mode: CryptoJS.mode.ECB` or `mode: mode.ECB` in the options of a crypto-js call, also through a
// variable or a shorthand `{ mode }`.
func cryptoJsEcbMode(options *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if options == nil {
		return nil
	}
	object := secexposure.ResolveStable(options, context, 0)
	if !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	mode := effectiveSetting(object, "mode")
	if mode == nil {
		return nil
	}
	value := secexposure.ResolveStable(libraryCiphersPropertyValue(mode), context, 0)
	if ecbBinding(value, context.Checker) {
		return mode
	}
	if !ast.IsPropertyAccessExpression(value) && !ast.IsElementAccessExpression(value) {
		return nil
	}
	if member, _ := coresyntaxast.StaticMemberName(value); member != "ECB" {
		return nil
	}
	owner := ast.SkipOuterExpressions(receiverOf(value), ast.OEKAll)
	var ownerName string
	if ast.IsIdentifier(owner) {
		ownerName = owner.Text()
	} else {
		ownerName, _ = coresyntaxast.StaticMemberName(owner)
	}
	if ownerName == "mode" {
		return mode
	}
	return nil
}

func checkCryptoJsCipher(call *ast.Node, context *model.SecurityRuleContext) {
	name := cryptoJsCipherName(call, context)
	if name == "" {
		return
	}
	remedy := "Use `CryptoJS.AES` in CBC or CTR mode with a random IV and a MAC, or WebCrypto AES-GCM."
	if brokenCryptoJsCiphers[name] {
		reportWeakCipher(call, name+" is a broken or outdated cipher", remedy, context)
		return
	}
	ecb := cryptoJsEcbMode(astkit.Argument(call, 2), context)
	// `options.mode = CryptoJS.mode.CTR` before the call replaces the literal's mode.
	var options *ast.Node
	if argument := astkit.Argument(call, 2); argument != nil {
		options = ast.SkipOuterExpressions(argument, ast.OEKAll)
	}
	if ecb != nil && options != nil && !requestforgeryupload.MayChangeBeforeUse(options, context, options, call, nil) {
		reportWeakCipher(ecb, ecbReason, remedy, context)
	}
}

// `forge.cipher.createCipher('DES-CBC', key)` or `cipher.createCipher(...)` imported from
// node-forge. The finding sits on the algorithm, so the Node `aes-256-gcm` rewrite never applies.
func checkForgeCipher(call *ast.Node, context *model.SecurityRuleContext) {
	receiver := methodReceiver(call, []string{"createCipher", "createDecipher"}, context.Checker)
	if receiver == nil {
		return
	}
	direct := secexposure.ModuleBinding(receiver, context.Checker)
	var owner *model.ModuleBinding
	if direct == nil && (ast.IsPropertyAccessExpression(receiver) || ast.IsElementAccessExpression(receiver)) {
		owner = secexposure.ModuleBinding(ast.SkipOuterExpressions(receiverOf(receiver), ast.OEKAll), context.Checker)
	}
	var viaCipherNamespace bool
	if direct != nil {
		viaCipherNamespace = bindingIs(direct, "node-forge", "cipher")
	} else if owner != nil && owner.Module == "node-forge" && isWholeModule(owner) {
		member, _ := coresyntaxast.StaticMemberName(receiver)
		viaCipherNamespace = member == "cipher"
	}
	argument := astkit.Argument(call, 0)
	var algorithm *ast.Node
	if argument != nil {
		algorithm = secexposure.ResolveConstant(argument, context.Checker, 0)
	}
	if !viaCipherNamespace || algorithm == nil || !ast.IsStringLiteralLike(algorithm) {
		return
	}
	if !forgeWeakAlgorithm.Test(algorithm.Text()) {
		return
	}
	reason := algorithm.Text() + " is a broken or outdated cipher"
	if ecbSuffix.Test(algorithm.Text()) {
		reason = ecbReason
	}
	reportWeakCipher(argument, reason, "Use `AES-GCM` with a random 12-byte IV per message.", context)
}

// `crypto.subtle`, `globalThis.crypto.subtle`, `subtle` or `webcrypto.subtle` from node:crypto, or a
// const holding one of them.
func isSubtleCrypto(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := secexposure.ResolveConstant(expression, typeChecker, 0)
	if ast.IsIdentifier(value) {
		return bindingIs(secexposure.ModuleBinding(value, typeChecker), "crypto", "subtle")
	}
	if !ast.IsPropertyAccessExpression(value) && !ast.IsElementAccessExpression(value) {
		return false
	}
	if member, _ := coresyntaxast.StaticMemberName(value); member != "subtle" {
		return false
	}
	return secexposure.IsWebCryptoObject(ast.SkipOuterExpressions(receiverOf(value), ast.OEKAll), typeChecker)
}

// The expression a `name: value` or shorthand `name` property holds; the shorthand name resolves to
// its variable. This is propertyValue of library-ciphers.ts.
func libraryCiphersPropertyValue(property *ast.Node) *ast.Node {
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	return property.Name()
}

// `TextEncoder` as the global or imported from node:util.
func isTextEncoder(expression *ast.Node, typeChecker *checker.Checker) bool {
	constructor := secexposure.ResolveConstant(expression, typeChecker, 0)
	if coresyntaxast.IsUnshadowedGlobal(constructor, "TextEncoder", typeChecker) {
		return true
	}
	if ast.IsPropertyAccessExpression(constructor) || ast.IsElementAccessExpression(constructor) {
		binding := secexposure.ModuleBinding(secexposure.ResolveConstant(receiverOf(constructor), typeChecker, 0), typeChecker)
		member, _ := coresyntaxast.StaticMemberName(constructor)
		return binding != nil && binding.Module == "util" && isWholeModule(binding) && member == "TextEncoder"
	}
	return bindingIs(secexposure.ModuleBinding(constructor, typeChecker), "util", "TextEncoder")
}

// `new Uint8Array(12)` or `new Uint8Array(IV_LENGTH)` stays zero and `new Uint8Array([1, 2, 3])` or
// `encoder.encode('...')` is fixed.
func isFixedByteArray(value *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsNewExpression(value) {
		constructor := ast.SkipOuterExpressions(tsx.Unreparse(value.Expression()), ast.OEKAll)
		if !coresyntaxast.IsUnshadowedGlobal(constructor, "Uint8Array", typeChecker) || len(callArguments(value)) != 1 {
			return false
		}
		source := secexposure.ResolveConstant(astkit.Argument(value, 0), typeChecker, 0)
		return ast.IsNumericLiteral(source) ||
			(ast.IsArrayLiteralExpression(source) && everyNumericLiteral(source.Elements()))
	}
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(calleeOf(value)) {
		return false
	}
	if calleeOf(value).Name().Text() != "encode" || len(callArguments(value)) != 1 {
		return false
	}
	text := secexposure.ResolveConstant(astkit.Argument(value, 0), typeChecker, 0)
	encoder := secexposure.ResolveConstant(receiverOf(calleeOf(value)), typeChecker, 0)
	return ast.IsStringLiteralLike(text) &&
		ast.IsNewExpression(encoder) &&
		isTextEncoder(ast.SkipOuterExpressions(tsx.Unreparse(encoder.Expression()), ast.OEKAll), typeChecker)
}

// isConstantNumber's depth is 0 for the first call.
func isConstantNumber(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if depth > maxFillExpressionDepth {
		return false
	}
	value := secexposure.ResolveConstant(expression, typeChecker, 0)
	if ast.IsNumericLiteral(value) {
		return true
	}
	if ast.IsPrefixUnaryExpression(value) {
		prefix := value.AsPrefixUnaryExpression()
		return (prefix.Operator == ast.KindPlusToken || prefix.Operator == ast.KindMinusToken) &&
			isConstantNumber(prefix.Operand, typeChecker, depth+1)
	}
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	return isArithmeticOperator(binary.OperatorToken.Kind) &&
		isConstantNumber(binary.Left, typeChecker, depth+1) &&
		isConstantNumber(binary.Right, typeChecker, depth+1)
}

// A one-argument `.fill()` replaces every element with the same number or literal string. Nil is undefined.
func constantFillReceiver(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(calleeOf(value)) {
		return nil
	}
	if calleeOf(value).Name().Text() != "fill" || len(callArguments(value)) != 1 {
		return nil
	}
	fill := secexposure.ResolveConstant(astkit.Argument(value, 0), typeChecker, 0)
	receiver := ast.SkipOuterExpressions(receiverOf(calleeOf(value)), ast.OEKAll)
	if !ast.IsCallExpression(receiver) && !ast.IsNewExpression(receiver) {
		return nil
	}
	if ast.IsStringLiteralLike(fill) || isConstantNumber(fill, typeChecker, 0) {
		return receiver
	}
	return nil
}

func checkWebCryptoEncrypt(call *ast.Node, context *model.SecurityRuleContext) {
	callee := ast.SkipOuterExpressions(calleeOf(call), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return
	}
	if member, _ := coresyntaxast.StaticMemberName(callee); member != "encrypt" || astkit.Argument(call, 0) == nil {
		return
	}
	if !secexposure.FileMentions(context.File, []string{"subtle"}) {
		return
	}
	algorithm := secexposure.ResolveStable(astkit.Argument(call, 0), context, 0)
	if !ast.IsObjectLiteralExpression(algorithm) {
		return
	}
	nameProperty := effectiveSetting(algorithm, "name")
	var name *ast.Node
	if nameProperty != nil {
		name = secexposure.ResolveConstant(libraryCiphersPropertyValue(nameProperty), context.Checker, 0)
	}
	parameter := ""
	if name != nil && ast.IsStringLiteralLike(name) {
		parameter = webCryptoNonceParameter(jskit.ToUpperCase(name.Text()))
	}
	var nonce *ast.Node
	if parameter != "" {
		nonce = effectiveSetting(algorithm, parameter)
	}
	if nonce == nil || !isSubtleCrypto(receiverOf(callee), context.Checker) {
		return
	}
	nonceValue := ast.SkipOuterExpressions(libraryCiphersPropertyValue(nonce), ast.OEKAll)
	initializer := secexposure.ResolveStable(nonceValue, context, 0)
	filled := constantFillReceiver(initializer, context.Checker)
	fixed := filled
	if fixed == nil {
		fixed = initializer
	}
	isFixed := isFixedByteArray(fixed, context.Checker) ||
		(isStaticInitializationVector(fixed, context) && (filled != nil || !requestforgeryupload.HasRandomFill(fixed, context)))
	if !isFixed || requestforgeryupload.MayChangeBeforeUse(nonceValue, context, nonceValue, call, nil) {
		return
	}
	// `algorithm.iv = randomIv` after the literal replaces the fixed value.
	argument := ast.SkipOuterExpressions(astkit.Argument(call, 0), ast.OEKAll)
	if requestforgeryupload.MayChangeBeforeUse(argument, context, argument, call, nil) {
		return
	}
	reportWeakCipher(
		nonce,
		fixedIvReason,
		"Generate a new IV with `crypto.getRandomValues(new Uint8Array(12))` for every message.",
		context,
	)
}

func CheckLibraryCipher(call *ast.Node, context *model.SecurityRuleContext) {
	if secexposure.FileMentions(context.File, []string{"crypto-js"}) {
		checkCryptoJsCipher(call, context)
	}
	if secexposure.FileMentions(context.File, []string{"node-forge"}) {
		checkForgeCipher(call, context)
	}
	checkWebCryptoEncrypt(call, context)
}
