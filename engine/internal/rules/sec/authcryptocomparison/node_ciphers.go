// Port of lib/security/auth-crypto/node-ciphers.ts.
//
// Weak or misused Node `crypto` ciphers: deprecated `createCipher`, broken algorithms, ECB and fixed IVs.
package authcryptocomparison

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var brokenCipher = jsre.MustCompile(`^(?:des|des-ede|rc4|rc2|bf|blowfish|idea|cast5|rc5|seed)|-ecb$`, "i")
var ecbSuffix = jsre.MustCompile(`-ecb$`, "i")
var cipherFunctions = map[string]bool{"createCipher": true, "createDecipher": true, "createCipheriv": true, "createDecipheriv": true}
var aesKeyWrapAlgorithm = jsre.MustCompile(`^(?:id-)?aes(?:128|192|256)-wrap$`, "i")
var aesGcmAlgorithm = jsre.MustCompile(`^aes-(128|192|256)-gcm$`, "i")

const ivArgumentIndex = 2

// bindingIs is `binding?.module === module && binding.exported === exported`.
func bindingIs(binding *model.ModuleBinding, module string, exported string) bool {
	return binding != nil && binding.Module == module && binding.Exported != nil && *binding.Exported == exported
}

// calleeOf is `call.expression`, as TypeScript has it.
func calleeOf(call *ast.Node) *ast.Node {
	return tsx.Unreparse(call.Expression())
}

// receiverOf is `access.expression`, as TypeScript has it.
func receiverOf(access *ast.Node) *ast.Node {
	return tsx.Unreparse(access.Expression())
}

// everyNumericLiteral is `elements.every((element) => ts.isNumericLiteral(element))`.
func everyNumericLiteral(elements []*ast.Node) bool {
	return !slices.ContainsFunc(elements, func(element *ast.Node) bool { return !ast.IsNumericLiteral(element) })
}

// Node's `Buffer`: the global or the export of node:buffer, not a local class of that name.
func isNodeBuffer(receiver *ast.Node, typeChecker *checker.Checker) bool {
	if coresyntaxast.IsUnshadowedGlobal(receiver, "Buffer", typeChecker) {
		return true
	}
	return bindingIs(securitybindings.ImportedFrom(receiver, typeChecker), "buffer", "Buffer")
}

// A fixed IV: a string literal, `Buffer.alloc(...)`, or `Buffer.from(<literal>, ...)`.
func isStaticInitializationVector(node *ast.Node, context *model.SecurityRuleContext) bool {
	value := secexposure.ResolveConstant(node, context.Checker, 0)
	if ast.IsStringLiteralLike(value) {
		return true
	}
	if ast.IsNewExpression(value) && coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(value.Expression()), "Uint8Array", context.Checker) {
		input := astkit.Argument(value, 0)
		return input != nil &&
			(ast.IsNumericLiteral(input) ||
				(ast.IsArrayLiteralExpression(input) && everyNumericLiteral(input.Elements())))
	}
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(calleeOf(value)) {
		return false
	}
	receiver, name := receiverOf(calleeOf(value)), calleeOf(value).Name().Text()
	arguments := callArguments(value)
	if name == "fill" &&
		len(arguments) == 1 &&
		ast.IsNumericLiteral(arguments[0]) &&
		ast.IsCallExpression(receiver) &&
		ast.IsPropertyAccessExpression(calleeOf(receiver)) &&
		calleeOf(receiver).Name().Text() == "allocUnsafe" &&
		isNodeBuffer(receiverOf(calleeOf(receiver)), context.Checker) {
		return true
	}
	if coresyntaxast.IsUnshadowedGlobal(receiver, "Uint8Array", context.Checker) {
		return name == "from" &&
			len(arguments) == 1 &&
			ast.IsArrayLiteralExpression(arguments[0]) &&
			everyNumericLiteral(arguments[0].Elements())
	}
	if !isNodeBuffer(receiver, context.Checker) {
		return false
	}
	if name == "alloc" {
		return true
	}
	var source *ast.Node
	if len(arguments) > 0 {
		source = ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	}
	return name == "from" &&
		source != nil &&
		(ast.IsStringLiteralLike(source) ||
			(ast.IsArrayLiteralExpression(source) && everyNumericLiteral(source.Elements())))
}

// isNumberLiteralEqual is `ts.isNumericLiteral(node) && Number(node.text) === expected`.
func isNumberLiteralEqual(node *ast.Node, expected float64) bool {
	if node == nil || !ast.IsNumericLiteral(node) {
		return false
	}
	number, ok := jskit.ToNumber(node.Text())
	return ok && number == expected
}

