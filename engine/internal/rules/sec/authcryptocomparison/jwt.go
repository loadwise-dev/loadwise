// jsonwebtoken, @nestjs/jwt, jwt-decode, jose, fast-jwt and passport-jwt misuse: unverified payloads,
// unpinned algorithms, `none`, no expiry.
package authcryptocomparison

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var signLibraries = []string{"jsonwebtoken", nestJwt}
var jwtLibraries = append(slices.Clone(signLibraries), "jwt-decode", requestforgeryupload.Jose, requestforgeryupload.FastJwt)
var jwtOptionLibraries = append(slices.Clone(jwtLibraries), "passport-jwt")
var signNames = map[string]bool{"sign": true, "signAsync": true}
var nestVerifyNames = map[string]bool{"verify": true, "verifyAsync": true}

// `expiresAt` is a custom claim the project's own verification reads, as in `{ id, expiresAt:
// addHours(now, 24) }`.
var expiryClaims = []string{"exp", "expiresAt"}

// jose and fast-jwt verification enforces only the standard claim.
var standardExpiryClaims = []string{"exp"}
var authFunctionName = jsre.MustCompile(`auth|guard|authenticate|authorize`, "i")
var authMethodNames = map[string]bool{"canActivate": true, "validate": true}
var requestUserTarget = jsre.MustCompile(`^(?:req|request|ctx\.state|context\.state)\.user$`, "")
var databaseMethodNames = map[string]bool{
	"find":          true,
	"findOne":       true,
	"findFirst":     true,
	"findUnique":    true,
	"findMany":      true,
	"findOneBy":     true,
	"findBy":        true,
	"findById":      true,
	"findByPk":      true,
	"findOneOrFail": true,
	"where":         true,
	"andWhere":      true,
	"update":        true,
	"updateMany":    true,
	"delete":        true,
	"deleteMany":    true,
	"count":         true,
	"exists":        true,
}

// Claims that are read for housekeeping, not for an access decision.
var harmlessClaims = map[string]bool{"exp": true, "iat": true, "nbf": true, "header": true}

const noneAlgorithm = "none"

var asymmetricKeyName = jsre.MustCompile(`public|pem|cert|jwk`, "i")
var whitespaceRun = jsre.MustCompile(`\s+`, "g")
var expressMiddlewareRequest = jsre.MustCompile(`^(?:req|request)$`, "")

const messageDecode = "`decode` does not check the signature, so anyone can forge this payload. Use `verify` with the expected algorithms before trusting any claim."
const messageVerify = "This `jwt.verify` call does not pin `algorithms`, so the token header chooses how it is checked. Pass the algorithms you sign with, for example `{ algorithms: ['RS256'] }`."
const messageNestVerify = "This `JwtService` verify call does not pin `algorithms`, and its JwtModule registration sets no `verifyOptions.algorithms`, so the token header chooses how it is checked. Pass the algorithms you sign with, for example `{ algorithms: ['RS256'] }`."
const messageStrategyVerify = "This passport-jwt strategy does not pin `algorithms`, so the token header chooses how it is checked. Add the algorithms you sign with, for example `algorithms: ['RS256']`."
const messageNone = "The `none` algorithm accepts unsigned tokens. Remove it and list only the algorithms you sign with."
const messageUnsecured = "`UnsecuredJWT` reads and writes tokens with the `none` algorithm, which carry no signature. Use `SignJWT` and `jwtVerify` with a key."
const messageExpiry = "This token is signed without an expiry, so a leaked token works forever. Set `expiresIn` (or an `exp` claim) and rotate with refresh tokens."
const messageJoseExpiry = "This token is signed without an expiry, so a leaked token works forever. Add `.setExpirationTime(...)` to the `SignJWT` chain (or an `exp` claim) and rotate with refresh tokens."

const sharedSecretReason = "The key is a shared secret, so an unpinned algorithm is less exploitable here."
const opaquePayloadReason = "The token payload is not an object literal, so an `exp` claim may be set elsewhere."

// withoutWhitespace is `text.replaceAll(/\s+/g, ”)`.
func withoutWhitespace(text string) string {
	return whitespaceRun.Replace(text, func(match *jsre.Match) string { return "" })
}

func isDecodeCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	if requestforgeryupload.FastJwtFactoryCall(calleeOf(call), "createDecoder", context) != nil {
		return true
	}
	info := secexposure.LibraryInfo(call, context)
	if info == nil || stringValue(info.Module) == "" {
		return false
	}
	hasMethod := stringValue(info.Method) != ""
	if *info.Module == "jwt-decode" {
		return !hasMethod
	}
	if *info.Module == requestforgeryupload.Jose {
		return stringValue(info.Exported) == "decodeJwt" && !hasMethod
	}
	if *info.Module != "jsonwebtoken" && *info.Module != "@nestjs/jwt" {
		return false
	}
	name := info.Method
	if name == nil {
		name = info.Exported
	}
	return name != nil && *name == "decode"
}

