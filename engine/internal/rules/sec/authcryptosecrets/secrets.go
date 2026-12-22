// Port of lib/security/auth-crypto/secrets.ts.
//
// Credentials written into source: known token shapes, signing keys and named secret values.
package authcryptosecrets

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposuremass"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	message          = "A credential is hardcoded here and will be readable by anyone with the repository or the build. Load it from the environment or a secret manager and rotate the exposed value."
	lowEntropyReason = "The value has low entropy; confirm it is a real credential and not a label or sample."
	fixtureReason    = "Credential-shaped literal in a test or fixture source."
)

// Token formats come from the shared provider table; only the key block is a source-specific shape.
var (
	privateKeyBlock = jsre.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA |ENCRYPTED )?PRIVATE KEY-----\s*[A-Za-z0-9+/=\s]{40,}`, "")
	// Quick gate so that ordinary strings skip the key block regex.
	privateKeyMarker = jsre.MustCompile(`PRIVATE KEY`, "")
)

const (
	shortestKnownCredential = 20
	shortestNamedSecret     = 12
	shortestSigningKey      = 6
	highEntropyBits         = 3.2
	highEntropyClasses      = 3
)

var namedSecretSuffixes = []string{
	"secret",
	"password",
	"passwd",
	"apikey",
	"jwtsecret",
	"privatekey",
	"accesstoken",
	"authtoken",
	"clientsecret",
	"encryptionkey",
}

var strongPlaceholderFragments = []string{
	"changeme",
	"change-me",
	"change_me",
	"your",
	"xxx",
	"example",
	"dummy",
	"placeholder",
	"replace",
	"todo",
	"sample",
	"insert",
	"redacted",
	"fake",
	"${",
	"***",
	"...",
}

var placeholderWords = map[string]bool{
	"secret":    true,
	"password":  true,
	"passwd":    true,
	"test":      true,
	"dev":       true,
	"default":   true,
	"demo":      true,
	"foo":       true,
	"bar":       true,
	"local":     true,
	"localhost": true,
	"none":      true,
	"null":      true,
	"undefined": true,
	"token":     true,
	"key":       true,
	"admin":     true,
	"abc":       true,
	"my":        true,
	"super":     true,
	"jwt":       true,
	"api":       true,
	"access":    true,
	"auth":      true,
	"the":       true,
	"for":       true,
	"this":      true,
	"is":        true,
	"here":      true,
	"string":    true,
	"value":     true,
	"random":    true,
	"some":      true,
}

var sampleNameWords = map[string]bool{
	"example": true, "examples": true, "sample": true, "demo": true, "mock": true, "fake": true, "dummy": true,
	"fixture": true, "seed": true,
}

var (
	sampleFileName = jsre.MustCompile(`example|swagger|openapi|mock|fixture|seed|demo|sample|stub`, "i")
	// Publishable keys are meant to ship in client code: PostHog project keys and Stripe publishable
	// keys.
	publicKeyShape = jsre.MustCompile(`^(?:phc_|pk_(?:live|test)_)`, "")
)

// signingKeyModules lists the keys of `signingKeyCalls` in the order Object.keys gives them.
var signingKeyModules = []string{"jsonwebtoken", "crypto"}

var signingKeyCalls = map[string]map[string]bool{
	"jsonwebtoken": {"sign": true, "verify": true},
	"crypto":       {"createHmac": true},
}

var (
	environmentVariableName = jsre.MustCompile(`^[A-Z][A-Z0-9_]*$`, "")
	identifierLike          = jsre.MustCompile(`^\p{L}+(?:[-_. :/]\p{L}+)*$`, "u")
	urlOrPath               = jsre.MustCompile(`^(?:[a-z][a-z0-9+.-]*:\/\/|\.{0,2}\/)`, "i")
	angleBracketPlaceholder = jsre.MustCompile(`^<[^<>]+>$`, "")
	startsWithLetter        = jsre.MustCompile(`^[a-z]`, "")
	onlyDigits              = jsre.MustCompile(`^\d+$`, "")
	whitespace              = jsre.MustCompile(`\s`, "")
	// Self-describing test text such as 'ci-test-app-secrets-key-32-chars-min': an explicit label
	// prefix followed by at least three lowercase words, which random credentials do not form.
	selfLabelledPlaceholder = jsre.MustCompile(`^(?:ci-test|test|dummy|fake|mock)-(?:[a-z]{2,}-){2}[a-z0-9]+(?:-[a-z0-9]+)*$`, "")
	runtimeConfigFile       = jsre.MustCompile(`(?:^|[\\/])config(?:[\\/]|$)`, "i")
	// `postgres://app:<password>@db.internal/app`: the password in a URL's user information. In a
	// template head such as `postgres://app:<password>@${host}`, the host is interpolated after the `@`.
	urlPassword             = jsre.MustCompile(`^[a-z][a-z0-9+.-]*:\/\/[^\s:/?#@]*:([^\s/?#@]+)@[^\s/?#@]`, "i")
	templateHeadUrlPassword = jsre.MustCompile(`^[a-z][a-z0-9+.-]*:\/\/[^\s:/?#@]*:([^\s/?#@]+)@$`, "i")
	// `{{ db_password }}`, `$(DB_PASSWORD)`, `%DB_PASSWORD%` and `__DB_PASSWORD__` are filled in by a template or deploy step.
	templatePlaceholder  = jsre.MustCompile(`^(?:\{\{.*\}\}|\$\(.*\)|%[^%]+%|__.+__)$`, "s")
	samplePersonaValues  = jsre.MustCompile(`^(?:john\s+doe|jane\s+doe|john@doe\.com|jane@doe\.com)$`, "i")
	pathSegmentSeparator = jsre.MustCompile(`[\\/]`, "")
)

