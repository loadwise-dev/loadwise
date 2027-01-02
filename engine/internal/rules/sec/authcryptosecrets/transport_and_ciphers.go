// Disabled TLS verification; Node cipher checks live in node_ciphers.go in authcryptocomparison.
package authcryptosecrets

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var verificationOptions = map[string]bool{"rejectUnauthorized": true, "strictSSL": true}

const (
	tlsEnvironmentVariable = "NODE_TLS_REJECT_UNAUTHORIZED"
	tlsMessage             = "TLS certificate verification is turned off. Enable verification, connect using a host name covered by the server certificate, and configure the trusted CA if it is private."
	tlsServerMessage       = "TLS client certificate verification is turned off on a server requesting client certificates. Enable verification unless unauthenticated or self-signed client certificates are intentionally accepted."
)

var (
	// An operator opt-in such as `process.env.PG_SSL_ALLOW_SELF_SIGNED === 'true'` or
	// `config.get('ALLOW_SELF_SIGNED')`.
	selfSignedOptIn   = jsre.MustCompile(`ALLOW_SELF_SIGNED|ALLOW_INSECURE|ALLOW_UNAUTHORIZED|SKIP_TLS_VERIFY|INSECURE_SKIP_VERIFY|IGNORE_SSL|IGNORE_TLS|ACCEPT_INVALID_CERTS|accept_invalid_certs|ignoreSSLIssues|allowUnauthorized`, "i")
	loopbackCondition = jsre.MustCompile(`\b(?:localhost|127\.0\.0\.1|::1|isLoopback)`, "i")
	// Options through which a caller asks for unverified connections.
	callerOptInName       = jsre.MustCompile(`^(?:ignore(?:HTTPS|SSL|TLS|Cert|Certificate)Errors|insecure|allowInsecure(?:TLS|SSL)?|(?:skip|disable|no)(?:TLS|SSL|Cert)(?:Verification|Verify|Checks?)?)$`, "i")
	callerOptOutName      = jsre.MustCompile(`^(?:rejectUnauthorized|strictSSL|verify(?:TLS|SSL|Cert|Certificate|ServerCertificate|PeerCertificate|Identity))$`, "i")
	negationOrAlternative = jsre.MustCompile(`!|\|\|`, "")
	// libpq `sslmode` values that encrypt without verifying the certificate.
	unverifiedSslModes = map[string]bool{"require": true, "prefer": true, "allow": true, "no-verify": true}
	mysql2Release      = jsre.MustCompile(`^3\.(\d+)\.\d+$`, "")
)

const userOptionReason = "Disabled only when a caller sets an explicit option; confirm the option is off by default and documented as insecure."

// `mode === 'require' || mode === 'prefer'`: only comparisons of one value with unverified libpq
// modes.
func isUnverifiedSslModeTest(condition *ast.Node) bool {
	var comparisons []*ast.Node
	var collect func(node *ast.Node)
	collect = func(node *ast.Node) {
		expression := ast.SkipOuterExpressions(node, ast.OEKAll)
		if ast.IsBinaryExpression(expression) && expression.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken {
			collect(expression.AsBinaryExpression().Left)
			collect(expression.AsBinaryExpression().Right)
		} else {
			comparisons = append(comparisons, expression)
		}
	}
	collect(condition)
	comparedValues := map[string]bool{}
	for _, comparison := range comparisons {
		if !ast.IsBinaryExpression(comparison) {
			return false
		}
		binary := comparison.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator != ast.KindEqualsEqualsEqualsToken && operator != ast.KindEqualsEqualsToken {
			return false
		}
		literal := ast.SkipOuterExpressions(binary.Right, ast.OEKAll)
		if !ast.IsStringLiteralLike(literal) || !unverifiedSslModes[literal.Text()] {
			return false
		}
		comparedValues[textOf(ast.SkipOuterExpressions(binary.Left, ast.OEKAll))] = true
	}
	return len(comparedValues) == 1
}