func isExpressMiddlewareShape(fn *ast.Node) bool {
	parameters := tsx.Parameters(fn)
	names := make([]string, len(parameters))
	for index, parameter := range parameters {
		names[index] = coreText(parameter.Name())
	}
	return len(names) == 3 && expressMiddlewareRequest.Test(names[0]) && strings.HasPrefix(names[1], "res") && names[2] == "next"
}

func isAuthFunction(fn *ast.Node) bool {
	name, _ := secexposure.FunctionName(fn)
	if name != "" && (authMethodNames[name] || authFunctionName.Test(name)) {
		return true
	}
	return isExpressMiddlewareShape(fn)
}

func insideAuthFunction(node *ast.Node) bool {
	for fn := coresyntaxast.EnclosingFunction(node); fn != nil; fn = coresyntaxast.EnclosingFunction(fn) {
		if isAuthFunction(fn) {
			return true
		}
	}
	return false
}

// valueSite is where the decoded value goes: a variable it is bound to, a property it is assigned to, or a claim
// read at once.
type valueSite struct {
	variable   *ast.Node
	assignedTo string
	claim      *ast.Node
}

// isValueWrapper is `isParenthesizedExpression || isAsExpression || isNonNullExpression || isAwaitExpression`.
func isValueWrapper(node *ast.Node) bool {
	return node != nil && (ast.IsParenthesizedExpression(node) || ast.IsAsExpression(node) || ast.IsNonNullExpression(node) || ast.IsAwaitExpression(node))
}

func valueSiteOf(call *ast.Node) valueSite {
	current := call
	for isValueWrapper(tsx.Parent(current)) {
		current = tsx.Parent(current)
	}
	parent := tsx.Parent(current)
	if parent != nil && ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == current {
		if ast.IsIdentifier(parent.Name()) {
			return valueSite{variable: parent.Name()}
		}
		return valueSite{}
	}
	if parent != nil && ast.IsBinaryExpression(parent) &&
		tsx.Unreparse(parent.AsBinaryExpression().Right) == current &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return valueSite{assignedTo: withoutWhitespace(coreText(parent.AsBinaryExpression().Left))}
	}
	if parent != nil && ast.IsPropertyAccessExpression(parent) && receiverOf(parent) == current {
		return valueSite{claim: parent}
	}
	return valueSite{}
}

func isInsideFunctionBetween(node *ast.Node, boundary *ast.Node) bool {
	for current := tsx.Parent(node); current != nil && current != boundary; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) {
			return true
		}
	}
	return false
}

func isDatabaseFilterUse(reference *ast.Node) bool {
	call := tsx.FindAncestor(reference, func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && databaseMethodNames[calleeNameOrEmpty(node)]
	})
	if call == nil || !slices.ContainsFunc(callArguments(call), func(argument *ast.Node) bool { return isWithin(reference, argument) }) {
		return false
	}
	return !isInsideFunctionBetween(reference, call)
}

// calleeNameOrEmpty is `calleeName(call) ?? ”`.
func calleeNameOrEmpty(call *ast.Node) string {
	name, _ := coresyntaxast.CalleeName(call, nil)
	return name
}

func isAssignedToRequestUser(reference *ast.Node) bool {
	assignment := tsx.FindAncestor(reference, ast.IsBinaryExpression)
	return assignment != nil &&
		assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		requestUserTarget.Test(withoutWhitespace(coreText(assignment.AsBinaryExpression().Left))) &&
		isWithin(reference, assignment.AsBinaryExpression().Right)
}

// `if (decoded && decoded.exp)`: the value is tested, not trusted.
func isTruthinessCheck(reference *ast.Node) bool {
	parent := tsx.Parent(reference)
	if ast.IsPrefixUnaryExpression(parent) {
		return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	}
	if ast.IsIfStatement(parent) {
		return tsx.Unreparse(parent.AsIfStatement().Expression) == reference
	}
	if ast.IsConditionalExpression(parent) {
		return tsx.Unreparse(parent.AsConditionalExpression().Condition) == reference
	}
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	binary := parent.AsBinaryExpression()
	return tsx.Unreparse(binary.Left) == reference &&
		(binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken || binary.OperatorToken.Kind == ast.KindBarBarToken)
}

