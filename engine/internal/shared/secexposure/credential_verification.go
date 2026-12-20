// Port of lib/security/auth-crypto/credential-verification.ts.
// Whether a credential route's handler checks a password or one-time code it receives: a password-hash compare,
// a key derivation compared with a stored hash, a constant-time compare of a submitted secret, an OTP check or
// passport's local strategy. Those are what a brute-force attacker guesses against, so auth-route-without-rate-limit
// marks the route confirmed. Token verification (jsonwebtoken, jose) is not: it authenticates an existing session.
package secexposure

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	passwordCompares    = map[string]bool{"compare": true, "compareSync": true}
	nativeHashVerifiers = map[string]bool{"compare": true, "compareSync": true, "verify": true, "verifySync": true}
	verifyOnly          = map[string]bool{"verify": true}
	otplibVerifiers     = map[string]bool{"verify": true, "check": true}
	verifierCalls       = map[string]map[string]bool{
		"bcrypt":          passwordCompares,
		"bcryptjs":        passwordCompares,
		"bcrypt-nodejs":   passwordCompares,
		"bcrypt-ts":       passwordCompares,
		"@node-rs/bcrypt": nativeHashVerifiers,
		"argon2":          verifyOnly,
		"@node-rs/argon2": nativeHashVerifiers,
		"otplib":          otplibVerifiers,
		"speakeasy":       verifyOnly,
	}
)

// node:crypto calls that verify only next to a comparison with stored data, since they also hash at signup or check
// webhook signatures.
var (
	keyDerivations   = map[string]bool{"scrypt": true, "scryptSync": true, "pbkdf2": true, "pbkdf2Sync": true}
	signatureDigests = map[string]bool{"createHmac": true, "createHash": true}
	storedValue      = jsre.MustCompile(`hash|stored|digest|derived|saved`, "i")
	submittedSecret  = jsre.MustCompile(`password|passphrase|passcode|secret|\bpin\b|otp|\bcode\b|api_?key`, "i")
	nodeModulesPath  = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")
)

// Project functions followed from the handler: `authService.login()` -> `user.checkPassword()` -> bcrypt.
const (
	maxCallDepth         = 3
	maxFollowedFunctions = 40
)

func rootIdentifier(expression *ast.Node) *ast.Node {
	node := sharedmisc.UnwrapExpression(expression)
	for ast.IsPropertyAccessExpression(node) {
		node = sharedmisc.UnwrapExpression(node.Expression())
	}
	return node
}

func calleeName(callee *ast.Node) (string, bool) {
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

// calledLibrary is the `{ module, name }` a call runs.
type calledLibrary struct {
	module string
	name   string
}

// The { module, name } a call runs: `bcrypt.compare(...)`, or `compare(...)` imported from bcrypt.
func libraryCall(call *ast.Node, typeChecker *checker.Checker) (calledLibrary, bool) {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	name, hasName := calleeName(callee)
	if !hasName || name == "" {
		return calledLibrary{}, false
	}
	binding := securitybindings.ImportedFrom(rootIdentifier(callee), typeChecker)
	if binding == nil {
		return calledLibrary{}, false
	}
	methodOrExport := name
	if ast.IsIdentifier(callee) {
		methodOrExport = ""
		if binding.Exported != nil {
			methodOrExport = *binding.Exported
		}
	}
	if methodOrExport == "" {
		return calledLibrary{}, false
	}
	return calledLibrary{module: binding.Module, name: methodOrExport}, true
}

func cryptoCallName(node *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if !ast.IsCallExpression(node) {
		return "", false
	}
	called, ok := libraryCall(node, typeChecker)
	if ok && called.module == "crypto" {
		return called.name, true
	}
	return "", false
}

func enclosingFunction(node *ast.Node) *ast.Node {
	if function := ast.FindAncestor(node.Parent, ast.IsFunctionLike); function != nil {
		return function
	}
	return ast.GetSourceFileOfNode(node).AsNode()
}

func contains(root *ast.Node, predicate func(node *ast.Node) bool) bool {
	return predicate(root) || tsx.ForEachChildUntil(root, func(child *ast.Node) bool {
		return contains(child, predicate)
	})
}

// A derived key compared with what was stored: `timingSafeEqual(derived, stored)`, `derived.equals(hash)` or
// `derived === user.passwordHash`.
func comparesWithStored(owner *ast.Node, typeChecker *checker.Checker) bool {
	return contains(owner, func(node *ast.Node) bool {
		if name, ok := cryptoCallName(node, typeChecker); ok && name == "timingSafeEqual" {
			return true
		}
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) {
			return node.Expression().Name().Text() == "equals"
		}
		if !ast.IsBinaryExpression(node) {
			return false
		}
		binary := node.AsBinaryExpression()
		kind := binary.OperatorToken.Kind
		equality := kind == ast.KindEqualsEqualsEqualsToken || kind == ast.KindExclamationEqualsEqualsToken
		return equality && (storedValue.Test(nodeText(binary.Left)) || storedValue.Test(nodeText(binary.Right)))
	})
}

func callsAnyOf(owner *ast.Node, names map[string]bool, typeChecker *checker.Checker) bool {
	return contains(owner, func(node *ast.Node) bool {
		name, _ := cryptoCallName(node, typeChecker)
		return names[name]
	})
}