// The override is reached only through an explicit opt-in: a self-signed flag tested without
// negation or alternatives, or a branch for the libpq modes that by definition skip verification.
func isExplicitOptIn(node *ast.Node) bool {
	for _, enclosing := range secexposure.EnclosingBranches(node) {
		if enclosing.Branch != secexposure.EnclosingBranchTrue {
			continue
		}
		text := textOf(enclosing.Condition)
		if selfSignedOptIn.Test(text) && !negationOrAlternative.Test(text) {
			return true
		}
		if loopbackCondition.Test(text) && !strings.Contains(text, "!") {
			return true
		}
		if isUnverifiedSslModeTest(enclosing.Condition) {
			return true
		}
	}
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsCaseClause(current) && selfSignedOptIn.Test(textOf(current.Expression())) {
			return true
		}
	}
	return false
}

// calleeFunction: nil is the TS undefined. The result is a FunctionDeclaration, FunctionExpression, ArrowFunction or
// MethodDeclaration with a body.
func calleeFunction(callee *ast.Node, typeChecker *checker.Checker) *ast.Node {
	target := ast.SkipOuterExpressions(callee, ast.OEKAll)
	var symbolNode *ast.Node
	if ast.IsIdentifier(target) {
		symbolNode = target
	} else if ast.IsPropertyAccessExpression(target) {
		symbolNode = target.Name()
	}
	if symbolNode == nil {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(symbolNode)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if ast.IsFunctionDeclaration(declaration) || ast.IsMethodDeclaration(declaration) {
		if declaration.Body() != nil {
			return declaration
		}
		return nil
	}
	// A `let`/`var` helper may be reassigned to a mutator before the call.
	if ast.IsVariableDeclaration(declaration) &&
		declaration.Initializer() != nil &&
		ast.IsVariableDeclarationList(declaration.Parent) &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		initializer := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
		if (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) && initializer.Body() != nil {
			return initializer
		}
	}
	return nil
}

// `arguments[0]` reaches the caller's object without naming the parameter. Arrow functions
// share the `arguments` of their enclosing function, so they are searched too.
func usesArgumentsObject(body *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node.Text() == "arguments" {
			return true
		}
		if ast.IsFunctionLike(node) && !ast.IsArrowFunction(node) {
			return false
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return tsx.ForEachChildUntil(body, visit)
}

// outermostOuterExpression is `while (ts.isOuterExpression(use.parent)) use = use.parent`.
func outermostOuterExpression(node *ast.Node) *ast.Node {
	for tsx.Parent(node) != nil && ast.IsOuterExpression(tsx.Parent(node), ast.OEKAll) {
		node = tsx.Parent(node)
	}
	return node
}

func calleeMutatesOption(call *ast.Node, argumentIndex int, optionName string, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	function := calleeFunction(call.Expression(), typeChecker)
	if function == nil {
		return true
	}
	parameters := tsx.Parameters(function)
	if argumentIndex >= len(parameters) {
		return true
	}
	parameter := parameters[argumentIndex]
	if parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) {
		return true
	}
	if !ast.IsArrowFunction(function) && function.Body() != nil && usesArgumentsObject(function.Body()) {
		return true
	}
	return hasUncertainPropertyUse(parameter.Name(), function, optionName, typeChecker, visited)
}

// hasUncertainPropertyUse: a nil visited is the TS default, a new Set.
func hasUncertainPropertyUse(parameterName *ast.Node, scope *ast.Node, optionName string, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	if visited == nil {
		visited = map[*ast.Node]bool{}
	}
	if visited[scope] || len(visited) >= 3 {
		return true
	}
	visited[scope] = true
	defer delete(visited, scope)
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(parameterName, scope, typeChecker), func(reference *ast.Node) bool {
		use := outermostOuterExpression(reference)
		if ast.IsAssignmentTarget(use) {
			return true
		}

		access := tsx.Parent(use)
		if ast.IsCallExpression(access) && tsx.Unreparse(access.Expression()) != use {
			argumentIndex := slices.IndexFunc(tsx.Arguments(access), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == use })
			return argumentIndex < 0 || calleeMutatesOption(access, argumentIndex, optionName, typeChecker, visited)
		}
		if !(ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access)) || tsx.Unreparse(access.Expression()) != use {
			return true
		}
		use = outermostOuterExpression(access)
		if ast.IsCallExpression(tsx.Parent(use)) && tsx.Unreparse(tsx.Parent(use).Expression()) == use {
			return true
		}
		key, hasKey := coresyntaxast.StaticMemberName(access)
		return ((hasKey && key == optionName) || !hasKey) && (ast.IsAssignmentTarget(use) || ast.IsDeleteExpression(tsx.Parent(use)))
	})
}

