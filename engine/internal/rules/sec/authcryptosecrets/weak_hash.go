// Port of lib/security/auth-crypto/weak-hash.ts.
//
// `weak-hash`: a request credential (session token, Authorization header, API key) hashed with MD5
// or SHA-1. Checksums, ETags and cache keys over other data stay quiet: only the credential source
// makes the digest security-relevant. Passwords belong to weak-password-hash.
package authcryptosecrets

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const weakHashRuleID = "weak-hash"

var (
	weakNodeAlgorithms = map[string]bool{"md5": true, "sha1": true}
	weakWebAlgorithms  = map[string]bool{"sha-1": true}
	weakDigestMentions = rule.NewKey[bool]("authcryptosecrets.weakDigestMentions")
	// Objects whose `crypto` property is the global Web Crypto.
	globalScopes = map[string]bool{"globalThis": true, "window": true, "self": true}
	// Words in a request source's label that name a credential.
	credentialWords = map[string]bool{
		"authorization": true,
		"bearer":        true,
		"session":       true,
		"sid":           true,
		"token":         true,
		"secret":        true,
		"apikey":        true,
		"credential":    true,
		"credentials":   true,
	}
	// Tokens that carry no authority: pagination cursors and anti-forgery tokens.
	notCredentialWords = map[string]bool{
		"page": true, "cursor": true, "continuation": true, "next": true, "csrf": true, "xsrf": true, "captcha": true,
	}
	// Passwords are reported by weak-password-hash.
	passwordWords = map[string]bool{"pass": true, "password": true, "passwd": true, "pwd": true}
	// A digest stored under one of these names is a lookup or display value, not a security check.
	nonSecurityUsePattern = jsre.MustCompile(`cache|etag|checksum|bucket|shard|color|colour|avatar|gravatar`, "i")
	apiKeyLabel           = jsre.MustCompile(`api[-_]?key`, "gi")
	weakDigestText        = jsre.MustCompile(`md5|sha-?1`, "i")
)

func isCredentialLabel(label string) bool {
	words := secexposure.NameWords(apiKeyLabel.Replace(label, func(*jsre.Match) string { return "apikey" }))
	if slices.ContainsFunc(words, func(word string) bool { return passwordWords[word] || notCredentialWords[word] }) {
		return false
	}
	return slices.ContainsFunc(words, func(word string) bool { return credentialWords[word] })
}

// weakAlgorithm: ok is false for the TS `undefined`.
func weakAlgorithm(argument *ast.Node, context *model.SecurityRuleContext, algorithms map[string]bool, normalize func(algorithm string) string) (string, bool) {
	if argument == nil {
		return "", false
	}
	value := secexposure.ResolveConstant(argument, context.Checker, 0)
	// `subtle.digest({ name: 'SHA-1' }, data)`
	if ast.IsObjectLiteralExpression(value) {
		var name *ast.Node
		for _, property := range value.Properties() {
			if !ast.IsPropertyAssignment(property) {
				continue
			}
			if key, ok := secexposure.PropertyKeyName(property.Name()); ok && key == "name" {
				name = property
				break
			}
		}
		if name == nil || !ast.IsPropertyAssignment(name) {
			return "", false
		}
		value = secexposure.ResolveConstant(name.Initializer(), context.Checker, 0)
	}
	if !ast.IsStringLiteralLike(value) {
		return "", false
	}
	if algorithms[normalize(value.Text())] {
		return value.Text(), true
	}
	return "", false
}

