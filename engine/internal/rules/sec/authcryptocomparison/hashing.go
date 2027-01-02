// Password storage: fast unsalted hashes and bcrypt work factors that are cheap to brute-force.
package authcryptocomparison

import (
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var weakAlgorithms = map[string]bool{"md5": true, "sha1": true, "sha256": true, "sha512": true}
var passwordWords = map[string]bool{"pass": true, "password": true, "passwd": true, "pwd": true}

// Names that mention a password but hold something else, such as a reset token or a verification
// code.
var notPasswordWords = map[string]bool{"token": true, "reset": true, "code": true, "otp": true, "salt": true, "length": true, "field": true, "url": true, "link": true, "email": true}
var bcryptHashFunctions = map[string]bool{"hash": true, "hashSync": true}
var bcryptCostFunctions = map[string]bool{"hash": true, "hashSync": true, "genSalt": true, "genSaltSync": true}
var bcryptModules = []string{"bcrypt", "bcryptjs", "@node-rs/bcrypt"}

const defaultMinimumBcryptCost = 10
const bcryptCostRule = "bcrypt-low-cost"

// bcryptMinimums is the `bcryptMinimums` WeakMap keyed by the rule context.
var bcryptMinimums = rule.NewKey[*configuredNumber]("authcryptocomparison.bcryptMinimums")

// The HaveIBeenPwned range API takes the first five hex characters of a SHA-1 digest (k-anonymity).
const rangePrefixLength = 5
const suggestedBcryptCost = 12
const weakHashMessage = "A fast unsalted hash is used for a password; leaked hashes can be cracked at billions of guesses per second. Use `argon2`, `bcrypt` or `crypto.scrypt`."

var brokenDigests = map[string]bool{"md5": true, "sha1": true}
var passwordNamePattern = jsre.MustCompile(`password|passwd`, "i")
var keyDerivationPattern = jsre.MustCompile(`\b(?:createCipheriv|createDecipheriv|EVP_BytesToKey)\b`, "i")
var keyDerivationFunctionName = jsre.MustCompile(`^(?:getKeyAndIv|deriveKey|evpBytesToKey)$`, "i")
var tokenSuffix = jsre.MustCompile(`token$`, "i")
var realmPattern = jsre.MustCompile(`realm`, "i")
var cryptoJsSubpath = jsre.MustCompile(`^crypto-js\/(md5|sha1|sha256|sha512)$`, "i")

// configuredNumber is a `number | undefined` that a WeakMap caches, so that "computed, undefined" differs from "not
// computed".
type configuredNumber struct {
	value float64
	ok    bool
}

// callArguments is `call.arguments`, as TypeScript has it: without the casts typescript-go synthesizes in JS files.
func callArguments(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	unreparsed := make([]*ast.Node, len(arguments))
	for index, argument := range arguments {
		unreparsed[index] = tsx.Unreparse(argument)
	}
	return unreparsed
}

// optionNumber is `typeof options?.[name] === 'number'`.
func optionNumber(options map[string]json.RawMessage, name string) (float64, bool) {
	raw, found := options[name]
	if !found {
		return 0, false
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return 0, false
	}
	number, isNumber := value.(float64)
	return number, isNumber
}

// stringValue is a `string | undefined` read through a pointer.
func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func isPasswordName(name string) bool {
	if !secexposure.ContainsFold(name, "pass") && !secexposure.ContainsFold(name, "pwd") {
		return false
	}
	words := secexposure.NameWords(name)
	mentionsPassword := slices.ContainsFunc(words, func(word string) bool { return passwordWords[word] }) || passwordNamePattern.Test(name)
	return mentionsPassword && !slices.ContainsFunc(words, func(word string) bool { return notPasswordWords[word] })
}

func containsPasswordName(expression *ast.Node) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found || ast.IsFunctionLike(node) {
			return
		}
		if ast.IsIdentifier(node) && isPasswordName(node.Text()) {
			found = true
		}
		tsx.ForEachChild(node, visit)
	}
	visit(expression)
	return found
}