// callerOptionName: ok is false for the TS undefined.
func callerOptionName(expression *ast.Node, typeChecker *checker.Checker) (string, bool) {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	member := ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value)
	receiver := value
	if member {
		receiver = ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
	}
	if !ast.IsIdentifier(receiver) {
		return "", false
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	declaration := symbol.Declarations[0]
	if !ast.IsParameterDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) || declaration.Initializer() != nil {
		return "", false
	}
	name := receiver.Text()
	if member {
		memberName, hasName := coresyntaxast.StaticMemberName(value)
		if !hasName {
			return "", false
		}
		name = memberName
	}
	if !callerOptInName.Test(name) && !callerOptOutName.Test(name) {
		return "", false
	}
	var uncertain bool
	if member {
		uncertain = hasUncertainPropertyUse(declaration.Name(), tsx.Parent(declaration), name, typeChecker, nil)
	} else {
		uncertain = slices.ContainsFunc(coresyntaxast.ReferencesOf(declaration.Name(), tsx.Parent(declaration), typeChecker), func(reference *ast.Node) bool {
			return ast.IsAssignmentTarget(outermostOuterExpression(reference))
		})
	}
	if uncertain {
		return "", false
	}
	return name, true
}

// booleanLiteral: nil is the TS undefined.
func booleanLiteral(expression *ast.Node) *bool {
	kind := ast.SkipOuterExpressions(expression, ast.OEKAll).Kind
	if kind == ast.KindTrueKeyword {
		result := true
		return &result
	}
	if kind == ast.KindFalseKeyword {
		result := false
		return &result
	}
	return nil
}

// A falsey verification option may be omitted. Only a comparison can establish explicit false.
func requiresCallerOptIn(condition *ast.Node, truthy bool, typeChecker *checker.Checker) bool {
	value := ast.SkipOuterExpressions(condition, ast.OEKAll)
	if ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return requiresCallerOptIn(value.AsPrefixUnaryExpression().Operand, !truthy, typeChecker)
	}
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
			left := requiresCallerOptIn(binary.Left, truthy, typeChecker)
			right := requiresCallerOptIn(binary.Right, truthy, typeChecker)
			bothRequired := truthy == (operator == ast.KindBarBarToken)
			if bothRequired {
				return left && right
			}
			return left || right
		}
		if (operator == ast.KindEqualsEqualsEqualsToken && truthy) || (operator == ast.KindExclamationEqualsEqualsToken && !truthy) {
			left := booleanLiteral(binary.Left)
			expected := left
			if expected == nil {
				expected = booleanLiteral(binary.Right)
			}
			if expected == nil {
				return false
			}
			operand := binary.Right
			if left == nil {
				operand = binary.Left
			}
			option, ok := callerOptionName(operand, typeChecker)
			if !ok {
				return false
			}
			if *expected {
				return callerOptInName.Test(option)
			}
			return callerOptOutName.Test(option)
		}
		return false
	}
	option, ok := callerOptionName(value, typeChecker)
	return truthy && ok && callerOptInName.Test(option)
}

func isGuardedByUserOption(node *ast.Node, typeChecker *checker.Checker) bool {
	for _, enclosing := range secexposure.EnclosingBranches(node) {
		if requiresCallerOptIn(enclosing.Condition, enclosing.Branch == secexposure.EnclosingBranchTrue, typeChecker) {
			return true
		}
	}
	return false
}

// ReportTlsOverride uses tlsMessage when message is nil.
func ReportTlsOverride(node *ast.Node, context *model.SecurityRuleContext, message *string) {
	text := tlsMessage
	if message != nil {
		text = *message
	}
	if isExplicitOptIn(node) {
		return
	}
	if context.FileContext.UnderNonProductionGuard(node) {
		context.Report(node, "tls-verification-disabled", text, "Disabled only outside production.", nil)
		return
	}
	if isGuardedByUserOption(node, context.Checker) {
		context.Report(node, "tls-verification-disabled", text, userOptionReason, nil)
		return
	}
	if isCertificateProbe(node, context) {
		context.Report(node, "tls-verification-disabled", text, certificateProbeReason, nil)
		return
	}
	var proof *rule.Object
	if message == nil && isFixedByDeployment(node, context) {
		proof = confirmed(evidence.UnconditionalTLSBypass)
	}
	context.Report(node, "tls-verification-disabled", text, "", proof)
}