// `X.pipe(createHash('md5'))` hashes what X streams; for `Readable.from([a, b])` that is its items.
func pipedInputs(hashCall *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	pipe := tsx.Parent(hashCall)
	if pipe == nil || !ast.IsCallExpression(pipe) {
		return nil
	}
	pipeArguments := tsx.Arguments(pipe)
	if len(pipeArguments) == 0 || tsx.Unreparse(pipeArguments[0]) != hashCall {
		return nil
	}
	callee := ast.SkipOuterExpressions(pipe.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "pipe" {
		return nil
	}
	source := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	if ast.IsCallExpression(source) && ast.IsPropertyAccessExpression(source.Expression()) {
		from := source.Expression()
		var items *ast.Node
		if sourceArguments := tsx.Arguments(source); len(sourceArguments) > 0 {
			items = ast.SkipOuterExpressions(sourceArguments[0], ast.OEKAll)
		}
		if from.Name().Text() == "from" && strings.HasSuffix(context.NodeText(from.Expression()), "Readable") && items != nil {
			if ast.IsArrayLiteralExpression(items) {
				return slices.Clone(items.Elements())
			}
			return []*ast.Node{items}
		}
	}
	return []*ast.Node{source}
}

// `createHash('sha1').update(a).update(b).digest('hex')`: the outermost call of the chain and every
// update argument.
func updateChain(hashCall *ast.Node) (top *ast.Node, updates []*ast.Node) {
	top = hashCall
	for {
		access := tsx.Parent(top)
		if access == nil || !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != top {
			break
		}
		call := tsx.Parent(access)
		if call == nil || !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
			break
		}
		if callArguments := tsx.Arguments(call); access.Name().Text() == "update" && len(callArguments) > 0 {
			updates = append(updates, callArguments[0])
		}
		top = call
	}
	return top, updates
}

// The variable, property or assignment target the finished digest is stored under; ok is false for undefined.
func storedUnder(top *ast.Node) (string, bool) {
	current := top
	for tsx.Parent(current) != nil && (ast.IsParenthesizedExpression(tsx.Parent(current)) ||
		ast.IsAsExpression(tsx.Parent(current)) ||
		ast.IsAwaitExpression(tsx.Parent(current))) {
		current = tsx.Parent(current)
	}
	parent := tsx.Parent(current)
	if parent == nil {
		return "", false
	}
	if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		return parent.Name().Text(), true
	}
	if ast.IsPropertyAssignment(parent) {
		return secexposure.PropertyKeyName(parent.Name())
	}
	if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return textOf(parent.AsBinaryExpression().Left), true
	}
	return "", false
}