const (
	shortestUrlPassword = 8
	jwtWeakSecretRule   = "jwt-weak-secret-literal"
)

// Every string inside an object asks about it, so the scan runs once per object, not once per
// string. The answer depends only on the object's own syntax, so a reused node keeps it.
var sampleObjectLiterals = rule.NewKey[map[*ast.Node]bool]("authcryptosecrets.sampleObjectLiterals")

// Whether the file's own name marks it as a sample, asked for every string literal of the file.
var sampleFiles = rule.NewKey[bool]("authcryptosecrets.sampleFiles")

// Repository roots found during one program's analysis, so a scan neither repeats the lookup nor sees an older scan's.
var repositoryRootsByProgram = rule.NewKey[coreproject.RepositoryRootCache]("authcryptosecrets.repositoryRoots")

func isEnvironmentVariableName(value string) bool {
	return environmentVariableName.Test(value)
}

// Letters in any script, so translated labels such as 'API-Schlüssel' count too.
func isIdentifierLike(value string) bool {
	return identifierLike.Test(value)
}

// Words ending in "here", such as `session_cookie_secret_key_here`: an instruction to fill in a value.
func isFillInPhrase(value string) bool {
	words := secexposure.NameWords(value)
	return isIdentifierLike(value) && len(words) > 1 && words[len(words)-1] == "here"
}

func isUrlOrPath(value string) bool {
	return urlOrPath.Test(value)
}

func hasStrongPlaceholder(value string) bool {
	if angleBracketPlaceholder.Test(value) {
		return true
	}
	lowered := jskit.ToLowerCase(value)
	return slices.ContainsFunc(strongPlaceholderFragments, func(fragment string) bool {
		if !startsWithLetter.Test(fragment) {
			return strings.Contains(lowered, fragment)
		}
		return strings.HasPrefix(lowered, fragment) ||
			strings.HasSuffix(lowered, fragment) ||
			strings.Contains(lowered, "-"+fragment+"-") ||
			strings.Contains(lowered, "_"+fragment+"_")
	})
}

// lettersAndDigits is `text.toLowerCase().replaceAll(/[^a-z0-9]/g, ”)`.
func lettersAndDigits(text string) string {
	lowered := jskit.ToLowerCase(text)
	kept := make([]byte, 0, len(lowered))
	for index := 0; index < len(lowered); index++ {
		character := lowered[index]
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') {
			kept = append(kept, character)
		}
	}
	return string(kept)
}