// isHousekeepingParent is the climb of isHousekeepingRead.
func isHousekeepingParent(node *ast.Node) bool {
	return ast.IsParenthesizedExpression(node) ||
		ast.IsBinaryExpression(node) ||
		ast.IsPrefixUnaryExpression(node) ||
		ast.IsConditionalExpression(node) ||
		ast.IsAsExpression(node) ||
		ast.IsNonNullExpression(node)
}

// An auth function that returns or branches on `decoded.exp > now` accepts any unsigned token with a
// future expiry, so there the expiry is the access decision rather than housekeeping, unless the function
// also verifies the token.
func isHousekeepingRead(claim *ast.Node, isVerified func() bool) bool {
	if !harmlessClaims[claim.Name().Text()] {
		return false
	}
	current := claim
	if claim.Name().Text() == "header" {
		for ast.IsPropertyAccessExpression(tsx.Parent(current)) && receiverOf(tsx.Parent(current)) == current {
			current = tsx.Parent(current)
		}
	}
	for isHousekeepingParent(tsx.Parent(current)) {
		current = tsx.Parent(current)
	}
	parent := tsx.Parent(current)
	decides := ast.IsReturnStatement(parent) || ast.IsArrowFunction(parent) || ast.IsIfStatement(parent)
	return !decides || !insideAuthFunction(claim) || isVerified()
}

// payloadUse is the result of completePayloadUse: "claim", "checked" or "" for undefined.
type payloadUse string

const (
	payloadUseClaim   payloadUse = "claim"
	payloadUseChecked payloadUse = "checked"
)

// `decode(token, { complete: true })` nests the claims under `payload`: `decoded.payload.exp` reads a
// housekeeping claim, and `!decoded.payload` only tests that the claims are there.
func completePayloadUse(reference *ast.Node, isVerified func(claim *ast.Node) bool) payloadUse {
	parent := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(parent) || receiverOf(parent) != reference || parent.Name().Text() != "payload" {
		return ""
	}
	outer := tsx.Parent(parent)
	if ast.IsPropertyAccessExpression(outer) &&
		receiverOf(outer) == parent &&
		isHousekeepingRead(outer, func() bool { return isVerified(outer) }) {
		return payloadUseClaim
	}
	if isTruthinessCheck(parent) {
		return payloadUseChecked
	}
	return ""
}

// decodeUsage is the classification of classifyDecode: "harmless" when only housekeeping claims are read, "trusted"
// when the value reaches an access decision.
type decodeUsage string

const (
	decodeUsageHarmless decodeUsage = "harmless"
	decodeUsageTrusted  decodeUsage = "trusted"
	decodeUsageOther    decodeUsage = "other"
)

func classifyDecode(call *ast.Node, scope *ast.Node, context *model.SecurityRuleContext, serverHandler bool) decodeUsage {
	site := valueSiteOf(call)
	tokenText := context.NodeText(astkit.Argument(call, 0))
	// jwt-decode or jose `decodeJwt` in client code holds no key to verify with, so an expiry check there
	// is a convenience, not an access decision.
	decodeModule := ""
	if info := secexposure.LibraryInfo(call, context); info != nil {
		decodeModule = stringValue(info.Module)
	}
	isClientJwtDecode := !serverHandler &&
		(decodeModule == "jwt-decode" || decodeModule == requestforgeryupload.Jose) &&
		isClientSideFile(context.File, context.Checker)
	isVerified := func(claim *ast.Node) bool {
		return isVerifiedForClaim(claim, scope, tokenText, isClientJwtDecode, context)
	}
	if siteClaim := site.claim; siteClaim != nil {
		if isHousekeepingRead(siteClaim, func() bool { return isVerified(siteClaim) }) {
			return decodeUsageHarmless
		}
		return decodeUsageOther
	}
	if site.assignedTo != "" {
		if requestUserTarget.Test(site.assignedTo) {
			return decodeUsageTrusted
		}
		return decodeUsageOther
	}
	if site.variable == nil {
		return decodeUsageOther
	}
	wholeValueUsed := false
	trusted := false
	truthinessChecked := false
	claimRead := false
	for _, reference := range coresyntaxast.ReferencesOf(site.variable, scope, context.Checker) {
		parent := tsx.Parent(reference)
		if ast.IsPropertyAccessExpression(parent) &&
			receiverOf(parent) == reference &&
			isHousekeepingRead(parent, func() bool { return isVerified(parent) }) {
			claimRead = true
			continue
		}
		use := completePayloadUse(reference, isVerified)
		if use == payloadUseClaim {
			claimRead = true
			continue
		}
		if isTruthinessCheck(reference) || use == payloadUseChecked {
			truthinessChecked = true
			continue
		}
		wholeValueUsed = true
		if isAssignedToRequestUser(reference) || isDatabaseFilterUse(reference) {
			trusted = true
		}
	}
	if trusted {
		return decodeUsageTrusted
	}
	// `if (decoded)` on its own is the access decision; next to an `exp` read it is a guard around
	// that read.
	if wholeValueUsed || (truthinessChecked && !claimRead) {
		return decodeUsageOther
	}
	return decodeUsageHarmless
}