// mysql2's 3.16+ v3 client opts out of hostname checks unless verifyIdentity is explicitly enabled.
// An omitted option needs a known driver version; an explicit false is visible in the source
// itself.
func mysql2OmitsIdentityByDefault(context *model.SecurityRuleContext) bool {
	// `resolveFrom.resolve('mysql2/package.json', { paths: [dirname] })`: the nearest node_modules folder above the
	// file that holds the package. Node's global lookup folders are not searched.
	manifest := ""
	for directory := tspath.GetDirectoryPath(context.File.FileName()); ; directory = tspath.GetDirectoryPath(directory) {
		if tspath.GetBaseFileName(directory) != "node_modules" {
			candidate := tspath.CombinePaths(directory, "node_modules", "mysql2", "package.json")
			if context.FS().FileExists(candidate) {
				manifest = candidate
				break
			}
		}
		if tspath.GetDirectoryPath(directory) == directory {
			break
		}
	}
	if manifest == "" {
		// An uninstalled mysql2 is expected (MODULE_NOT_FOUND).
		return false
	}
	parsed, err := system.ParseJsonFile(context.FS(), manifest)
	if err != nil {
		// An installed mysql2 whose manifest cannot be read leaves the version unknown.
		noteUnreadableMysql2Version(context, err)
		return false
	}
	if parsed == nil {
		// Destructuring `null` throws a TypeError.
		noteUnreadableMysql2Version(context, nil)
		return false
	}
	fields, isObject := parsed.(map[string]any)
	if !isObject {
		return false
	}
	name, _ := fields["name"].(string)
	version, _ := fields["version"].(string)
	release := mysql2Release.Exec(version)
	if name != "mysql2" || release == nil {
		return false
	}
	minor, _ := release.Group(1)
	number, ok := jskit.ToNumber(minor)
	return ok && number >= 16
}

// noteUnreadableMysql2Version is the noteUnreadable call of mysql2OmitsIdentityByDefault. A nil error stands for the
// TypeError of destructuring `null`.
func noteUnreadableMysql2Version(context *model.SecurityRuleContext, err error) {
	cause := "TypeError"
	if err != nil {
		cause = system.ErrorCode(err)
		if cause == "ENOENT" || cause == "ENOTDIR" {
			return
		}
		if cause == "" {
			// The file exists and was read, so what is left is JSON.parse rejecting its text.
			cause = "SyntaxError"
		}
	}
	context.Program.NoteOnce("mysql2-version:"+cause, "Note: could not read the mysql2 version ("+cause+"); skipped its hostname-check rule.")
}

// SettingValue is the boolean the setting is set to, nil when it is not one. The property is a PropertyAssignment or
// ShorthandPropertyAssignment.
func SettingValue(property *ast.Node, typeChecker *checker.Checker) *bool {
	if ast.IsPropertyAssignment(property) {
		return booleanLiteral(secexposure.ResolveConstant(property.Initializer(), typeChecker, 0))
	}
	symbol := typeChecker.GetShorthandAssignmentValueSymbol(property)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	if declaration.Initializer() == nil {
		return nil
	}
	return booleanLiteral(secexposure.ResolveConstant(declaration.Initializer(), typeChecker, 0))
}

// A later property or literal spread of the same object turns the setting back on.
func isSetTrueLater(property *ast.Node, key string, typeChecker *checker.Checker) bool {
	effective, unknown := coresyntaxast.EffectiveProperty(tsx.Parent(property), key, nil, 0)
	if effective == nil || unknown {
		return false
	}
	if !ast.IsPropertyAssignment(effective) && !ast.IsShorthandPropertyAssignment(effective) {
		return false
	}
	value := SettingValue(effective, typeChecker)
	return value != nil && *value
}

// Whether a replacement leaves this setting nothing to report: true, a false one that is reported where
// it is written (which a computed key is not), or no value, which keeps verification on.
func isSafeReplacement(replacement *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsSetAccessorDeclaration(replacement) {
		return true
	}
	if ast.IsShorthandPropertyAssignment(replacement) {
		return SettingValue(replacement, typeChecker) != nil
	}
	if !ast.IsPropertyAssignment(replacement) {
		return false
	}
	value := ast.SkipOuterExpressions(replacement.Initializer(), ast.OEKAll)
	if ast.IsVoidExpression(value) || (ast.IsIdentifier(value) && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)) {
		return true
	}
	known := SettingValue(replacement, typeChecker)
	if known == nil {
		return false
	}
	if *known {
		return true
	}
	_, hasKey := secexposure.PropertyKeyName(replacement.Name())
	return hasKey
}