func isPlaceholder(value string, name string) bool {
	if hasStrongPlaceholder(value) {
		return true
	}
	normalized := lettersAndDigits(value)
	if name != "" && normalized == lettersAndDigits(name) {
		return true
	}
	return !slices.ContainsFunc(secexposure.NameWords(value), func(word string) bool {
		return !placeholderWords[word] && !onlyDigits.Test(word)
	})
}

func characterClasses(value string) int {
	hasLower, hasUpper, hasDigit, hasOther := false, false, false, false
	for _, character := range value {
		switch {
		case character >= 'a' && character <= 'z':
			hasLower = true
		case character >= 'A' && character <= 'Z':
			hasUpper = true
		case character >= '0' && character <= '9':
			hasDigit = true
		default:
			hasOther = true
		}
	}
	count := 0
	for _, present := range []bool{hasLower, hasUpper, hasDigit, hasOther} {
		if present {
			count++
		}
	}
	return count
}

func hasSecretName(name string) bool {
	normalized := lettersAndDigits(name)
	return slices.ContainsFunc(namedSecretSuffixes, func(suffix string) bool { return strings.HasSuffix(normalized, suffix) })
}

func isRepeatedCharacters(value string) bool {
	// `new Set(value)` iterates the string by code point.
	distinct := map[rune]bool{}
	for _, character := range value {
		distinct[character] = true
	}
	return len(distinct) <= 2
}

// literalText is `literal.text`: the cooked text, which a template with an invalid escape does not have. ok is false
// for the TS undefined.
func literalText(literal *ast.Node) (string, bool) {
	switch literal.Kind {
	case ast.KindNoSubstitutionTemplateLiteral, ast.KindTemplateHead, ast.KindTemplateMiddle, ast.KindTemplateTail:
		if literal.TemplateLiteralLikeData().TemplateFlags&ast.TokenFlagsContainsInvalidEscape != 0 {
			return "", false
		}
	}
	return literal.Text(), true
}

// The context of one token is centred on the token's own line, so a multi-line literal is judged line by line. The
// token's characters need no escapes, so its first occurrence in the literal's source text gives that line.
func sourceLinesAround(literal *ast.Node, context *model.SecurityRuleContext, token string) string {
	sourceFile := context.File
	start := context.Start(literal)
	offset := strings.Index(context.Text[start:literal.End()], token)
	line := tsx.ECMALine(sourceFile, start+max(0, offset))
	lineStarts := scanner.GetECMALineStarts(sourceFile)
	starts := make([]int, len(lineStarts))
	for index, position := range lineStarts {
		starts[index] = int(position)
	}
	return coreproject.TextLinesAround(context.Text, starts, line)
}

func checkKnownCredential(literal *ast.Node, context *model.SecurityRuleContext) {
	text, defined := literalText(literal)
	if !defined {
		text = literal.TemplateLiteralLikeData().RawText
	}
	if text == "" || jskit.Length(text) < shortestKnownCredential {
		return
	}
	hasPrivateKey := privateKeyMarker.Test(text) &&
		privateKeyBlock.Test(text) &&
		!publicKeyShape.Test(text) &&
		!hasStrongPlaceholder(text)
	nearby := func(token string, _ int) string { return sourceLinesAround(literal, context, token) }
	if !hasPrivateKey && !coreproject.HasProviderCredential(text, nearby, false) {
		return
	}
	isFixture := !context.FileContext.IsTestSource &&
		sharedmisc.ClassifyExecutionContextOf(context.Context, context.File, nil).Runtime == sharedmisc.RuntimeTestFixture
	if isFixture {
		context.Report(literal, "hardcoded-secret", message, fixtureReason, nil)
		return
	}
	context.Report(
		literal,
		"hardcoded-secret",
		message,
		"",
		knownCredentialConfidence(literal, text, hasPrivateKey, context, func() bool {
			return coreproject.HasProviderCredential(text, nearby, true)
		}),
	)
}