func isServerHandler(call *ast.Node, context *model.SecurityRuleContext) bool {
	if requestforgeryupload.HasUseServer(tsx.Statements(context.File.AsNode())) {
		return true
	}
	return tsx.FindAncestor(call, func(node *ast.Node) bool {
		if !ast.IsFunctionLike(node) || node.Body() == nil {
			return false
		}
		name, _ := secexposure.FunctionName(node)
		body := tsx.Unreparse(node.Body())
		return name == "loader" || name == "action" || (ast.IsBlock(body) && requestforgeryupload.HasUseServer(tsx.Statements(body)))
	}) != nil
}

func CheckJwtDecode(call *ast.Node, context *model.SecurityRuleContext) {
	if len(callArguments(call)) == 0 || !secexposure.FileMentions(context.File, jwtLibraries) {
		return
	}
	if !isDecodeCall(call, context) {
		return
	}
	serverHandler := isServerHandler(call, context)
	fileName := context.File.FileName()
	if !serverHandler &&
		(strings.HasSuffix(fileName, ".jsx") || strings.HasSuffix(fileName, ".tsx")) &&
		isClientSideFile(context.File, context.Checker) {
		return
	}
	scope := coresyntaxast.EnclosingFunction(call)
	if scope == nil {
		scope = context.File.AsNode()
	}
	if isVerifiedInside(scope, context.NodeText(astkit.Argument(call, 0)), context.Start(call), context) {
		return
	}
	if isTokenSignedHere(astkit.Argument(call, 0), context) {
		return
	}
	usage := classifyDecode(call, scope, context, serverHandler)
	if usage == decodeUsageHarmless {
		return
	}
	if usage == decodeUsageTrusted || insideAuthFunction(call) {
		context.Report(call, "jwt-decode-for-auth", messageDecode, "", nil)
		return
	}
	context.Report(
		call,
		"jwt-decode-for-auth",
		messageDecode,
		"The decoded claims are not clearly used for an access decision here.",
		nil,
	)
}

// `const token = jwt.sign(...); jwt.decode(token)`: reading back a token this code just signed
// trusts nothing new.
func isTokenSignedHere(argument *ast.Node, context *model.SecurityRuleContext) bool {
	token := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if !ast.IsIdentifier(token) {
		return false
	}
	var declaration *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(token); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	var initializer *ast.Node
	if declaration.Initializer() != nil {
		initializer = ast.SkipOuterExpressions(tsx.Unreparse(declaration.Initializer()), ast.OEKAll)
	}
	if initializer != nil && ast.IsAwaitExpression(initializer) {
		initializer = ast.SkipOuterExpressions(tsx.Unreparse(initializer.Expression()), ast.OEKAll)
	}
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	info := secexposure.LibraryInfo(initializer, context)
	if info == nil || info.Module == nil {
		return false
	}
	name := info.Method
	if name == nil {
		name = info.Exported
	}
	return slices.Contains(signLibraries, *info.Module) && signNames[stringValue(name)]
}

const verifyOptionsInspectionLimit = 400

func isolatedVerifyOptions(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if !ast.IsIdentifier(expression) {
		return expression
	}
	var declaration *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(expression); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	list := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	statement := tsx.Parent(list)
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	scope := tsx.Parent(statement)
	if !ast.IsBlock(scope) && (scope != context.File.AsNode() || !ast.IsExternalModule(context.File)) {
		return nil
	}
	if statement.Modifiers() != nil &&
		slices.ContainsFunc(statement.Modifiers().Nodes, func(modifier *ast.Node) bool { return modifier.Kind == ast.KindExportKeyword }) {
		return nil
	}
	if expression.Pos() < declaration.End() || !isWithin(expression, scope) {
		return nil
	}

	// A const protects its binding. Another reference can still mutate or expose its object.
	// Check spelling as well as binding so a shorthand escape cannot hide behind its property symbol.
	binding := declaration.Name()
	name := expression.Text()
	budget := verifyOptionsInspectionLimit
	var uncertain func(node *ast.Node) bool
	uncertain = func(node *ast.Node) bool {
		budget--
		if budget < 0 {
			return true
		}
		if ast.IsIdentifier(node) && node != binding && node != expression && node.Text() == name {
			return true
		}
		return tsx.ForEachChildUntil(node, uncertain)
	}
	if !uncertain(scope) {
		return sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	}
	return nil
}