// `{ ...{ rejectUnauthorized: false }, rejectUnauthorized: true }`: an object the literal is spread
// into replaces the setting, so this property never takes effect.
func isReplacedByEnclosingObject(property *ast.Node, key string, typeChecker *checker.Checker) bool {
	value := tsx.Parent(property)
	for {
		value = outermostOuterExpression(value)
		spread := tsx.Parent(value)
		if !ast.IsSpreadAssignment(spread) {
			return false
		}
		enclosing := tsx.Parent(spread)
		effective, unknown := coresyntaxast.EffectiveProperty(enclosing, key, nil, 0)
		if effective != nil && !unknown && effective != property && isSafeReplacement(effective, typeChecker) {
			return true
		}
		value = enclosing
	}
}

// inlineOptions: nil is the TS undefined.
func inlineOptions(node *ast.Node) *ast.Node {
	object := ast.SkipOuterExpressions(node, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	names := map[string]bool{}
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		name, ok := secexposure.PropertyKeyName(property.Name())
		if !ok || name == "__proto__" || names[name] {
			return nil
		}
		names[name] = true
	}
	return object
}

func explicitlyFalse(property *ast.Node) bool {
	return property != nil &&
		ast.IsPropertyAssignment(property) &&
		ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll).Kind == ast.KindFalseKeyword
}

// CheckMysqlTls expects the call to be a CallExpression.
func CheckMysqlTls(call *ast.Node, context *model.SecurityRuleContext) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || !secexposure.FileMentions(context.File, []string{"mysql2"}) {
		return
	}
	options := inlineOptions(arguments[0])
	var ssl *ast.Node
	if options != nil {
		ssl = secexposure.FindProperty(options, "ssl")
	}
	if ssl == nil || !ast.IsPropertyAssignment(ssl) {
		return
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsPropertyAccessExpression(callee) && !ast.IsIdentifier(ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)) {
		return
	}
	factory, _ := secexposure.LibraryFunction(call, context, []string{"mysql2", "mysql2/promise"})
	if factory != "createConnection" && factory != "createPool" {
		return
	}
	value := ast.SkipOuterExpressions(ssl.Initializer(), ast.OEKAll)
	branches := []*ast.Node{value}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		branches = []*ast.Node{conditional.WhenTrue, conditional.WhenFalse}
	}
	for _, branch := range branches {
		tls := inlineOptions(branch)
		if tls == nil {
			continue
		}
		verification := secexposure.FindProperty(tls, "rejectUnauthorized")
		// `checkTlsProperty` reports disabled verification, which leaves no certificate to match a host
		// against.
		if verification != nil {
			if setting := SettingValue(verification, context.Checker); setting != nil && !*setting {
				continue
			}
		}
		identity := secexposure.FindProperty(tls, "verifyIdentity")
		if identity != nil {
			if !explicitlyFalse(identity) {
				continue
			}
		} else if !mysql2OmitsIdentityByDefault(context) {
			continue
		}
		reported := identity
		if reported == nil {
			reported = tls
		}
		message := "This mysql2 TLS configuration skips server hostname verification. Check that the database hostname matches its trusted certificate before enabling ssl.verifyIdentity."
		ReportTlsOverride(reported, context, &message)
	}
}

// isExported matches a variable declaration whose statement carries `export`.
func isExported(declaration *ast.Node) bool {
	statement := declaration.Parent.Parent
	return ast.IsVariableStatement(statement) && hasExportModifier(statement)
}

// `{ ...base, rejectUnauthorized: true }`: the spread object sets the key itself after `base`.
func overridesSpread(reference *ast.Node, key string, acceptsOverride func(property *ast.Node) bool) bool {
	spread := tsx.Parent(reference)
	if !ast.IsSpreadAssignment(spread) || tsx.Unreparse(spread.Expression()) != reference {
		return false
	}
	effective, unknown := coresyntaxast.EffectiveProperty(tsx.Parent(spread), key, nil, 0)
	return effective != nil && !unknown &&
		tsx.Parent(effective) == tsx.Parent(spread) &&
		(acceptsOverride == nil || acceptsOverride(effective))
}