// The file's path from its repository root; outside a repository, from the analysed project's tsconfig folder, so a
// project scanned from elsewhere keeps its own `examples/` folder in the path.
func credentialPath(context *model.SecurityRuleContext) string {
	cache := repositoryRootsByProgram.InProgram(context.Program, func() coreproject.RepositoryRootCache {
		return coreproject.RepositoryRootCache{}
	})
	projectRoot := context.Scan.CurrentDirectory
	if configFile := context.Program.Options.ConfigFilePath; configFile != "" {
		projectRoot = tspath.GetDirectoryPath(configFile)
	}
	return coreproject.RepositoryRelativePath(context.FS(), context.File.FileName(), projectRoot, cache)
}

// A provider token that is secret material (not an identifier such as a Twilio key SID) is confirmed by its format,
// and a key block only when its body is a whole key and its binding
// does not call it a placeholder (forms and docs show truncated blocks under names like `keyPlaceholder`). Neither is
// confirmed in an example, demo, sample, test or fixture path. nil is the TS undefined.
func knownCredentialConfidence(literal *ast.Node, text string, hasPrivateKey bool, context *model.SecurityRuleContext, hasProviderSecret func() bool) *rule.Object {
	if coreproject.IsSampleCredentialPath(credentialPath(context)) {
		return nil
	}
	if !hasPrivateKey {
		if !hasProviderSecret() {
			return nil
		}
		return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", exposuremass.ProviderTokenEvidence)
	}
	if !coreproject.HasCompletePrivateKey(text) || slices.ContainsFunc(targetNames(literal), coreproject.IsPlaceholderBindingName) {
		return nil
	}
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", exposuremass.CompletePrivateKeyEvidence)
}

// environmentName: ok is false for the TS undefined.
func environmentName(expression *ast.Node) (string, bool) {
	node := ast.SkipOuterExpressions(expression, ast.OEKAll)
	key := ""
	hasKey := false
	var object *ast.Node
	if ast.IsPropertyAccessExpression(node) {
		key, hasKey = node.Name().Text(), true
		object = node.Expression()
	} else if ast.IsElementAccessExpression(node) {
		object = node.Expression()
		if argument := node.AsElementAccessExpression().ArgumentExpression; argument != nil && ast.IsStringLiteralLike(argument) {
			key, hasKey = argument.Text(), true
		}
	}
	if object != nil && textOf(object) == "process.env" {
		return key, hasKey
	}
	return "", false
}

// The names a literal is stored under: through `process.env.X || 'literal'` fallbacks, then its
// declaration.
func targetNames(literal *ast.Node) []string {
	var names []string
	appendName := func(name string, ok bool) {
		if ok && name != "" {
			names = append(names, name)
		}
	}
	current := literal
	for {
		parent := tsx.Parent(current)
		if ast.IsParenthesizedExpression(parent) || ast.IsAsExpression(parent) || ast.IsSatisfiesExpression(parent) {
			current = parent
		} else if ast.IsBinaryExpression(parent) &&
			tsx.Unreparse(parent.AsBinaryExpression().Right) == current &&
			(parent.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken ||
				parent.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken) {
			appendName(environmentName(parent.AsBinaryExpression().Left))
			current = parent
		} else {
			break
		}
	}
	parent := tsx.Parent(current)
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == current && ast.IsIdentifier(parent.Name()) {
		names = append(names, parent.Name().Text())
	} else if ast.IsPropertyAssignment(parent) || ast.IsPropertyDeclaration(parent) {
		appendName(secexposure.PropertyKeyName(parent.Name()))
	} else if ast.IsParameterDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == current && ast.IsIdentifier(parent.Name()) {
		names = append(names, parent.Name().Text())
	} else if ast.IsBinaryExpression(parent) &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		tsx.Unreparse(parent.AsBinaryExpression().Right) == current {
		appendName(secexposure.LastSegment(parent.AsBinaryExpression().Left))
	}
	return names
}

func isProcessEnvAccess(node *ast.Node) bool {
	return (ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) &&
		ast.IsPropertyAccessExpression(node.Expression()) &&
		ast.IsIdentifier(node.Expression().Expression()) &&
		node.Expression().Expression().Text() == "process" &&
		node.Expression().Name().Text() == "env"
}