func isRfc3394DefaultIv(node *ast.Node, context *model.SecurityRuleContext) bool {
	value := secexposure.ResolveConstant(node, context.Checker, 0)
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(calleeOf(value)) {
		return false
	}
	receiver, name := receiverOf(calleeOf(value)), calleeOf(value).Name().Text()
	if !isNodeBuffer(receiver, context.Checker) {
		return false
	}
	var first, second *ast.Node
	if argument := astkit.Argument(value, 0); argument != nil {
		first = ast.SkipOuterExpressions(argument, ast.OEKAll)
	}
	if argument := astkit.Argument(value, 1); argument != nil {
		second = ast.SkipOuterExpressions(argument, ast.OEKAll)
	}
	if name == "alloc" {
		return isNumberLiteralEqual(first, 8) && isNumberLiteralEqual(second, 0xa6)
	}
	if name != "from" {
		return false
	}
	source, encoding := first, second
	if source != nil && ast.IsStringLiteralLike(source) &&
		encoding != nil && ast.IsStringLiteralLike(encoding) &&
		jskit.ToLowerCase(encoding.Text()) == "hex" {
		return jskit.ToLowerCase(source.Text()) == "a6a6a6a6a6a6a6a6"
	}
	if source == nil || !ast.IsArrayLiteralExpression(source) {
		return false
	}
	elements := source.Elements()
	return len(elements) == 8 &&
		!slices.ContainsFunc(elements, func(element *ast.Node) bool { return !isNumberLiteralEqual(element, 0xa6) })
}

// Size checks and the IV argument of another cipher call only read the buffer.
func isReadOnlyIvUse(reference *ast.Node) bool {
	use := reference
	for tsx.Parent(use) != nil && ast.IsOuterExpression(tsx.Parent(use), ast.OEKAll) {
		use = tsx.Parent(use)
	}
	call := tsx.Parent(use)
	if call != nil && ast.IsPropertyAccessExpression(call) && receiverOf(call) == use {
		return call.Name().Text() == "length" || call.Name().Text() == "byteLength"
	}
	if call == nil || !ast.IsCallExpression(call) || astkit.Argument(call, ivArgumentIndex) != use {
		return false
	}
	callee := ast.SkipOuterExpressions(calleeOf(call), ast.OEKAll)
	name := ""
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name().Text()
	} else if ast.IsIdentifier(callee) {
		name = callee.Text()
	}
	return cipherFunctions[name]
}

// A fixed IV that no `randomFillSync(iv)` or random `Buffer.alloc` fill replaces before the call.
func isFixedNodeIv(iv *ast.Node, call *ast.Node, context *model.SecurityRuleContext) bool {
	value := secexposure.ResolveConstant(iv, context.Checker, 0)
	if !isStaticInitializationVector(iv, context) || requestforgeryupload.HasRandomFill(value, context) {
		return false
	}
	argument := ast.SkipOuterExpressions(iv, ast.OEKAll)
	return ast.IsStringLiteralLike(value) || !requestforgeryupload.MayChangeBeforeUse(argument, context, argument, call, isReadOnlyIvUse)
}

// weaknessOf is the reason a cipher setup is weak; ok is false when the TypeScript returns undefined.
func weaknessOf(name string, call *ast.Node, context *model.SecurityRuleContext) (string, bool) {
	if name == "createCipher" || name == "createDecipher" {
		return "the deprecated `" + name + "` derives its key without a salt and uses no IV", true
	}
	var algorithmNode *ast.Node
	if first := astkit.Argument(call, 0); first != nil {
		algorithmNode = secexposure.ResolveConstant(first, context.Checker, 0)
	}
	algorithm := ""
	if algorithmNode != nil && ast.IsStringLiteralLike(algorithmNode) {
		algorithm = algorithmNode.Text()
	}
	if algorithm != "" && brokenCipher.Test(algorithm) {
		if ecbSuffix.Test(algorithm) {
			return "ECB mode encrypts equal blocks to equal output", true
		}
		return algorithm + " is a broken or outdated cipher", true
	}
	// Decryption must use the IV stored with the ciphertext, whatever it is.
	if iv := astkit.Argument(call, 2); name == "createCipheriv" && iv != nil && isFixedNodeIv(iv, call, context) {
		if algorithm != "" && aesKeyWrapAlgorithm.Test(algorithm) && isRfc3394DefaultIv(iv, context) {
			return "", false
		}
		return "a fixed IV makes equal messages encrypt identically", true
	}
	return "", false
}

// Only a broken algorithm or ECB on `createCipheriv` with a fresh IV can switch to `aes-256-gcm`
// by name: a decipher must keep reading existing data and a fixed IV would become a reused nonce.
func upgradesToGcm(name string, call *ast.Node, context *model.SecurityRuleContext) bool {
	var algorithm, iv *ast.Node
	if first := astkit.Argument(call, 0); first != nil {
		algorithm = ast.SkipOuterExpressions(first, ast.OEKAll)
	}
	if name != "createCipheriv" || algorithm == nil || !ast.IsStringLiteralLike(algorithm) {
		return false
	}
	if argument := astkit.Argument(call, ivArgumentIndex); argument != nil {
		iv = ast.SkipOuterExpressions(argument, ast.OEKAll)
	}
	if iv == nil || !ast.IsCallExpression(iv) || !brokenCipher.Test(algorithm.Text()) {
		return false
	}
	function, _ := secexposure.LibraryFunction(iv, context, []string{"crypto"})
	return function == "randomBytes"
}