// IsOverriddenAtEveryUse expects a PropertyAssignment or ShorthandPropertyAssignment; acceptsOverride may be nil and
// receives the effective property (nil when there is none).
//
// `const base = { rejectUnauthorized: false }` whose every use is a spread that sets the option
// again, so the value never reaches a connection.
func IsOverriddenAtEveryUse(property *ast.Node, key string, context *model.SecurityRuleContext, acceptsOverride func(property *ast.Node) bool) bool {
	object := tsx.Parent(property)
	if effective, _ := coresyntaxast.EffectiveProperty(object, key, nil, 0); effective != property {
		return false
	}
	value := outermostOuterExpression(object)
	declaration := tsx.Parent(value)
	if !ast.IsVariableDeclaration(declaration) ||
		tsx.Unreparse(declaration.Initializer()) != value ||
		!ast.IsIdentifier(declaration.Name()) ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		isExported(declaration) {
		return false
	}
	references := coresyntaxast.ReferencesOf(declaration.Name(), context.File.AsNode(), context.Checker)
	return len(references) > 0 && !slices.ContainsFunc(references, func(reference *ast.Node) bool {
		return !overridesSpread(reference, key, acceptsOverride)
	})
}

func isTlsServerCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	if name, _ := secexposure.LibraryFunction(call, context, []string{"node:tls", "tls", "node:https", "https"}); name == "createServer" {
		return true
	}
	name, _ := secexposure.LibraryFunction(call, context, []string{"node:http2", "http2"})
	return name == "createSecureServer"
}

func isServerOptionsArgument(node *ast.Node, context *model.SecurityRuleContext) bool {
	current := outermostOuterExpression(node)
	parent := tsx.Parent(current)
	if parent == nil || !ast.IsCallExpression(parent) {
		return false
	}
	arguments := tsx.Arguments(parent)
	return len(arguments) > 0 && tsx.Unreparse(arguments[0]) == current && isTlsServerCall(parent, context)
}

const (
	tlsRoleNone         = ""
	tlsRoleNoClientCert = "no-client-cert"
	tlsRoleClientCert   = "client-cert"
)

// tlsServerRole returns tlsRoleNoClientCert, tlsRoleClientCert or tlsRoleNone (the TS undefined).
func tlsServerRole(object *ast.Node, context *model.SecurityRuleContext) string {
	isServer := isServerOptionsArgument(object, context)
	if !isServer {
		value := outermostOuterExpression(object)
		declaration := tsx.Parent(value)
		if ast.IsVariableDeclaration(declaration) &&
			tsx.Unreparse(declaration.Initializer()) == value &&
			ast.IsIdentifier(declaration.Name()) &&
			declaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
			!isExported(declaration) {
			references := coresyntaxast.ReferencesOf(declaration.Name(), context.File.AsNode(), context.Checker)
			isServer = len(references) > 0 && !slices.ContainsFunc(references, func(reference *ast.Node) bool {
				return !isServerOptionsArgument(reference, context)
			})
		}
	}
	if !isServer {
		return tlsRoleNone
	}
	requestCert, unknown := coresyntaxast.EffectiveProperty(object, "requestCert", nil, 0)
	if unknown {
		return tlsRoleNone
	}
	if requestCert == nil {
		return tlsRoleNoClientCert
	}
	if !ast.IsPropertyAssignment(requestCert) && !ast.IsShorthandPropertyAssignment(requestCert) {
		return tlsRoleNone
	}
	value := SettingValue(requestCert, context.Checker)
	if value != nil && !*value {
		return tlsRoleNoClientCert
	}
	if value != nil && *value {
		return tlsRoleClientCert
	}
	return tlsRoleNone
}

// CheckTlsProperty expects the property to be a PropertyAssignment or ShorthandPropertyAssignment.
func CheckTlsProperty(property *ast.Node, context *model.SecurityRuleContext) {
	key, ok := secexposure.PropertyKeyName(property.Name())
	if !ok || !verificationOptions[key] {
		return
	}
	if setting := SettingValue(property, context.Checker); setting == nil || *setting || isSetTrueLater(property, key, context.Checker) {
		return
	}
	if isReplacedByEnclosingObject(property, key, context.Checker) || IsOverriddenAtEveryUse(property, key, context, nil) {
		return
	}
	if key == "rejectUnauthorized" {
		role := tlsServerRole(tsx.Parent(property), context)
		if role == tlsRoleNoClientCert {
			return
		}
		if role == tlsRoleClientCert {
			message := tlsServerMessage
			ReportTlsOverride(property, context, &message)
			return
		}
	}
	ReportTlsOverride(property, context, nil)
}