// The left operand must itself yield the env value; `'Bearer ' + process.env.X` is always truthy.
func suppliesEnvValue(node *ast.Node) bool {
	if ast.IsParenthesizedExpression(node) || ast.IsNonNullExpression(node) {
		return suppliesEnvValue(tsx.Unreparse(node.Expression()))
	}
	// `x || 'configured'` is always truthy, so a fallback after it never runs.
	if ast.IsBinaryExpression(node) {
		binary := node.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindBarBarToken && ast.IsStringLiteralLike(binary.Right) && binary.Right.Text() != "" {
			return false
		}
		if binary.OperatorToken.Kind == ast.KindBarBarToken || binary.OperatorToken.Kind == ast.KindQuestionQuestionToken {
			return suppliesEnvValue(binary.Left) || suppliesEnvValue(binary.Right)
		}
	}
	if ast.IsCallExpression(node) {
		return suppliesEnvValue(node.Expression())
	}
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		return isProcessEnvAccess(node) || suppliesEnvValue(node.Expression())
	}
	return false
}

func isEnvFallback(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsBinaryExpression(current) {
			binary := current.AsBinaryExpression()
			if binary.OperatorToken.Kind == ast.KindBarBarToken || binary.OperatorToken.Kind == ast.KindQuestionQuestionToken {
				return node.Pos() >= binary.Right.Pos() && node.End() <= binary.Right.End() && suppliesEnvValue(binary.Left)
			}
		}
		if ast.IsStatement(current) || ast.IsFunctionLike(current) {
			break
		}
	}
	return false
}

func isEnvValidationSnippet(literal *ast.Node, context *model.SecurityRuleContext) bool {
	if literal.Text() != "Env.schema.secret()" {
		return false
	}
	field := tsx.Parent(literal)
	if !ast.IsPropertyAssignment(field) || !ast.IsObjectLiteralExpression(tsx.Parent(field)) {
		return false
	}
	object := tsx.Parent(field)
	selection := tsx.Parent(object)
	if !ast.IsElementAccessExpression(selection) || tsx.Unreparse(selection.Expression()) != object {
		return false
	}
	variable := tsx.Parent(selection)
	if !ast.IsVariableDeclaration(variable) || !ast.IsIdentifier(variable.Name()) {
		return false
	}
	declarations := tsx.Parent(variable)
	if !ast.IsVariableDeclarationList(declarations) || declarations.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	declaration := tsx.Parent(declarations)
	if !ast.IsVariableStatement(declaration) || !ast.IsBlock(tsx.Parent(declaration)) {
		return false
	}
	block := tsx.Parent(declaration)
	statements := tsx.Statements(block)
	var next *ast.Node
	if position := slices.Index(statements, declaration); position+1 < len(statements) {
		next = statements[position+1]
	}
	if next == nil || !ast.IsExpressionStatement(next) || !ast.IsAwaitExpression(next.Expression()) {
		return false
	}
	call := next.Expression().Expression()
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	receiver, name := call.Expression().Expression(), call.Expression().Name()
	if name.Text() != "defineEnvValidations" || !ast.IsIdentifier(receiver) {
		return false
	}
	var binding *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(receiver); symbol != nil {
		binding = symbol.ValueDeclaration
	}
	if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	var factory *ast.Node
	if initializer := binding.Initializer(); initializer != nil && ast.IsAwaitExpression(initializer) {
		factory = initializer.Expression()
	}
	if factory == nil || !ast.IsCallExpression(factory) || !ast.IsPropertyAccessExpression(factory.Expression()) {
		return false
	}
	if factory.Expression().Expression().Kind != ast.KindThisKeyword ||
		factory.Expression().Name().Text() != "createCodemods" {
		return false
	}
	callArguments := tsx.Arguments(call)
	if len(callArguments) == 0 {
		return false
	}
	options := callArguments[0]
	if !ast.IsObjectLiteralExpression(options) || len(options.Properties()) != 1 {
		return false
	}
	variables := options.Properties()[0]
	if !ast.IsPropertyAssignment(variables) {
		return false
	}
	if variablesName, ok := secexposure.PropertyKeyName(variables.Name()); !ok || variablesName != "variables" {
		return false
	}
	if !ast.IsObjectLiteralExpression(variables.Initializer()) || len(variables.Initializer().Properties()) != 1 {
		return false
	}
	configured := variables.Initializer().Properties()[0]
	validation := context.Checker.GetSymbolAtLocation(variable.Name())
	if validation == nil ||
		!ast.IsPropertyAssignment(configured) ||
		!ast.IsIdentifier(configured.Initializer()) ||
		context.Checker.GetSymbolAtLocation(configured.Initializer()) != validation {
		return false
	}
	selectedValue := configured.Initializer()
	declarationName := variable.Name()
	var usedElsewhere func(node *ast.Node) bool
	usedElsewhere = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) &&
			node != declarationName &&
			node != selectedValue &&
			node.Text() == selectedValue.Text() &&
			sharedmisc.SymbolOf(node, context.Checker) == validation {
			return true
		}
		return tsx.ForEachChildUntil(node, usedElsewhere)
	}
	return !usedElsewhere(block)
}