// isWrapperParent is `ts.isParenthesizedExpression(parent) || ts.isAsExpression(parent) || ts.isAwaitExpression(parent)`.
func isWrapperParent(parent *ast.Node) bool {
	return parent != nil && (ast.IsParenthesizedExpression(parent) || ast.IsAsExpression(parent) || ast.IsAwaitExpression(parent))
}

// The statement context the finished digest lands in: its variable, property, assignment target or
// function.
func digestLandsInPasswordName(top *ast.Node) bool {
	current := top
	for isWrapperParent(tsx.Parent(current)) {
		current = tsx.Parent(current)
	}
	parent := tsx.Parent(current)
	if parent == nil {
		return false
	}
	if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		return isPasswordName(parent.Name().Text())
	}
	if ast.IsPropertyAssignment(parent) || ast.IsPropertyDeclaration(parent) {
		name, _ := secexposure.PropertyKeyName(parent.Name())
		return isPasswordName(name)
	}
	if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		name, _ := secexposure.LastSegment(parent.AsBinaryExpression().Left)
		return isPasswordName(name)
	}
	if ast.IsReturnStatement(parent) {
		fn := coresyntaxast.EnclosingFunction(parent)
		if fn == nil {
			return false
		}
		name, _ := secexposure.FunctionName(fn)
		return isPasswordName(name)
	}
	return false
}

// A digest passed straight into bcrypt is a pre-hash, not the stored value.
func isBcryptInput(top *ast.Node, context *model.SecurityRuleContext) bool {
	parent := tsx.Parent(top)
	if parent == nil || !ast.IsCallExpression(parent) || !slices.Contains(callArguments(parent), top) {
		return false
	}
	name, _ := secexposure.LibraryFunction(parent, context, bcryptModules)
	return bcryptHashFunctions[name]
}

// `createHash('sha1').update(a).update(b).digest('hex')`: the outermost call of the chain and every
// update argument.
func hashChain(hashCall *ast.Node) (top *ast.Node, updates []*ast.Node) {
	top = hashCall
	for {
		access := tsx.Parent(top)
		var call *ast.Node
		if access != nil {
			call = tsx.Parent(access)
		}
		if access == nil || !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != top || call == nil || !ast.IsCallExpression(call) {
			break
		}
		if tsx.Unreparse(call.Expression()) != access {
			break
		}
		if access.Name().Text() == "update" && astkit.Argument(call, 0) != nil {
			updates = append(updates, astkit.Argument(call, 0))
		}
		top = call
	}
	return top, updates
}

// A digest stored in a const and handed to `timingSafeEqual` is normalising a credential for
// comparison.
func isComparedInConstantTime(top *ast.Node, context *model.SecurityRuleContext) bool {
	declaration := tsx.Parent(top)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	scope := coresyntaxast.EnclosingFunction(declaration)
	if scope == nil {
		scope = context.File.AsNode()
	}
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(declaration.Name(), scope, context.Checker), func(reference *ast.Node) bool {
		call := tsx.Parent(reference)
		return ast.IsCallExpression(call) &&
			slices.Contains(callArguments(call), reference) &&
			strings.HasSuffix(context.NodeText(call.Expression()), "timingSafeEqual")
	})
}

func isRangePrefixCall(call *ast.Node) bool {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	method := callee.Name().Text()
	if method != "slice" && method != "substring" {
		return false
	}
	start, end := astkit.Argument(call, 0), astkit.Argument(call, 1)
	return start != nil &&
		end != nil &&
		ast.IsNumericLiteral(ast.SkipOuterExpressions(start, ast.OEKAll)) &&
		ast.IsNumericLiteral(ast.SkipOuterExpressions(end, ast.OEKAll)) &&
		coreText(start) == "0" &&
		coreText(end) == jskit.NumberToString(rangePrefixLength)
}

