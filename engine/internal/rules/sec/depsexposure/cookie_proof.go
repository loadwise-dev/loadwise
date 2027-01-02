package depsexposure

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// credentialNoun is what a cookie that signs its holder in is called; `session_status` and `token_expiry` end in
// something else.
var credentialNoun = jsre.MustCompile(`^(?:[a-z]*tokens?|jwt|sid|[a-z]*sess(?:ions?)?(?:id)?)\d*$`, "")

// broadCredentialNoun also names login state that scripts may read, so the value has to be a credential as well.
var broadCredentialNoun = jsre.MustCompile(`^(?:auth(?:entication|orization)?|access|refresh)\d*$`, "")

// openTokenWord marks tokens that scripts read on purpose or that sign nobody in.
var openTokenWord = jsre.MustCompile(
	`^(?:form|request|public|publishable|guest|visitor|anon(?:ymous)?|cart|basket|checkout|captcha|recaptcha|analytics|tracking|push|device|page|cursor|next|sync|state|nonce|theme|design|share|invite|preview)$`, "")
var antiForgeryText = jsre.MustCompile(`csrf|xsrf|forgery`, "i")
var trailingNameWords = []string{"id", "key", "name", "value", "cookie"}

// Express adds no flag of its own. Other servers with a `cookie` method read defaults from their configuration.
var expressModules = map[string]bool{"express": true, "express-serve-static-core": true}

// isBareCredentialWrite: `res.cookie(name, value)` on an Express response, where the name is a credential's and the
// value is made at run time. Nothing else adds a flag, so the missing options are the whole story.
func isBareCredentialWrite(call *ast.Node, context *rule.Context) bool {
	arguments := call.Arguments()
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if len(arguments) != 2 || !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "cookie" {
		return false
	}
	value := sharedmisc.UnwrapExpression(arguments[1])
	if ast.IsSpreadElement(value) || ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || antiForgeryText.Test(tsx.Text(context.File, value)) {
		return false
	}
	cookieName := astkit.StaticName(arguments[0])
	if name := sharedmisc.UnwrapExpression(arguments[0]); ast.IsIdentifier(name) {
		if text, literal := astkit.StringLiteralText(sharedmisc.ConstInitializer(name, context.Checker)); literal {
			cookieName = text
		}
	}
	return namesCredential(cookieName, astkit.StaticName(value)) && isExpressResponse(callee.Expression(), context) &&
		isRuntimeText(value, context)
}

func namesCredential(cookieName, valueName string) bool {
	if antiForgeryText.Test(cookieName) {
		return false
	}
	noun, valueNoun := headNoun(cookieName), headNoun(valueName)
	return credentialNoun.Test(noun) && !hasOpenTokenWord(valueName) ||
		broadCredentialNoun.Test(noun) && credentialNoun.Test(valueNoun)
}

func hasOpenTokenWord(name string) bool {
	return slices.ContainsFunc(nameWords(name), openTokenWord.Test)
}

// headNoun is the word that says what the name is, `token` in `access_token_cookie`; "" when another word opens it up.
func headNoun(name string) string {
	words := nameWords(name)
	for len(words) > 1 && slices.Contains(trailingNameWords, words[len(words)-1]) {
		words = words[:len(words)-1]
	}
	if len(words) == 0 || slices.ContainsFunc(words, openTokenWord.Test) {
		return ""
	}
	return words[len(words)-1]
}

// isExpressResponse: the response is a handler's parameter, either typed by Express or left untyped, as in
// `(req, res) => {}`.
func isExpressResponse(receiver *ast.Node, context *rule.Context) bool {
	root := chainRootIdentifier(receiver)
	if root == nil || root.Text() != "res" && root.Text() != "response" {
		return false
	}
	declaration := astkit.ValueDeclaration(root, context.Checker)
	if declaration == nil || !ast.IsParameterDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	if declared := declaration.Type(); declared == nil || declared.Kind == ast.KindAnyKeyword {
		return true
	}
	binding := securitybindings.DeclaredTypeImport(root, context.Checker)
	return binding != nil && expressModules[binding.Module]
}

// isRuntimeText: the value is not one of a few fixed markers, a flag, a count or an anti-forgery token.
func isRuntimeText(value *ast.Node, context *rule.Context) bool {
	if ast.IsIdentifier(value) {
		if initializer := sharedmisc.ConstInitializer(value, context.Checker); initializer != nil &&
			antiForgeryText.Test(tsx.Text(context.File, initializer)) {
			return false
		}
	}
	const fixedOrCounted = checker.TypeFlagsStringLiteral | checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike
	valueType := context.Checker.GetTypeAtLocation(value)
	if valueType.IsUnion() {
		return slices.ContainsFunc(valueType.Types(), func(member *checker.Type) bool {
			return member.Flags()&(fixedOrCounted|checker.TypeFlagsNull|checker.TypeFlagsUndefined) == 0
		})
	}
	return valueType.Flags()&fixedOrCounted == 0
}