func keyLooksAsymmetric(keyNode *ast.Node, context *model.SecurityRuleContext) bool {
	key := ast.SkipOuterExpressions(keyNode, ast.OEKAll)
	if secexposure.IsFunctionExpressionLike(key) {
		return true
	}
	if ast.IsCallExpression(key) {
		return strings.HasSuffix(coreText(calleeOf(key)), "readFileSync")
	}
	if ast.IsIdentifier(key) {
		var declaration *ast.Node
		if symbol := context.Checker.GetSymbolAtLocation(key); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration != nil && ast.IsFunctionDeclaration(declaration) {
			return true
		}
		if declaration != nil && ast.IsParameterDeclaration(declaration) {
			if declaredType := tsx.DeclaredType(declaration); declaredType != nil && ast.IsFunctionTypeNode(declaredType) {
				return true
			}
		}
		if declaration != nil &&
			ast.IsVariableDeclaration(declaration) &&
			declaration.Initializer() != nil &&
			secexposure.IsFunctionExpressionLike(tsx.Unreparse(declaration.Initializer())) {
			return true
		}
	}
	return asymmetricKeyName.Test(coreText(key))
}

// A key that is certainly public or looked up per token. A file read alone may load an HMAC secret.
func isPublicVerificationKey(keyNode *ast.Node, context *model.SecurityRuleContext) bool {
	key := ast.SkipOuterExpressions(keyNode, ast.OEKAll)
	if ast.IsCallExpression(key) {
		return false
	}
	return keyLooksAsymmetric(key, context)
}