// coreText is `node.getText()`: the source text of a node of the file under analysis.
func coreText(node *ast.Node) string {
	sourceFile := ast.GetSourceFileOfNode(node)
	return tsx.Text(sourceFile, node)
}

// `createHash('sha1')...digest('hex').slice(0, 5)` or `const sha1 = ...; sha1.slice(0, 5)` for the
// HIBP k-anonymity range lookup is never stored.
func isBreachRangePrefix(top *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsCallExpression(top) && isRangePrefixCall(top) {
		return true
	}
	current := top
	for isWrapperParent(tsx.Parent(current)) {
		current = tsx.Parent(current)
	}
	declaration := tsx.Parent(current)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	scope := coresyntaxast.EnclosingFunction(declaration)
	if scope == nil {
		scope = context.File.AsNode()
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if statement != nil && ast.CanHaveModifiers(statement) && statement.Modifiers() != nil &&
		slices.ContainsFunc(statement.Modifiers().Nodes, func(modifier *ast.Node) bool { return modifier.Kind == ast.KindExportKeyword }) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(declaration.Name(), scope, context.Checker)
	hasPrefix := false
	for _, reference := range uses {
		if tsx.FindAncestor(reference, ast.IsTypeQueryNode) != nil {
			continue
		}
		access := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != reference {
			return false
		}
		call := tsx.Parent(access)
		if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
			return false
		}
		if isRangePrefixCall(call) {
			hasPrefix = true
			continue
		}
		// The range API returns suffixes for local comparison with the remainder of the digest.
		method := access.Name().Text()
		if (method != "slice" && method != "substring") ||
			len(callArguments(call)) != 1 ||
			coreText(astkit.Argument(call, 0)) != jskit.NumberToString(rangePrefixLength) {
			return false
		}
	}
	return hasPrefix
}

// joinedPart is `string | Expression`: a literal piece of text, or an operand.
type joinedPart struct {
	text   string
	isText bool
	node   *ast.Node
}

// The parts joined by `a + ':' + b` or `${a}:${b}`, with each literal piece kept as text.
func joinedParts(expression *ast.Node) []joinedPart {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		return append(joinedParts(value.AsBinaryExpression().Left), joinedParts(value.AsBinaryExpression().Right)...)
	}
	if ast.IsStringLiteralLike(value) {
		return []joinedPart{{text: value.Text(), isText: true}}
	}
	if !ast.IsTemplateExpression(value) {
		return []joinedPart{{node: value}}
	}
	template := value.AsTemplateExpression()
	parts := []joinedPart{{text: template.Head.Text(), isText: true}}
	for _, span := range template.TemplateSpans.Nodes {
		parts = append(parts, joinedPart{node: span.Expression()}, joinedPart{text: span.AsTemplateSpan().Literal.Text(), isText: true})
	}
	return parts
}

// splitKeepingColons is `part.split(/(:)/).filter(Boolean)`.
func splitKeepingColons(part string) []string {
	pieces := []string{}
	start := 0
	for index := 0; index < len(part); index++ {
		if part[index] != ':' {
			continue
		}
		if index > start {
			pieces = append(pieces, part[start:index])
		}
		pieces = append(pieces, ":")
		start = index + 1
	}
	if start < len(part) {
		pieces = append(pieces, part[start:])
	}
	return pieces
}

// HTTP Digest authentication's HA1 is MD5 of `username:realm:password`, fixed by RFC 7616. The realm
// and password operands are required by name, so a salted `salt:username:password` hash still counts.
func isDigestAuthHa1(inputs []*ast.Node) bool {
	parts := []joinedPart{}
	for _, input := range inputs {
		for _, part := range joinedParts(input) {
			if !part.isText {
				parts = append(parts, part)
				continue
			}
			for _, piece := range splitKeepingColons(part.text) {
				parts = append(parts, joinedPart{text: piece, isText: true})
			}
		}
	}
	isColon := func(part joinedPart) bool { return part.isText && part.text == ":" }
	separators := 0
	for _, part := range parts {
		if isColon(part) {
			separators++
		}
	}
	if len(parts) != 5 || separators != 2 {
		return false
	}
	for index, part := range parts {
		if (index%2 == 1) != isColon(part) {
			return false
		}
	}
	realm, password := parts[2], parts[4]
	realmText := realm.text
	if !realm.isText {
		realmText, _ = secexposure.LastSegment(realm.node)
	}
	return realmPattern.Test(realmText) && !password.isText && containsPasswordName(password.node)
}