func checkNamedSecret(literal *ast.Node, context *model.SecurityRuleContext) {
	value := literal.Text()
	if jskit.Length(value) < shortestNamedSecret || whitespace.Test(value) {
		return
	}
	nameIndex := slices.IndexFunc(targetNames(literal), hasSecretName)
	if nameIndex < 0 {
		return
	}
	name := targetNames(literal)[nameIndex]
	if isEnvironmentVariableName(value) || isUrlOrPath(value) {
		return
	}
	if hasStrongPlaceholder(value) || selfLabelledPlaceholder.Test(value) {
		return
	}
	deployableFallback := runtimeConfigFile.Test(context.File.FileName()) || isEnvFallback(literal)
	// `'session_secret_key_here'` was never filled in, so every deployment shares this known value.
	if deployableFallback && isFillInPhrase(value) {
		context.Report(literal, "hardcoded-secret", message, "", nil)
		return
	}
	if isIdentifierLike(value) || publicKeyShape.Test(value) {
		return
	}
	if !deployableFallback && isPlaceholder(value, name) {
		return
	}
	if characterClasses(value) < 2 {
		return
	}
	if isRepeatedCharacters(value) {
		return
	}
	if isEnvValidationSnippet(literal, context) {
		context.Report(
			literal,
			"hardcoded-secret",
			"This string is passed to an environment schema generator.",
			"Matches an environment-schema code generation pattern.",
			nil,
		)
		return
	}
	strong := characterClasses(value) >= highEntropyClasses && coreproject.ShannonEntropy(value) >= highEntropyBits
	if strong {
		context.Report(literal, "hardcoded-secret", message, "", nil)
		return
	}
	context.Report(literal, "hardcoded-secret", message, lowEntropyReason, nil)
}

func decodedUrlPart(part string) string {
	if decoded, ok := jskit.DecodeURIComponent(part); ok {
		return decoded
	}
	// Malformed escapes: judge the text as written.
	return part
}

// Only passwords that look generated are reported; `postgres:postgres@localhost` style defaults
// and placeholders stay quiet. The literal is a StringLiteralLike or TemplateHead.
func checkUrlPassword(literal *ast.Node, context *model.SecurityRuleContext, pattern *jsre.Regexp) {
	text, defined := literalText(literal)
	if !defined {
		return
	}
	match := pattern.Exec(text)
	if match == nil {
		return
	}
	written, _ := match.Group(1)
	if written == "" {
		return
	}
	password := decodedUrlPart(written)
	if jskit.Length(password) < shortestUrlPassword || isEnvironmentVariableName(password) {
		return
	}
	if templatePlaceholder.Test(password) {
		return
	}
	if isPlaceholder(password, "") || selfLabelledPlaceholder.Test(password) || isRepeatedCharacters(password) {
		return
	}
	if characterClasses(password) < highEntropyClasses || coreproject.ShannonEntropy(password) < highEntropyBits {
		return
	}
	context.Report(literal, "hardcoded-secret", message, "", nil)
}