// `jwt.verify(token, key, cb)`: a function in the last position is the callback, not the options.
func isCallbackArgument(call *ast.Node, index int, typeChecker *checker.Checker) bool {
	argument := astkit.Argument(call, index)
	if argument == nil || index != len(callArguments(call))-1 {
		return false
	}
	value := sharedmisc.UnwrapExpression(argument)
	if secexposure.IsFunctionExpressionLike(value) {
		return true
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	return len(typeChecker.GetCallSignatures(typeChecker.GetTypeAtLocation(value))) > 0
}

// The options literal when it provably leaves `algorithms` unset: isolated from other writes, with no
// spread. Nil is undefined.
func unpinnedOptions(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	options := isolatedVerifyOptions(sharedmisc.UnwrapExpression(argument), context)
	if options == nil || !ast.IsObjectLiteralExpression(options) || secexposure.HasSpread(options) {
		return nil
	}
	// `isEffectivelySet(...) !== false`: set, or not known.
	if set, known := coresyntaxast.IsEffectivelySet(options, "algorithms", context.Checker); set || !known {
		return nil
	}
	return options
}

func CheckJwtVerify(call *ast.Node, context *model.SecurityRuleContext) {
	checkJsonwebtokenVerify(call, context)
	checkNestJwtVerify(call, context)
	CheckJwtStrategy(call, context)
}

// `jwtService.verify(token, options)` merges `options` over the module's `verifyOptions`, so it is
// unpinned only when the registration of its module is known to set no `algorithms` either.
func checkNestJwtVerify(call *ast.Node, context *model.SecurityRuleContext) {
	if len(callArguments(call)) == 0 || !secexposure.FileMentions(context.File, []string{nestJwt}) {
		return
	}
	info := secexposure.LibraryInfo(call, context)
	if info == nil || stringValue(info.Module) != nestJwt || stringValue(info.Exported) != "JwtService" || !nestVerifyNames[stringValue(info.Method)] {
		return
	}
	argument := astkit.Argument(call, 1)
	var options *ast.Node
	if argument != nil {
		options = unpinnedOptions(argument, context)
	}
	if argument != nil && options == nil {
		return
	}
	moduleOptions := injectedModuleOptions(call, context)
	if moduleOptions == nil || moduleOptions.verifyAlgorithms == nil || *moduleOptions.verifyAlgorithms {
		return
	}
	hasPublicKey := (options != nil && secexposure.FindProperty(options, "publicKey") != nil) ||
		(moduleOptions.publicKey != nil && *moduleOptions.publicKey)
	reason := sharedSecretReason
	if hasPublicKey {
		reason = ""
	}
	context.Report(call, "jwt-verify-without-algorithms", messageNestVerify, reason, nil)
}

// passport-jwt hands its options to jsonwebtoken `verify`, `algorithms` included.
func CheckJwtStrategy(node *ast.Node, context *model.SecurityRuleContext) {
	argument := requestforgeryupload.PassportJwtOptions(node, context)
	var options *ast.Node
	if argument != nil {
		options = unpinnedOptions(argument, context)
	}
	if options == nil {
		return
	}
	// `secretOrKeyProvider` looks the key up per token, as JWKS clients do for public keys.
	key := propertyValue(options, "secretOrKey", context.Checker)
	reason := sharedSecretReason
	if key == nil || keyLooksAsymmetric(key, context) {
		reason = ""
	}
	context.Report(node, "jwt-verify-without-algorithms", messageStrategyVerify, reason, nil)
}

func checkJsonwebtokenVerify(call *ast.Node, context *model.SecurityRuleContext) {
	if len(callArguments(call)) < 2 || !secexposure.FileMentions(context.File, []string{"jsonwebtoken"}) {
		return
	}
	if name, _ := secexposure.LibraryFunction(call, context, []string{"jsonwebtoken"}); name != "verify" {
		return
	}
	argument := astkit.Argument(call, 2)
	if argument != nil && !isCallbackArgument(call, 2, context.Checker) && unpinnedOptions(argument, context) == nil {
		return
	}
	reason := sharedSecretReason
	key := astkit.Argument(call, 1)
	if keyLooksAsymmetric(key, context) {
		reason = ""
	}
	var details *rule.Object
	if reason == "" && isPublicVerificationKey(key, context) && declaresOldJsonwebtoken(context) {
		details = confirmed(evidence.UnpinnedPublicKey)
	}
	if algorithm, found := signingAlgorithm(call, context); found && algorithm != "" {
		if details == nil {
			details = rule.NewObject()
		}
		details.Set("signingAlgorithm", algorithm).Set("signingSourceHash", signingSourceHash(context))
	}
	context.Report(call, "jwt-verify-without-algorithms", messageVerify, reason, details)
}

func isNoneLiteral(node *ast.Node) bool {
	return ast.IsStringLiteralLike(node) && jskit.ToLowerCase(node.Text()) == noneAlgorithm
}

func CheckJwtNone(property *ast.Node, context *model.SecurityRuleContext) {
	if name, ok := secexposure.PropertyKeyName(property.Name()); !ok || name != "algorithms" || !secexposure.FileMentions(context.File, jwtOptionLibraries) {
		return
	}
	valueNode := property.Name()
	if ast.IsPropertyAssignment(property) {
		valueNode = tsx.Unreparse(property.Initializer())
	}
	value := secexposure.ResolveConstant(valueNode, context.Checker, 0)
	if !ast.IsArrayLiteralExpression(value) {
		return
	}
	if index := slices.IndexFunc(value.Elements(), isNoneLiteral); index >= 0 {
		context.Report(value.Elements()[index], "jwt-none-algorithm", messageNone, "", nil)
	}
}

func checkSigningAlgorithm(options *ast.Node, name string, context *model.SecurityRuleContext) {
	if options == nil {
		return
	}
	value := propertyValue(options, name, context.Checker)
	if value != nil && isNoneLiteral(secexposure.ResolveConstant(value, context.Checker, 0)) {
		context.Report(value, "jwt-none-algorithm", messageNone, "", nil)
	}
}

// jose `UnsecuredJWT` is the `none` algorithm under another name. Client code may build one for a
// local preview; on a server it issues or accepts unsigned tokens.
func CheckUnsecuredJwt(call *ast.Node, context *model.SecurityRuleContext) {
	if !requestforgeryupload.IsUnsecuredJwtDecode(call, context) && requestforgeryupload.JoseBuilderCall(call, "UnsecuredJWT", "encode", context) == nil {
		return
	}
	if !isServerHandler(call, context) && isClientSideFile(context.File, context.Checker) {
		return
	}
	context.Report(call, "jwt-none-algorithm", messageUnsecured, "", nil)
}

// The literal sets an expiry claim after its last spread, to a value that cannot be `undefined`.
func setsExpiryClaim(payload *ast.Node, typeChecker *checker.Checker, claims []string) bool {
	properties := payload.Properties()
	start := 0
	for index := len(properties) - 1; index >= 0; index-- {
		if ast.IsSpreadAssignment(properties[index]) {
			start = index + 1
			break
		}
	}
	return slices.ContainsFunc(properties[start:], func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return false
		}
		claimName, _ := secexposure.PropertyKeyName(property.Name())
		if !slices.Contains(claims, claimName) {
			return false
		}
		value := property.Name()
		if ast.IsPropertyAssignment(property) {
			value = tsx.Unreparse(property.Initializer())
		}
		branches := []*ast.Node{value}
		if ast.IsConditionalExpression(value) {
			conditional := value.AsConditionalExpression()
			branches = []*ast.Node{tsx.Unreparse(conditional.WhenTrue), tsx.Unreparse(conditional.WhenFalse)}
		}
		if slices.ContainsFunc(branches, func(branch *ast.Node) bool {
			text := coreText(ast.SkipOuterExpressions(branch, ast.OEKAll))
			return text == "undefined" || text == "null"
		}) {
			return false
		}
		valueType := typeChecker.GetTypeAtLocation(value)
		members := []*checker.Type{valueType}
		if valueType.IsUnion() && valueType.Types() != nil {
			members = valueType.Types()
		}
		return !slices.ContainsFunc(members, func(member *checker.Type) bool {
			return member.Flags()&(checker.TypeFlagsUndefined|checker.TypeFlagsVoid|checker.TypeFlagsNull) != 0
		})
	})
}