func isKeyDerivationOrDigestAuth(top *ast.Node, inputs []*ast.Node, context *model.SecurityRuleContext) bool {
	fn := coresyntaxast.EnclosingFunction(top)
	fnText := ""
	fnName := ""
	if fn != nil {
		fnText = context.NodeText(fn)
		if name := fn.Name(); name != nil && ast.IsIdentifier(name) {
			fnName = name.Text()
		}
	}
	if keyDerivationPattern.Test(fnText) {
		return true
	}
	if keyDerivationFunctionName.Test(fnName) && keyDerivationPattern.Test(context.File.Text()) {
		return true
	}
	return isDigestAuthHa1(inputs)
}

func isTokenDerivationFunction(node *ast.Node) bool {
	fn := coresyntaxast.EnclosingFunction(node)
	if fn == nil {
		return false
	}
	name, ok := secexposure.FunctionName(fn)
	return ok && name != "" && tokenSuffix.Test(name)
}

func reportWeakHash(node *ast.Node, digest *weakDigestResult, context *model.SecurityRuleContext) {
	top, inputs := digest.top, digest.inputs
	if isBcryptInput(top, context) || isComparedInConstantTime(top, context) {
		return
	}
	if isBreachRangePrefix(top, context) || isKeyDerivationOrDigestAuth(top, inputs, context) {
		return
	}
	if isTokenDerivationFunction(top) {
		return
	}
	if slices.ContainsFunc(inputs, containsPasswordName) || digestLandsInPasswordName(top) {
		context.Report(node, "weak-password-hash", weakHashMessage, "", passwordDigestProof(top, inputs, digest.broken, context))
	}
}

// The weak algorithm a non-crypto hashing package call computes: `md5(x)`, `CryptoJS.SHA1(x)`,
// `sha256(x)` from crypto-js. "" is undefined.
func packageHashAlgorithm(info *model.LibraryCall) string {
	module := stringValue(info.Module)
	hasMethod := stringValue(info.Method) != ""
	if module == "md5" {
		if hasMethod {
			return ""
		}
		return "md5"
	}
	if module == "" {
		return ""
	}
	if subpath := cryptoJsSubpath.Exec(module); subpath != nil {
		if hasMethod {
			return ""
		}
		algorithm, _ := subpath.Group(1)
		return jskit.ToLowerCase(algorithm)
	}
	if module != "crypto-js" {
		return ""
	}
	name := info.Method
	if name == nil {
		name = info.Exported
	}
	lowered := jskit.ToLowerCase(stringValue(name))
	if weakAlgorithms[lowered] {
		return lowered
	}
	return ""
}

// weakDigestResult is a weak digest computed by `call`: `top` for the finished chain and the hashed `inputs`.
type weakDigestResult struct {
	top    *ast.Node
	inputs []*ast.Node
	// broken is set for MD5 and SHA-1, which are unfit for passwords whatever surrounds them.
	broken bool
}

