// Evidence that shows findings of the token and hashing rules by default.
package authcryptocomparison

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// A claim that names who the token speaks for.
	subjectClaim = jsre.MustCompile(`^(?:sub|email|mail|external_?id|[a-z_]*(?:user|contact|account)_?id)$`, "i")
	// A bare id can name anything, so its value has to come from a person or account.
	bareIdClaim = jsre.MustCompile(`^(?:id|uid|_id)$`, "i")
	personValue = jsre.MustCompile(`user|account|member|customer|contact|admin|person|profile|employee`, "i")
	// Claims through which the verifier can end or refuse a token without `exp`.
	limitingClaim = jsre.MustCompile(`^(?:exp|jti|nonce)$|expir|valid_?(?:until|to)|version|session_?id|token_?id`, "i")
	// Tokens that are meant to outlive a session.
	longLivedPurpose = jsre.MustCompile(`^api$|refresh|api[-_ ]?(?:key|token)|access[-_ ]?key|personal[-_ ]?access|unsubscribe|long[-_ ]?lived|permanent`, "i")
	storingMethod    = jsre.MustCompile(`^(?:create|insert|save|update|upsert|set|add|push|store)(?:[A-Z]|$)`, "")

	oldMajorRange    = jsre.MustCompile(`^[\^~=v]*\s*[0-8](?:\.[\dx*]+){0,2}(?:-[\w.]+)?$`, "")
	slowPasswordHash = jsre.MustCompile(`bcrypt|argon2|scrypt|pbkdf2`, "i")
	breachLookup     = jsre.MustCompile(`pwned|hibp`, "i")
	lookupName       = jsre.MustCompile(`cache|key$|fingerprint|etag|checksum`, "i")
)

// confirmed marks a finding as proven, which shows a rule that is hidden by default.
func confirmed(reason string) *rule.Object {
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", reason)
}

// namesSubject reports a payload literal whose copy would let the holder act as a person or account.
func namesSubject(payload *ast.Node) bool {
	return slices.ContainsFunc(payload.Properties(), func(property *ast.Node) bool {
		name, value := claim(property)
		if value == nil || ast.IsStringLiteralLike(value) {
			return false
		}
		return subjectClaim.Test(name) || bareIdClaim.Test(name) && personValue.Test(coreText(value))
	})
}

// claim is the name and value of a payload property; the value is nil for a method or computed name.
func claim(property *ast.Node) (name string, value *ast.Node) {
	name, named := secexposure.PropertyKeyName(property.Name())
	switch {
	case !named:
		return "", nil
	case ast.IsPropertyAssignment(property):
		return name, ast.SkipOuterExpressions(tsx.Unreparse(property.Initializer()), ast.OEKAll)
	case ast.IsShorthandPropertyAssignment(property):
		return name, property.Name()
	}
	return "", nil
}

// expiryIsDeliberate reports a token that the code ends another way, or whose missing expiry is a choice:
// an optional `expiresIn`, a claim the verifier can refuse, a stored token that can be deleted, or a
// purpose that outlives a session.
func expiryIsDeliberate(call, payload *ast.Node, optionsIndex int, options *ast.Node, context *model.SecurityRuleContext) bool {
	if options != nil && secexposure.FindProperty(options, "expiresIn") != nil {
		return true
	}
	if slices.ContainsFunc(payload.Properties(), func(property *ast.Node) bool {
		name, value := claim(property)
		return limitingClaim.Test(name) || value != nil && ast.IsStringLiteralLike(value) && longLivedPurpose.Test(value.Text())
	}) {
		return true
	}
	scope := coresyntaxast.EnclosingFunction(call)
	if scope != nil {
		if name, _ := secexposure.FunctionName(scope); longLivedPurpose.Test(name) {
			return true
		}
	}
	if argument := astkit.Argument(call, optionsIndex); argument != nil && assignsExpiryBeforeCall(call, argument, context.Checker, []string{"expiresIn"}) {
		return true
	}
	return isStored(call, scope, context)
}