// `payload.exp = ...` set on the payload identifier earlier in the same function before signing.
func assignsExpiryBeforeCall(call *ast.Node, payloadArgument *ast.Node, typeChecker *checker.Checker, claims []string) bool {
	target := ast.SkipOuterExpressions(payloadArgument, ast.OEKAll)
	if !ast.IsIdentifier(target) {
		return false
	}
	sourceFile := ast.GetSourceFileOfNode(call)
	scope := coresyntaxast.EnclosingFunction(call)
	if scope == nil {
		scope = sourceFile.AsNode()
	}
	callStart := tsx.Start(sourceFile, call)
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(target, scope, typeChecker), func(reference *ast.Node) bool {
		if tsx.Start(sourceFile, reference) >= callStart {
			return false
		}
		access := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(access) || receiverOf(access) != reference {
			return false
		}
		if !slices.Contains(claims, access.Name().Text()) {
			return false
		}
		assignment := tsx.Parent(access)
		if !ast.IsBinaryExpression(assignment) ||
			tsx.Unreparse(assignment.AsBinaryExpression().Left) != access ||
			assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			return false
		}
		assigned := ast.SkipOuterExpressions(tsx.Unreparse(assignment.AsBinaryExpression().Right), ast.OEKAll)
		return !(ast.IsIdentifier(assigned) && assigned.Text() == "undefined")
	})
}

func CheckJwtSign(call *ast.Node, context *model.SecurityRuleContext) {
	if requestforgeryupload.JoseBuilderCall(call, "SignJWT", "setProtectedHeader", context) != nil {
		checkSigningAlgorithm(optionsArgument(call, 0, context).literal, "alg", context)
	}
	checkJsonwebtokenSign(call, context)
	checkJoseSign(call, context)
	checkFastJwtSigner(call, context)
}

// `new SignJWT(payload)....sign(key)` with no `setExpirationTime` link in the one chain.
func checkJoseSign(call *ast.Node, context *model.SecurityRuleContext) {
	chain := requestforgeryupload.JoseBuilderCall(call, "SignJWT", "sign", context)
	if chain == nil || slices.Contains(chain.Links, "setExpirationTime") {
		return
	}
	payloadArgument := astkit.Argument(chain.Construction, 0)
	if payloadArgument == nil {
		context.Report(call, "jwt-sign-without-expiry", messageJoseExpiry, "", nil)
		return
	}
	if assignsExpiryBeforeCall(call, payloadArgument, context.Checker, standardExpiryClaims) {
		return
	}
	payload := secexposure.ResolveConstant(payloadArgument, context.Checker, 0)
	if ast.IsObjectLiteralExpression(payload) && setsExpiryClaim(payload, context.Checker, standardExpiryClaims) {
		return
	}
	opaque := !ast.IsObjectLiteralExpression(payload) || secexposure.HasSpread(payload)
	reason := ""
	if opaque {
		reason = opaquePayloadReason
	}
	context.Report(call, "jwt-sign-without-expiry", messageJoseExpiry, reason, nil)
}

// The payload is an object literal that sets no expiry claim before the call.
func payloadLacksExpiry(call *ast.Node, context *model.SecurityRuleContext) bool {
	payloadArgument := astkit.Argument(call, 0)
	if payloadArgument == nil || assignsExpiryBeforeCall(call, payloadArgument, context.Checker, standardExpiryClaims) {
		return false
	}
	payload := secexposure.ResolveConstant(payloadArgument, context.Checker, 0)
	return ast.IsObjectLiteralExpression(payload) &&
		!secexposure.HasSpread(payload) &&
		!setsExpiryClaim(payload, context.Checker, standardExpiryClaims)
}