func weakDigest(call *ast.Node, context *model.SecurityRuleContext) *weakDigestResult {
	callee := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "digest" &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(callee.Expression())) &&
		tsx.Unreparse(callee.Expression()).Name().Text() == "subtle" &&
		coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(tsx.Unreparse(callee.Expression()).Expression()), "crypto", context.Checker) {
		algorithm, input := astkit.Argument(call, 0), astkit.Argument(call, 1)
		if input != nil && ast.IsStringLiteralLike(algorithm) && weakAlgorithms[secexposure.DigestName(algorithm.Text())] {
			return &weakDigestResult{top: call, inputs: []*ast.Node{input}, broken: brokenDigests[secexposure.DigestName(algorithm.Text())]}
		}
	}
	info := secexposure.LibraryInfo(call, context)
	if info == nil || stringValue(info.Module) == "" {
		return nil
	}
	if *info.Module != "crypto" {
		if name := packageHashAlgorithm(info); name != "" && len(callArguments(call)) > 0 {
			return &weakDigestResult{top: call, inputs: []*ast.Node{astkit.Argument(call, 0)}, broken: brokenDigests[name]}
		}
		return nil
	}
	method := info.Method
	if method == nil {
		method = info.Exported
	}
	if stringValue(method) != "createHash" {
		return nil
	}
	var algorithm *ast.Node
	if first := astkit.Argument(call, 0); first != nil {
		algorithm = secexposure.ResolveConstant(first, context.Checker, 0)
	}
	if algorithm == nil || !ast.IsStringLiteralLike(algorithm) || !weakAlgorithms[secexposure.DigestName(algorithm.Text())] {
		return nil
	}
	top, updates := hashChain(call)
	return &weakDigestResult{top: top, inputs: updates, broken: brokenDigests[secexposure.DigestName(algorithm.Text())]}
}

// The innermost call of a chain such as `createHash('md5').update(data).digest('hex')`.
func chainStart(expression *ast.Node) *ast.Node {
	call := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		receiver := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()).Expression(), ast.OEKAll)
		if !ast.IsCallExpression(receiver) {
			break
		}
		call = receiver
	}
	return call
}

// `const hash = (data) => createHash('md5').update(data).digest('hex')`: the parameter indexes a
// project helper returns a weak digest of. A helper whose own input is password-named is reported
// inside it instead.
func weakDigestParameters(fn *ast.Node, context *model.SecurityRuleContext) (indexes []int, broken bool) {
	indexes = []int{}
	for _, expression := range queryloopsguard.ReturnedExpressions(fn) {
		start := chainStart(expression)
		var digest *weakDigestResult
		if ast.IsCallExpression(start) {
			digest = weakDigest(start, context)
		}
		if digest == nil || digest.top != ast.SkipOuterExpressions(expression, ast.OEKAll) || slices.ContainsFunc(digest.inputs, containsPasswordName) {
			continue
		}
		for _, input := range digest.inputs {
			value := ast.SkipOuterExpressions(input, ast.OEKAll)
			index := slices.IndexFunc(tsx.Parameters(fn), func(parameter *ast.Node) bool {
				return ast.IsIdentifier(parameter.Name()) && ast.IsIdentifier(value) && parameter.Name().Text() == value.Text()
			})
			if index >= 0 && !slices.Contains(indexes, index) {
				indexes = append(indexes, index)
				broken = broken || digest.broken
			}
		}
	}
	return indexes, broken
}

// One call deep: `security.hash(req.body.password)` where the project helper computes a fast
// unsalted digest.
func checkLocalWeakHash(call *ast.Node, context *model.SecurityRuleContext) {
	if !slices.ContainsFunc(callArguments(call), containsPasswordName) && !digestLandsInPasswordName(call) {
		return
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil {
		return
	}
	fn := signature.Declaration()
	if fn == nil || !ast.IsFunctionLike(fn) || securitybindings.BodyOf(fn) == nil || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(fn)) {
		return
	}
	if !secexposure.FileMentions(ast.GetSourceFileOfNode(fn), []string{"crypto", "md5"}) {
		return
	}
	inputs := []*ast.Node{}
	indexes, broken := weakDigestParameters(fn, context)
	for _, index := range indexes {
		if input := astkit.Argument(call, index); input != nil {
			inputs = append(inputs, input)
		}
	}
	if len(inputs) == 0 {
		return
	}
	if isBcryptInput(call, context) ||
		isComparedInConstantTime(call, context) ||
		isBreachRangePrefix(call, context) ||
		isKeyDerivationOrDigestAuth(call, inputs, context) ||
		isTokenDerivationFunction(call) {
		return
	}
	if slices.ContainsFunc(inputs, containsPasswordName) || digestLandsInPasswordName(call) {
		context.Report(call, "weak-password-hash", weakHashMessage, "", passwordDigestProof(call, inputs, broken, context))
	}
}