// textOf is node.getText(sourceFile) for a node whose source file is found through its parents.
func textOf(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

type weakDigest struct {
	algorithm string
	top       *ast.Node
	inputs    []*ast.Node
}

func nodeDigest(call *ast.Node, context *model.SecurityRuleContext) *weakDigest {
	info := secexposure.LibraryInfo(call, context)
	if info == nil || info.Module == nil || *info.Module != "crypto" {
		return nil
	}
	exported := info.Method
	if exported == nil {
		exported = info.Exported
	}
	if exported == nil || *exported != "createHash" {
		return nil
	}
	arguments := tsx.Arguments(call)
	var first *ast.Node
	if len(arguments) > 0 {
		first = arguments[0]
	}
	algorithm, ok := weakAlgorithm(first, context, weakNodeAlgorithms, secexposure.DigestName)
	if !ok {
		return nil
	}
	top, updates := updateChain(call)
	return &weakDigest{algorithm: algorithm, top: top, inputs: append(updates, pipedInputs(call, context)...)}
}

// An identifier bound to the `crypto` module as one of `exports`; `'*'` and `'default'` stand for the
// module itself.
func isCryptoImport(node *ast.Node, context *model.SecurityRuleContext, exports ...string) bool {
	binding := securitybindings.ImportedFrom(node, context.Checker)
	if binding == nil || binding.Module != "crypto" {
		return false
	}
	exported := ""
	if binding.Exported != nil {
		exported = *binding.Exported
	}
	return slices.Contains(exports, exported)
}

// An identifier bound to a global (no declaration in the project, or one in a declaration file such
// as lib.dom); a local `const window = {...}` shadows it.
func isGlobalBinding(node *ast.Node, context *model.SecurityRuleContext, names map[string]bool) bool {
	if !ast.IsIdentifier(node) || !names[node.Text()] {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return true
	}
	return ast.GetSourceFileOfNode(symbol.Declarations[0]).IsDeclarationFile
}

var globalCryptoNames = map[string]bool{"crypto": true}

// The global `crypto`.
func isGlobalCrypto(node *ast.Node, context *model.SecurityRuleContext) bool {
	return isGlobalBinding(node, context, globalCryptoNames)
}

// Web Crypto's `SubtleCrypto`: `crypto.subtle` on the global, `globalThis`/`window`/`self`, or the
// `crypto` module; `webcrypto.subtle`; or `subtle` imported from `crypto`.
func isSubtleCrypto(receiver *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsIdentifier(receiver) {
		return isCryptoImport(receiver, context, "subtle")
	}
	if !ast.IsPropertyAccessExpression(receiver) || receiver.Name().Text() != "subtle" {
		return false
	}
	owner := ast.SkipOuterExpressions(receiver.Expression(), ast.OEKAll)
	if ast.IsIdentifier(owner) {
		return isGlobalCrypto(owner, context) || isCryptoImport(owner, context, "*", "default", "webcrypto")
	}
	if !ast.IsPropertyAccessExpression(owner) {
		return false
	}
	root := ast.SkipOuterExpressions(owner.Expression(), ast.OEKAll)
	if owner.Name().Text() == "crypto" {
		return isGlobalBinding(root, context, globalScopes)
	}
	return owner.Name().Text() == "webcrypto" && isCryptoImport(root, context, "*", "default")
}

// `crypto.subtle.digest('SHA-1', data)`, from the global or the `crypto` module's webcrypto.
func webDigest(call *ast.Node, context *model.SecurityRuleContext) *weakDigest {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "digest" {
		return nil
	}
	if !isSubtleCrypto(ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll), context) {
		return nil
	}
	arguments := tsx.Arguments(call)
	var first *ast.Node
	if len(arguments) > 0 {
		first = arguments[0]
	}
	// WebCrypto accepts only the hyphenated names, in any letter case.
	algorithm, ok := weakAlgorithm(first, context, weakWebAlgorithms, jskit.ToLowerCase)
	if !ok || len(arguments) < 2 {
		return nil
	}
	return &weakDigest{algorithm: algorithm, top: call, inputs: []*ast.Node{arguments[1]}}
}

func credentialTrace(inputs []*ast.Node, context *model.SecurityRuleContext) *model.Trace {
	for _, input := range inputs {
		trace := context.Taint.Trace(input, model.SinkKindSQL, nil)
		if trace != nil && isCredentialLabel(trace.Label) {
			return trace
		}
	}
	return nil
}

func mentionsWeakDigest(context *model.SecurityRuleContext) bool {
	return weakDigestMentions.InFile(context.Context, func() bool { return weakDigestText.Test(context.Text) })
}

// CheckWeakHash is checkWeakHash of weak-hash.ts. The call is a CallExpression.
func CheckWeakHash(call *ast.Node, context *model.SecurityRuleContext) {
	if !mentionsWeakDigest(context) {
		return
	}
	digest := nodeDigest(call, context)
	if digest == nil {
		digest = webDigest(call, context)
	}
	if digest == nil {
		return
	}
	stored, _ := storedUnder(digest.top)
	if nonSecurityUsePattern.Test(stored) {
		return
	}
	trace := credentialTrace(digest.inputs, context)
	if trace == nil {
		return
	}
	context.Report(
		call,
		weakHashRuleID,
		"`"+trace.Label+"` is hashed with "+digest.algorithm+", whose collisions are practical to compute. Use SHA-256 or stronger, or HMAC-SHA-256 with a server key when the digest identifies a credential.",
		"",
		rule.NewObject().Set("taint", trace),
	)
}