// The calls a fast-jwt signer makes: `createSigner(o)(payload)`, or every use of an unexported const it
// is bound to. Not ok when the signer escapes, since a payload elsewhere may carry `exp`.
func signerCalls(factory *ast.Node, context *model.SecurityRuleContext) ([]*ast.Node, bool) {
	parent := tsx.Parent(factory)
	if ast.IsCallExpression(parent) && calleeOf(parent) == factory {
		return []*ast.Node{parent}, true
	}
	if !ast.IsVariableDeclaration(parent) || tsx.Unreparse(parent.Initializer()) != factory || !ast.IsIdentifier(parent.Name()) {
		return nil, false
	}
	statement := tsx.Parent(tsx.Parent(parent))
	if tsx.Parent(parent).Flags&ast.NodeFlagsConst == 0 || !ast.IsVariableStatement(statement) {
		return nil, false
	}
	if statement.Modifiers() != nil &&
		slices.ContainsFunc(statement.Modifiers().Nodes, func(modifier *ast.Node) bool { return modifier.Kind == ast.KindExportKeyword }) {
		return nil, false
	}
	calls := []*ast.Node{}
	for _, reference := range coresyntaxast.ReferencesOf(parent.Name(), context.File.AsNode(), context.Checker) {
		use := tsx.Parent(reference)
		if !ast.IsCallExpression(use) || calleeOf(use) != reference {
			return nil, false
		}
		calls = append(calls, use)
	}
	return calls, true
}

// fast-jwt `createSigner` with no `expiresIn`, whose signer is only ever given payloads without `exp`.
func checkFastJwtSigner(call *ast.Node, context *model.SecurityRuleContext) {
	if !requestforgeryupload.IsFastJwtFactory(call, "createSigner", context) {
		return
	}
	options := optionsArgument(call, 0, context)
	checkSigningAlgorithm(options.literal, "algorithm", context)
	if options.opaque || (options.literal != nil && setsExpiryClaim(options.literal, context.Checker, []string{"expiresIn"})) {
		return
	}
	calls, ok := signerCalls(call, context)
	if !ok || len(calls) == 0 || slices.ContainsFunc(calls, func(signing *ast.Node) bool { return !payloadLacksExpiry(signing, context) }) {
		return
	}
	context.Report(call, "jwt-sign-without-expiry", messageExpiry, "", nil)
}

func checkJsonwebtokenSign(call *ast.Node, context *model.SecurityRuleContext) {
	if len(callArguments(call)) == 0 || !secexposure.FileMentions(context.File, signLibraries) {
		return
	}
	info := secexposure.LibraryInfo(call, context)
	var name *string
	if info != nil {
		name = info.Method
		if name == nil {
			name = info.Exported
		}
	}
	nestService := info != nil && stringValue(info.Module) == nestJwt && stringValue(info.Exported) == "JwtService" && name != nil && signNames[*name]
	if !nestService && !(info != nil && stringValue(info.Module) == "jsonwebtoken" && name != nil && *name == "sign" && len(callArguments(call)) >= 2) {
		return
	}
	optionsIndex := 2
	if nestService {
		optionsIndex = 1
	}
	options := optionsArgument(call, optionsIndex, context)
	checkSigningAlgorithm(options.literal, "algorithm", context)
	if options.opaque || (options.literal != nil && setsExpiryClaim(options.literal, context.Checker, []string{"expiresIn"})) {
		return
	}
	// moduleExpiry is `boolean | undefined`: false for a call that is not on a Nest service.
	moduleExpiry := boolPointer(false)
	if nestService {
		moduleExpiry = nil
		if moduleOptions := injectedModuleOptions(call, context); moduleOptions != nil {
			moduleExpiry = moduleOptions.expiry
		}
	}
	if moduleExpiry != nil && *moduleExpiry {
		return
	}
	if assignsExpiryBeforeCall(call, astkit.Argument(call, 0), context.Checker, expiryClaims) {
		return
	}
	payload := secexposure.ResolveConstant(astkit.Argument(call, 0), context.Checker, 0)
	if ast.IsStringLiteralLike(payload) || ast.IsTemplateExpression(payload) {
		return
	}
	if ast.IsObjectLiteralExpression(payload) && setsExpiryClaim(payload, context.Checker, expiryClaims) {
		return
	}
	if !ast.IsObjectLiteralExpression(payload) || secexposure.HasSpread(payload) {
		context.Report(call, "jwt-sign-without-expiry", messageExpiry, opaquePayloadReason, nil)
		return
	}
	hasCustomTimestamp := secexposure.FindProperty(payload, "createdAt") != nil
	reason := ""
	if hasCustomTimestamp {
		reason = "The payload carries an application-level timestamp (`expiresAt` or `createdAt`); confirm the verifier enforces expiry."
	} else if moduleExpiry == nil {
		reason = "The injected JwtService might inherit an expiry from its module."
	}
	var proof *rule.Object
	if reason == "" && namesSubject(payload) && !expiryIsDeliberate(call, payload, optionsIndex, options.literal, context) {
		proof = confirmed(evidence.UnexpiringSubjectToken)
	}
	context.Report(call, "jwt-sign-without-expiry", messageExpiry, reason, proof)
}