func CheckWeakPasswordHash(call *ast.Node, context *model.SecurityRuleContext) {
	callee := tsx.Unreparse(call.Expression())
	var digest *weakDigestResult
	if (ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "digest") ||
		secexposure.FileMentions(context.File, []string{"crypto", "md5"}) {
		digest = weakDigest(call, context)
	}
	if digest != nil {
		reportWeakHash(call, digest, context)
		return
	}
	checkLocalWeakHash(call, context)
}

// A numeric literal or a const that resolves to one; a conditional on the test environment yields
// its other branch. A nil `seen` is the omitted default (a fresh set).
func literalCost(expression *ast.Node, typeChecker *checker.Checker, seen map[*ast.Node]bool) (float64, bool) {
	if seen == nil {
		seen = map[*ast.Node]bool{}
	}
	if seen[expression] || len(seen) > 16 {
		return 0, false
	}
	seen[expression] = true
	node := secexposure.ResolveConstant(expression, typeChecker, 0)
	if ast.IsNumericLiteral(node) {
		number, ok := jskit.ToNumber(node.Text())
		if !ok {
			return math.NaN(), true
		}
		return number, true
	}
	if !ast.IsConditionalExpression(node) {
		return 0, false
	}
	conditional := node.AsConditionalExpression()
	switch testEnvironmentComparison(conditional.Condition, typeChecker) {
	case comparisonEqual:
		return literalCost(tsx.Unreparse(conditional.WhenFalse), typeChecker, seen)
	case comparisonNotEqual:
		return literalCost(tsx.Unreparse(conditional.WhenTrue), typeChecker, seen)
	}
	return 0, false
}

// testEnvironmentResult is `'equal' | 'notEqual' | undefined`.
type testEnvironmentResult int

const (
	comparisonUndefined testEnvironmentResult = iota
	comparisonEqual
	comparisonNotEqual
)

// Whether a condition is exactly `process.env.NODE_ENV === 'test'` or its negation (or their loose
// forms). A compound condition such as `env === 'test' || flag` does not settle which branch
// production takes.
func testEnvironmentComparison(condition *ast.Node, typeChecker *checker.Checker) testEnvironmentResult {
	node := ast.SkipOuterExpressions(condition, ast.OEKAll)
	if !ast.IsBinaryExpression(node) {
		return comparisonUndefined
	}
	binary := node.AsBinaryExpression()
	isTestLiteral := func(side *ast.Node) bool {
		value := ast.SkipOuterExpressions(side, ast.OEKAll)
		return ast.IsStringLiteralLike(value) && value.Text() == "test"
	}
	var subject *ast.Node
	if isTestLiteral(binary.Left) {
		subject = binary.Right
	} else if isTestLiteral(binary.Right) {
		subject = binary.Left
	}
	if subject == nil {
		return comparisonUndefined
	}
	variable, ok := coresyntaxast.MemberAccess(ast.SkipOuterExpressions(subject, ast.OEKAll))
	if !ok || variable.Name != "NODE_ENV" {
		return comparisonUndefined
	}
	env, ok := coresyntaxast.MemberAccess(ast.SkipOuterExpressions(variable.Receiver, ast.OEKAll))
	if !ok || env.Name != "env" || !coresyntaxast.IsUnshadowedGlobal(ast.SkipOuterExpressions(env.Receiver, ast.OEKAll), "process", typeChecker) {
		return comparisonUndefined
	}
	operator := binary.OperatorToken.Kind
	if operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken {
		return comparisonEqual
	}
	if operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken {
		return comparisonNotEqual
	}
	return comparisonUndefined
}