// `timingSafeEqual(submittedPassword, storedPassword)`, but not a webhook check against an HMAC or hash digest.
func comparesSubmittedSecret(call *ast.Node, owner *ast.Node, typeChecker *checker.Checker) bool {
	if callsAnyOf(owner, keyDerivations, typeChecker) {
		return true
	}
	if callsAnyOf(owner, signatureDigests, typeChecker) {
		return false
	}
	return slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool {
		return submittedSecret.Test(nodeText(argument))
	})
}

func cryptoVerifier(call *ast.Node, name string, typeChecker *checker.Checker) bool {
	owner := enclosingFunction(call)
	if keyDerivations[name] {
		return comparesWithStored(owner, typeChecker)
	}
	return name == "timingSafeEqual" && comparesSubmittedSecret(call, owner, typeChecker)
}

// `bcrypt.compare(...)`, `authenticator.verify(...)` from otplib, or a node:crypto check against stored data.
func verifierText(call *ast.Node, typeChecker *checker.Checker) (string, bool) {
	called, ok := libraryCall(call, typeChecker)
	if !ok {
		return "", false
	}
	var verifies bool
	if called.module == "crypto" {
		verifies = cryptoVerifier(call, called.name, typeChecker)
	} else {
		verifies = verifierCalls[called.module][called.name]
	}
	if !verifies {
		return "", false
	}
	return called.module + " " + called.name, true
}

// `passport.authenticate('local', ...)` checks a username and password.
func isPassportLocal(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "authenticate" {
		return false
	}
	if binding := securitybindings.ImportedFrom(rootIdentifier(callee), typeChecker); binding == nil || binding.Module != "passport" {
		return false
	}
	arguments := tsx.Arguments(call)
	return len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == "local"
}

func hasBody(node *ast.Node) bool {
	if node == nil {
		return false
	}
	isFunction := ast.IsFunctionDeclaration(node) || ast.IsMethodDeclaration(node) || ast.IsFunctionExpression(node) || ast.IsArrowFunction(node)
	return isFunction && node.Body() != nil
}

func isProjectFunction(node *ast.Node) bool {
	source := ast.GetSourceFileOfNode(node)
	return !source.IsDeclarationFile && !nodeModulesPath.Test(source.FileName())
}

// What a declaration assigns: `const fn = () => {}`, `{ login: () => {} }` or a JavaScript `this.login = () => {}`.
func assignedValue(declaration *ast.Node) *ast.Node {
	if declaration == nil {
		return nil
	}
	if (ast.IsVariableDeclaration(declaration) || ast.IsPropertyAssignment(declaration)) && declaration.Initializer() != nil {
		return sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	// A JavaScript expando's declaration is the assignment itself, or its left side.
	assignment := declaration
	if ast.IsPropertyAccessExpression(declaration) {
		assignment = declaration.Parent
	}
	if assignment != nil && ast.IsBinaryExpression(assignment) && assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return sharedmisc.UnwrapExpression(assignment.AsBinaryExpression().Right)
	}
	return declaration
}

// The project function a call or handler reference runs, following import aliases and assignments.
func calledFunction(target *ast.Node, typeChecker *checker.Checker) *ast.Node {
	node := sharedmisc.UnwrapExpression(target)
	name := node
	if ast.IsPropertyAccessExpression(node) {
		name = node.Name()
	}
	if !ast.IsIdentifier(name) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
	}
	function := assignedValue(declaration)
	if hasBody(function) && isProjectFunction(function) {
		return function
	}
	return nil
}

type verifierSearch struct {
	checker  *checker.Checker
	followed map[*ast.Node]bool
}

func findVerifier(node *ast.Node, search *verifierSearch, depth int) (string, bool) {
	if ast.IsCallExpression(node) {
		if found, ok := verifierText(node, search.checker); ok {
			return found, true
		}
		if isPassportLocal(node, search.checker) {
			return "passport local strategy", true
		}
		if found, ok := followCall(tsx.Unreparse(node.Expression()), search, depth); ok {
			return found, true
		}
	}
	var verifier string
	var found bool
	tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		verifier, found = findVerifier(child, search, depth)
		return found
	})
	return verifier, found
}

func followCall(callee *ast.Node, search *verifierSearch, depth int) (string, bool) {
	if depth >= maxCallDepth || len(search.followed) >= maxFollowedFunctions {
		return "", false
	}
	target := calledFunction(callee, search.checker)
	if target == nil || search.followed[target] {
		return "", false
	}
	search.followed[target] = true
	return findVerifier(target.Body(), search, depth+1)
}

// CredentialVerifier is credentialVerifier: the verifier one of the route's handlers or middleware runs, as
// "<package> <function>"; ok is false when the TS returns undefined.
func CredentialVerifier(handlers []*ast.Node, checker *checker.Checker) (verifier string, ok bool) {
	search := &verifierSearch{checker: checker, followed: map[*ast.Node]bool{}}
	for _, handler := range handlers {
		// `app.post('/login', login)` or `authController.login`: the function the reference names.
		isReference := ast.IsIdentifier(handler) || ast.IsPropertyAccessExpression(handler)
		var referenced *ast.Node
		if isReference {
			referenced = calledFunction(handler, checker)
		}
		var found string
		var foundOK bool
		if referenced != nil {
			found, foundOK = findVerifier(referenced.Body(), search, 1)
		} else {
			found, foundOK = findVerifier(handler, search, 0)
		}
		if foundOK {
			return found, true
		}
	}
	return "", false
}