func isSampleName(name string, ok bool) bool {
	return ok && slices.ContainsFunc(secexposure.NameWords(name), func(word string) bool { return sampleNameWords[word] })
}

func isSampleObjectLiteral(node *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsObjectLiteralExpression(node) {
		return false
	}
	cache := sampleObjectLiterals.InFile(context.Context, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	if cached, known := cache[node]; known {
		return cached
	}
	isSample := slices.ContainsFunc(node.Properties(), func(property *ast.Node) bool {
		return ast.IsPropertyAssignment(property) &&
			ast.IsStringLiteralLike(property.Initializer()) &&
			samplePersonaValues.Test(jskit.Trim(property.Initializer().Text()))
	})
	cache[node] = isSample
	return isSample
}

// API documentation samples (`@ApiBody({ example: { password: 'Pass123!' } })`,
// `REGISTRATION_EXAMPLE = {...}`, or template previews with placeholder personas like 'John Doe')
// are not credentials.
func isDocumentationSample(literal *ast.Node, context *model.SecurityRuleContext) bool {
	isSampleFile := sampleFiles.InFile(context.Context, func() bool {
		segments := pathSegmentSeparator.Split(context.File.FileName())
		return sampleFileName.Test(segments[len(segments)-1])
	})
	if isSampleFile {
		return true
	}
	return tsx.FindAncestor(literal, func(node *ast.Node) bool {
		if isSampleObjectLiteral(node, context) {
			return true
		}
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) {
			return isSampleName(node.Name().Text(), true)
		}
		if ast.IsPropertyAssignment(node) || ast.IsPropertyDeclaration(node) {
			return isSampleName(secexposure.PropertyKeyName(node.Name()))
		}
		return false
	}) != nil
}

// CheckStringLiteral is checkStringLiteral of secrets.ts. The literal is a StringLiteralLike.
func CheckStringLiteral(literal *ast.Node, context *model.SecurityRuleContext) {
	if _, defined := literalText(literal); !defined {
		return
	}
	checkKnownCredential(literal, context)
	if context.FileContext.IsTestSource || context.File.IsDeclarationFile {
		return
	}
	if isDocumentationSample(literal, context) {
		return
	}
	checkNamedSecret(literal, context)
	checkUrlPassword(literal, context, urlPassword)
}

// CheckTemplateText is checkTemplateText of secrets.ts. The template is a TemplateLiteralLikeNode.
func CheckTemplateText(template *ast.Node, context *model.SecurityRuleContext) {
	checkKnownCredential(template, context)
	if !ast.IsTemplateHead(template) || context.FileContext.IsTestSource || context.File.IsDeclarationFile {
		return
	}
	if !isDocumentationSample(template, context) {
		checkUrlPassword(template, context, templateHeadUrlPassword)
	}
}

// The literal behind a signing-key argument, through `process.env.X || 'literal'` and a same-file
// const; nil is the TS undefined.
func keyLiteral(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	node := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsBinaryExpression(node) &&
		(node.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken ||
			node.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken) {
		return keyLiteral(node.AsBinaryExpression().Right, typeChecker)
	}
	resolved := secexposure.ResolveConstant(node, typeChecker, 0)
	if ast.IsStringLiteralLike(resolved) {
		return resolved
	}
	return nil
}

// `createHmac('sha256', 'label').update(id).digest('hex').slice(0, 8)` derives a short
// deterministic resource-name suffix rather than a cryptographic authentication tag.
func isTruncatedHmacSuffix(call *ast.Node) bool {
	current := call
	for {
		access := tsx.Parent(current)
		var nextCall *ast.Node
		if access != nil {
			nextCall = tsx.Parent(access)
		}
		if access == nil || !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != current ||
			nextCall == nil || !ast.IsCallExpression(nextCall) {
			break
		}
		if tsx.Unreparse(nextCall.Expression()) != access {
			break
		}
		nextArguments := tsx.Arguments(nextCall)
		if (access.Name().Text() == "slice" || access.Name().Text() == "substring") &&
			len(nextArguments) == 2 &&
			ast.IsNumericLiteral(nextArguments[0]) &&
			ast.IsNumericLiteral(nextArguments[1]) {
			start, startOk := jskit.ToNumber(nextArguments[0].Text())
			end, endOk := jskit.ToNumber(nextArguments[1].Text())
			if startOk && endOk && start == 0 && end <= 16 {
				return true
			}
		}
		current = nextCall
	}
	return false
}