func underTestEnvironmentBranch(node *ast.Node, typeChecker *checker.Checker) bool {
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			return false
		}
		if !ast.IsConditionalExpression(parent) && !ast.IsIfStatement(parent) {
			continue
		}
		var condition, taken, alternate *ast.Node
		if ast.IsIfStatement(parent) {
			ifStatement := parent.AsIfStatement()
			condition, taken, alternate = ifStatement.Expression, ifStatement.ThenStatement, ifStatement.ElseStatement
		} else {
			conditional := parent.AsConditionalExpression()
			condition, taken, alternate = conditional.Condition, tsx.Unreparse(conditional.WhenTrue), tsx.Unreparse(conditional.WhenFalse)
		}
		comparison := testEnvironmentComparison(condition, typeChecker)
		if (child == taken && comparison == comparisonEqual) || (child == alternate && comparison == comparisonNotEqual) {
			return true
		}
	}
	return false
}

func configuredBcryptMinimum(context *model.SecurityRuleContext) (float64, bool) {
	cached := bcryptMinimums.InFile(context.Context, func() *configuredNumber {
		directory := context.Scan.Policy.ProjectDirectory()
		relativeFile := ""
		if directory != "" {
			relativeFile = sharedcore.RelativeToBase(context.FS(), directory, context.File.FileName())
		}
		minimum, isNumber := optionNumber(context.Scan.Policy.RuleOptions(bcryptCostRule, relativeFile), "minCost")
		return &configuredNumber{value: minimum, ok: isNumber}
	})
	return cached.value, cached.ok
}

// The cost a bcrypt call receives: the positional number, or `{ cost }` in @node-rs/bcrypt 2.
func costArgument(argument *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if argument == nil {
		return nil
	}
	options := secexposure.ResolveConstant(argument, typeChecker, 0)
	if !ast.IsObjectLiteralExpression(options) {
		return argument
	}
	var property *ast.Node
	if !secexposure.HasSpread(options) {
		property = secexposure.FindProperty(options, "cost")
	}
	if property == nil {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	return property.Name()
}

func CheckBcryptCost(call *ast.Node, context *model.SecurityRuleContext) {
	if !secexposure.FileMentions(context.File, bcryptModules) {
		return
	}
	name, ok := secexposure.LibraryFunction(call, context, bcryptModules)
	if !ok || name == "" || !bcryptCostFunctions[name] {
		return
	}
	costIndex := 0
	if name == "hash" || name == "hashSync" {
		costIndex = 1
	}
	argument := costArgument(astkit.Argument(call, costIndex), context.Checker)
	if argument == nil {
		return
	}
	cost, hasCost := literalCost(argument, context.Checker, nil)
	if !hasCost || underTestEnvironmentBranch(call, context.Checker) {
		return
	}
	configuredMinimum, isConfigured := configuredBcryptMinimum(context)
	minimumBcryptCost := float64(defaultMinimumBcryptCost)
	if isConfigured {
		minimumBcryptCost = configuredMinimum
	}
	if cost >= minimumBcryptCost {
		return
	}
	guidance := ""
	if minimumBcryptCost <= suggestedBcryptCost {
		guidance = " (" + jskit.NumberToString(suggestedBcryptCost) + " is a common choice)"
	}
	var details *rule.Object
	if isConfigured {
		details = rule.NewObject().Set("bcryptMinimumCost", configuredMinimum)
	}
	context.Report(
		argument,
		bcryptCostRule,
		"bcrypt cost "+jskit.NumberToString(cost)+" is below the minimum of "+jskit.NumberToString(minimumBcryptCost)+" and is cheap to brute-force. Use "+jskit.NumberToString(minimumBcryptCost)+" or higher"+guidance+" and measure the hashing time on your hardware.",
		"",
		details,
	)
}