// CheckTlsHostnameVerification expects the agent to be a NewExpression.
func CheckTlsHostnameVerification(agent *ast.Node, context *model.SecurityRuleContext) {
	agentArguments := tsx.Arguments(agent)
	if len(agentArguments) == 0 || !secexposure.FileMentions(context.File, []string{"checkServerIdentity"}) {
		return
	}
	options := ast.SkipOuterExpressions(agentArguments[0], ast.OEKAll)
	if !ast.IsObjectLiteralExpression(options) {
		return
	}
	constructor := secexposure.LibraryInfo(agent, context)
	if constructor == nil || constructor.Module == nil || *constructor.Module != "https" {
		return
	}
	constructorName := constructor.Method
	if constructorName == nil {
		constructorName = constructor.Exported
	}
	if constructorName == nil || *constructorName != "Agent" {
		return
	}
	property, unknown := coresyntaxast.EffectiveProperty(options, "checkServerIdentity", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return
	}
	callback := property
	if ast.IsPropertyAssignment(property) {
		callback = ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)
	}
	if !ast.IsMethodDeclaration(callback) && !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return
	}
	if hasAsyncModifier(callback) {
		return
	}
	if callback.BodyData().AsteriskToken != nil {
		return
	}
	body := securitybindings.BodyOf(callback)
	if body == nil || !ast.IsBlock(body) {
		return
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 || !ast.IsExpressionStatement(statements[0]) || len(statements) > 2 {
		return
	}
	first := statements[0]
	if len(statements) == 2 {
		last := statements[1]
		if !ast.IsReturnStatement(last) || last.Expression() != nil {
			return
		}
	}
	call := ast.SkipOuterExpressions(first.Expression(), ast.OEKAll)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 2 {
		return
	}
	if name, _ := secexposure.LibraryFunction(call, context, []string{"tls"}); name != "checkServerIdentity" {
		return
	}
	reason := ""
	if context.FileContext.UnderNonProductionGuard(agent) {
		reason = "Hostname verifier is ignored outside production."
	}
	context.Report(
		call,
		"tls-verification-disabled",
		"This HTTPS agent discards the built-in hostname verification result. Return the result or handle the verification error so a hostname mismatch is rejected.",
		reason,
		nil,
	)
}

// environmentVariableName: ok is false for the TS undefined.
func environmentVariableNameOf(target *ast.Node) (string, bool) {
	expression := ast.SkipOuterExpressions(target, ast.OEKAll)
	var object *ast.Node
	key := ""
	if ast.IsPropertyAccessExpression(expression) {
		object, key = expression.Expression(), expression.Name().Text()
	} else if ast.IsElementAccessExpression(expression) {
		if argument := expression.AsElementAccessExpression().ArgumentExpression; argument != nil && ast.IsStringLiteralLike(argument) {
			object, key = expression.Expression(), argument.Text()
		}
	}
	if object != nil && textOf(object) == "process.env" {
		return key, true
	}
	return "", false
}

func isZero(node *ast.Node) bool {
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsStringLiteralLike(value) && value.Text() == "0" {
		return true
	}
	if ast.IsNumericLiteral(value) {
		number, ok := jskit.ToNumber(value.Text())
		return ok && number == 0
	}
	return false
}

// CheckTlsAssignment expects the assignment to be a BinaryExpression.
func CheckTlsAssignment(assignment *ast.Node, context *model.SecurityRuleContext) {
	binary := assignment.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	target := ast.SkipOuterExpressions(binary.Left, ast.OEKAll)
	if name, ok := environmentVariableNameOf(target); ok && name == tlsEnvironmentVariable {
		if isZero(binary.Right) {
			ReportTlsOverride(assignment, context, nil)
		}
		return
	}
	if ast.IsPropertyAccessExpression(target) &&
		verificationOptions[target.Name().Text()] &&
		ast.SkipOuterExpressions(binary.Right, ast.OEKAll).Kind == ast.KindFalseKeyword {
		ReportTlsOverride(assignment, context, nil)
	}
}