func reportSigningKey(keyExpression *ast.Node, context *model.SecurityRuleContext, contextualReason string) {
	literal := keyLiteral(keyExpression, context.Checker)
	if literal == nil || jskit.Length(literal.Text()) < shortestSigningKey || hasStrongPlaceholder(literal.Text()) {
		return
	}
	if isEnvironmentVariableName(literal.Text()) || publicKeyShape.Test(literal.Text()) {
		return
	}
	context.Report(literal, "hardcoded-secret", message, contextualReason, nil)
}

// impactRank is impactRank of lib/shared/reporting/impact-levels.ts, which stays in Node: -1 for a level it does not
// list.
func impactRank(level string) int {
	return slices.Index([]string{"low", "medium", "high", "critical"}, level)
}

// Suppress the generic finding only when the more specific JWT rule will survive reporting filters.
func jwtRuleEnabled(context *model.SecurityRuleContext) bool {
	policy := context.Scan.Policy
	impact, _ := coreproject.ImpactByRule().Get(jwtWeakSecretRule)
	return policy.IsRuleEnabled(jwtWeakSecretRule, context.File.FileName()) &&
		!slices.Contains(policy.Strings("ignoredRules"), jwtWeakSecretRule) &&
		impactRank(string(impact)) >= impactRank(policy.String("minImpact"))
}

// CheckSigningKey is checkSigningKey of secrets.ts. The call is a CallExpression.
func CheckSigningKey(call *ast.Node, context *model.SecurityRuleContext) {
	if context.FileContext.IsTestSource || context.File.IsDeclarationFile {
		return
	}
	if !secexposure.FileMentions(context.File, []string{"jsonwebtoken", "crypto", "express-session"}) {
		return
	}
	info := secexposure.LibraryInfo(call, context)
	if info == nil || info.Module == nil || *info.Module == "" {
		return
	}
	callArguments := tsx.Arguments(call)
	if *info.Module == "express-session" {
		if len(callArguments) == 0 {
			return
		}
		options := ast.SkipOuterExpressions(callArguments[0], ast.OEKAll)
		if !ast.IsObjectLiteralExpression(options) {
			return
		}
		properties := options.Properties()
		property := (*ast.Node)(nil)
		for position := len(properties) - 1; position >= 0; position-- {
			member := properties[position]
			if !ast.IsPropertyAssignment(member) && !ast.IsShorthandPropertyAssignment(member) {
				continue
			}
			if key, ok := secexposure.PropertyKeyName(member.Name()); ok && key == "secret" {
				property = member
				break
			}
		}
		if property == nil {
			return
		}
		keyExpression := property.Name()
		if ast.IsPropertyAssignment(property) {
			keyExpression = property.Initializer()
		}
		value := secexposure.ResolveConstant(keyExpression, context.Checker, 0)
		if ast.IsArrayLiteralExpression(value) {
			for _, element := range value.Elements() {
				reportSigningKey(element, context, "")
			}
		} else {
			reportSigningKey(value, context, "")
		}
		return
	}
	name, _ := secexposure.LibraryFunction(call, context, signingKeyModules)
	if *info.Module == "jsonwebtoken" && jwtRuleEnabled(context) && ReportsWeakJwtSecret(call, context) {
		return
	}
	if name != "" && signingKeyCalls[*info.Module][name] && len(callArguments) > 1 {
		reason := ""
		if name == "createHmac" && isTruncatedHmacSuffix(call) {
			reason = "The HMAC output is truncated to a short suffix, suggesting a deterministic label rather than a secret MAC."
		}
		reportSigningKey(callArguments[1], context, reason)
	}
}