func literalBuffer(input *ast.Node, method string, typeChecker *checker.Checker) bool {
	if input == nil {
		return false
	}
	value := secexposure.ResolveConstant(input, typeChecker, 0)
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(calleeOf(value)) {
		return false
	}
	if calleeOf(value).Name().Text() != method || !isNodeBuffer(receiverOf(calleeOf(value)), typeChecker) {
		return false
	}
	arguments := callArguments(value)
	if method == "alloc" {
		return len(arguments) > 0 && everyNumericLiteral(arguments)
	}
	return len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0])
}

func isVectorRead(reference *ast.Node, context *model.SecurityRuleContext) bool {
	call := tsx.Parent(reference)
	if !ast.IsCallExpression(call) {
		return false
	}
	method, _ := secexposure.LibraryFunction(call, context, []string{"assert", "assert/strict", "crypto", "zlib"})
	return method == "deepEqual" ||
		method == "deepStrictEqual" ||
		method == "sign" ||
		method == "verify" ||
		method == "deflateSync"
}

// Keep the warning actionable if the cipher escapes or processes any nonliteral input. Nil is undefined.
func vectorMessage(cipher *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	var message *ast.Node
	for _, reference := range coresyntaxast.ReferencesOf(cipher, context.File.AsNode(), context.Checker) {
		access := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(access) || receiverOf(access) != reference {
			return nil
		}
		use := tsx.Parent(access)
		if !ast.IsCallExpression(use) || calleeOf(use) != access {
			return nil
		}
		if access.Name().Text() == "final" || access.Name().Text() == "getAuthTag" {
			continue
		}
		input := astkit.Argument(use, 0)
		if message != nil || access.Name().Text() != "update" || !literalBuffer(input, "from", context.Checker) {
			return nil
		}
		if requestforgeryupload.MayChangeBeforeUse(input, context, input, use, func(reference *ast.Node) bool { return isVectorRead(reference, context) }) {
			return nil
		}
		message = secexposure.ResolveConstant(input, context.Checker, 0)
	}
	return message
}

// testVectorReason is the contextual reason of a fixed test vector; ok is false when the TypeScript returns
// undefined.
func testVectorReason(call *ast.Node, context *model.SecurityRuleContext) (string, bool) {
	declaration := tsx.Parent(call)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return "", false
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) || statement.Modifiers() != nil || !ast.IsSourceFile(tsx.Parent(statement)) {
		return "", false
	}
	typeChecker := context.Checker
	algorithm, key, iv := astkit.Argument(call, 0), astkit.Argument(call, 1), astkit.Argument(call, 2)
	if algorithm == nil || !ast.IsStringLiteralLike(algorithm) || !aesGcmAlgorithm.Test(algorithm.Text()) {
		return "", false
	}
	if !literalBuffer(key, "alloc", typeChecker) || !literalBuffer(iv, "alloc", typeChecker) {
		return "", false
	}
	if requestforgeryupload.MayChangeBeforeUse(key, context, key, call, nil) {
		return "", false
	}
	message := vectorMessage(declaration.Name(), context)
	if message == nil {
		return "", false
	}
	for _, candidate := range tsx.Statements(context.File.AsNode()) {
		if candidate.Pos() < statement.End() || !ast.IsExpressionStatement(candidate) {
			continue
		}
		assertion := candidate.Expression()
		if !ast.IsCallExpression(assertion) || len(callArguments(assertion)) < 2 {
			continue
		}
		if secexposure.ResolveConstant(astkit.Argument(assertion, 1), typeChecker, 0) != message {
			continue
		}
		method, _ := secexposure.LibraryFunction(assertion, context, []string{"assert", "assert/strict"})
		if method == "deepEqual" || method == "deepStrictEqual" {
			return "This looks like a fixed cipher test vector. Keep it separate from application data.", true
		}
	}
	return "", false
}

func CheckCipher(call *ast.Node, context *model.SecurityRuleContext) {
	if !secexposure.FileMentions(context.File, []string{"crypto"}) {
		return
	}
	name, ok := secexposure.LibraryFunction(call, context, []string{"crypto"})
	if !ok || name == "" || !cipherFunctions[name] {
		return
	}
	reason, weak := weaknessOf(name, call, context)
	if !weak || reason == "" {
		return
	}
	contextualReason := ""
	if name == "createCipheriv" {
		contextualReason, _ = testVectorReason(call, context)
	}
	var details *rule.Object
	if upgradesToGcm(name, call, context) {
		details = rule.NewObject().Set("upgradesToGcm", true)
	}
	context.Report(
		call,
		"insecure-cipher",
		"This cipher setup is weak ("+reason+"). Use `aes-256-gcm` with a random 12-byte IV per message.",
		contextualReason,
		details,
	)
}