// isStored reports a token that is written to a record or handed to a storing call, which is what makes
// it revocable.
func isStored(call, scope *ast.Node, context *model.SecurityRuleContext) bool {
	holder := outermostValue(call)
	if isStoringUse(holder) {
		return true
	}
	declaration := tsx.Parent(holder)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	if longLivedPurpose.Test(declaration.Name().Text()) {
		return true
	}
	if scope == nil {
		scope = context.File.AsNode()
	}
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(declaration.Name(), scope, context.Checker), func(reference *ast.Node) bool {
		return isStoringUse(outermostValue(reference))
	})
}

func outermostValue(node *ast.Node) *ast.Node {
	for isWrapperParent(tsx.Parent(node)) {
		node = tsx.Parent(node)
	}
	return node
}

// isStoringUse climbs the object literals around value to the assignment or call that takes them.
func isStoringUse(value *ast.Node) bool {
	for child, parent := value, tsx.Parent(value); parent != nil; child, parent = parent, tsx.Parent(parent) {
		switch {
		case ast.IsObjectLiteralExpression(parent), ast.IsArrayLiteralExpression(parent), ast.IsPropertyAssignment(parent), ast.IsShorthandPropertyAssignment(parent):
			continue
		case ast.IsBinaryExpression(parent):
			binary := parent.AsBinaryExpression()
			return binary.OperatorToken.Kind == ast.KindEqualsToken && child == binary.Right && ast.IsPropertyAccessExpression(binary.Left)
		case ast.IsCallExpression(parent):
			name, _ := secexposure.LastSegment(parent.Expression())
			return child != parent.Expression() && storingMethod.Test(name)
		}
		return false
	}
	return false
}

// declaresOldJsonwebtoken reports a project whose range only admits `jsonwebtoken` below 9. Version 9
// limits the algorithms to those that fit the key, which leaves nothing for a token header to choose.
func declaresOldJsonwebtoken(context *model.SecurityRuleContext) bool {
	return secexposure.NearestManifestAnswer(context.FS(), context.File.FileName(), func(manifest secexposure.Manifest, _ string) (bool, bool) {
		declared, found := secexposure.DeclaredRange(manifest, "jsonwebtoken")
		return oldMajorRange.Test(declared), found
	})
}

// passwordDigestProof leaves out digests that store no password: an upgrade that checks an old hash before
// it writes a slow one, a breach lookup, a cache key, and a server secret from the environment.
func passwordDigestProof(top *ast.Node, inputs []*ast.Node, broken bool, context *model.SecurityRuleContext) *rule.Object {
	if !broken || !slices.ContainsFunc(inputs, func(input *ast.Node) bool {
		return containsPasswordName(input) && !readsEnvironment(input)
	}) {
		return nil
	}
	if breachLookup.Test(context.File.Text()) || isLookupValue(top) {
		return nil
	}
	if scope := coresyntaxast.EnclosingFunction(top); scope != nil && slowPasswordHash.Test(context.NodeText(scope)) {
		return nil
	}
	return confirmed(evidence.BrokenPasswordDigest)
}

func readsEnvironment(node *ast.Node) bool {
	if ast.IsPropertyAccessExpression(node) && coreText(node) == "process.env" {
		return true
	}
	return tsx.ForEachChildUntil(node, readsEnvironment)
}

// isLookupValue reports a digest that is named as, or passed on as, a cache key.
func isLookupValue(top *ast.Node) bool {
	value := outermostValue(top)
	for ast.IsTemplateSpan(tsx.Parent(value)) || ast.IsTemplateExpression(tsx.Parent(value)) || ast.IsBinaryExpression(tsx.Parent(value)) && tsx.Parent(value).AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		value = outermostValue(tsx.Parent(value))
	}
	parent := tsx.Parent(value)
	name := ""
	switch {
	case ast.IsVariableDeclaration(parent), ast.IsPropertyAssignment(parent):
		name, _ = secexposure.PropertyKeyName(parent.Name())
	case ast.IsCallExpression(parent):
		name = coreText(parent.Expression())
	case ast.IsReturnStatement(parent), ast.IsArrowFunction(parent):
		name, _ = secexposure.FunctionName(coresyntaxast.EnclosingFunction(value))
	}
	return lookupName.Test(name)
}
