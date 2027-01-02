package queryloopsrequest

// A payment SDK call that moves money with no idempotency key can charge,
// capture or refund twice on a retry. Identify the package declaring the
// call, or the import for the untyped legacy PayPal SDK.
import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const paymentRuleID = "payment-missing-idempotency-key"
const payPalLegacyModule = "@paypal/checkout-server-sdk"
const payPalRequestIDHeader = "paypal-request-id"
const retryRisk = "so a retried request after a timeout can"

// The number of arguments a spread passes is the length of a tuple without rest elements.
func spreadLength(spread *ast.Node, typeChecker *checker.Checker) (int, bool) {
	literal := ast.SkipOuterExpressions(spread, ast.OEKAll)
	if ast.IsArrayLiteralExpression(literal) && len(literal.Elements()) == 0 {
		return 0, true
	}
	spreadType := typeChecker.GetTypeAtLocation(spread)
	if !spreadType.IsTupleType() {
		return 0, false
	}
	elements := typeChecker.GetTypeArguments(spreadType)
	// A rest element has no indexed property of its own.
	for index := range elements {
		if typeChecker.GetPropertyOfType(spreadType, strconv.Itoa(index)) == nil {
			return 0, false
		}
	}
	return len(elements), true
}

// A nil element represents an unknown tuple element. A nil slice means a
// spread of unknown length may expand into any position.
func expandedArguments(call *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	expanded := make([]*ast.Node, 0, len(tsx.Arguments(call)))
	for _, argument := range tsx.Arguments(call) {
		argument = tsx.Unreparse(argument)
		if !ast.IsSpreadElement(argument) {
			expanded = append(expanded, argument)
			continue
		}
		length, known := spreadLength(tsx.Unreparse(argument.Expression()), typeChecker)
		if !known {
			return nil
		}
		expanded = append(expanded, make([]*ast.Node, length)...)
	}
	return expanded
}

// A variable or tuple element may carry the key because options are often
// built once and reused. Undefined and null pass no options.
func mayCarry(argument *ast.Node, key string, typeChecker *checker.Checker) bool {
	if argument == nil {
		return true
	}
	if coresyntaxast.StaticNullish(argument, typeChecker) {
		return false
	}
	options := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(options) {
		return true
	}
	set, known := coresyntaxast.IsEffectivelySet(options, key, typeChecker)
	return !known || set
}

func argumentsMayCarry(call *ast.Node, firstIndex int, key string, typeChecker *checker.Checker) bool {
	expanded := expandedArguments(call, typeChecker)
	if expanded == nil {
		return true
	}
	for index := firstIndex; index < len(expanded); index++ {
		if mayCarry(expanded[index], key, typeChecker) {
			return true
		}
	}
	return false
}

// A transfer reversal's params come after the transfer id. With a third
// argument the second argument is params, not options.
func stripeOptionsIndex(call *ast.Node, method string) int {
	arguments := tsx.Arguments(call)
	if method == "createReversal" && len(arguments) > 2 && !slices.ContainsFunc(arguments, ast.IsSpreadElement) {
		return 2
	}
	return 1
}

func checkStripe(call, callee *ast.Node, context *rule.Context) {
	resource := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(resource) {
		return
	}
	method := callee.Name().Text()
	// Stripe rejects a second paymentIntents.confirm/capture or invoices.pay on
	// an object already in the target state.
	switch resource.Name().Text() {
	case "transfers":
		if method != "create" && method != "createReversal" {
			return
		}
	case "paymentIntents", "charges", "refunds", "payouts", "subscriptions", "topups":
		if method != "create" {
			return
		}
	default:
		return
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{"stripe"}) {
		return
	}
	if argumentsMayCarry(call, stripeOptionsIndex(call, method), "idempotencyKey", context.Checker) {
		return
	}
	context.Report(call, paymentRuleID, "`"+resource.Name().Text()+"."+method+"()` moves money without an `idempotencyKey` option, "+retryRisk+" charge, refund or pay out twice. Pass `{ idempotencyKey }` derived from a stable order or attempt id.", "", nil)
}

func checkAdyen(call, callee *ast.Node, context *rule.Context) {
	method := callee.Name().Text()
	// Index of the request options. A second cancel moves no money.
	var optionsIndex int
	switch method {
	case "payments":
		optionsIndex = 1
	case "captureAuthorisedPayment", "refundCapturedPayment":
		optionsIndex = 2
	default:
		return
	}
	argumentCount := len(tsx.Arguments(call))
	if expanded := expandedArguments(call, context.Checker); expanded != nil {
		argumentCount = len(expanded)
	}
	if argumentCount < optionsIndex {
		return
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{"@adyen/api-library"}) {
		return
	}
	if argumentsMayCarry(call, optionsIndex, "idempotencyKey", context.Checker) {
		return
	}
	context.Report(call, paymentRuleID, "Adyen `"+method+"()` moves money without an `idempotencyKey` request option, "+retryRisk+" charge, capture or refund twice. Pass `{ idempotencyKey }` as the request options, derived from a stable order or attempt id.", "", nil)
}

func checkPayPal(call, callee *ast.Node, context *rule.Context) {
	method := callee.Name().Text()
	// Partial captures and refunds can repeat. PayPal rejects a second order capture.
	if (method != "captureAuthorizedPayment" && method != "refundCapturedPayment") || len(tsx.Arguments(call)) == 0 {
		return
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{"@paypal/paypal-server-sdk"}) {
		return
	}
	if argumentsMayCarry(call, 0, "paypalRequestId", context.Checker) {
		return
	}
	context.Report(call, paymentRuleID, "PayPal `"+method+"()` moves money without a `paypalRequestId`, "+retryRisk+" capture or refund twice. Set `paypalRequestId` from a stable order or attempt id.", "", nil)
}

func leftmostIdentifier(expression *ast.Node) *ast.Node {
	current := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for ast.IsPropertyAccessExpression(current) {
		current = ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
	}
	return current
}

// new paypal.payments.CapturesRefundRequest(id) from the legacy SDK.
func legacyMoneyRequestName(initializer *ast.Node, typeChecker *checker.Checker) string {
	if initializer == nil {
		return ""
	}
	created := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	if !ast.IsNewExpression(created) {
		return ""
	}
	constructor := ast.SkipOuterExpressions(created.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(constructor) {
		return ""
	}
	name := constructor.Name().Text()
	if name != "CapturesRefundRequest" && name != "AuthorizationsCaptureRequest" {
		return ""
	}
	origin := securitybindings.ImportedFrom(leftmostIdentifier(constructor), typeChecker)
	if origin == nil || origin.Module != payPalLegacyModule {
		return ""
	}
	return name
}

// A shorthand property (configure({ request })) resolves to the value it reads.
func declarationOfIdentifier(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var symbol *ast.Symbol
	if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(node)
	}
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// const client = new paypal.core.PayPalHttpClient(env) from the legacy SDK.
func isLegacyClient(receiver *ast.Node, typeChecker *checker.Checker) bool {
	client := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	if !ast.IsIdentifier(client) {
		return false
	}
	declaration := declarationOfIdentifier(client, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	created := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if !ast.IsNewExpression(created) {
		return false
	}
	constructor := ast.SkipOuterExpressions(created.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(constructor) || constructor.Name().Text() != "PayPalHttpClient" {
		return false
	}
	origin := securitybindings.ImportedFrom(leftmostIdentifier(constructor), typeChecker)
	return origin != nil && origin.Module == payPalLegacyModule
}

// For the untyped SDK look for a client built from its PayPalHttpClient.
func isSdkExecuteMember(expression *ast.Node, context *rule.Context) bool {
	callee := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "execute" {
		return false
	}
	packages := []string{payPalLegacyModule, "@paypal/paypalhttp", "@types/paypal__checkout-server-sdk", "@types/paypal__paypalhttp"}
	return perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, packages) || isLegacyClient(callee.Expression(), context.Checker)
}

var mayBindKey = rule.NewKey[map[*ast.SourceFile]bool]("queryloopsrequest.may-bind")

// mayBind tells, once per file, whether its text can hold a bind call.
func mayBind(file *ast.SourceFile, typeChecker *checker.Checker) bool {
	files := mayBindKey.InChecker(typeChecker, func() map[*ast.SourceFile]bool { return map[*ast.SourceFile]bool{} })
	binds, known := files[file]
	if !known {
		binds = strings.Contains(file.Text(), "bind") || strings.Contains(file.Text(), "\\u")
		files[file] = binds
	}
	return binds
}

// const execute = client.execute.bind(client).
func isBoundSdkExecute(callee *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(callee) || !mayBind(ast.GetSourceFileOfNode(callee), context.Checker) {
		return false
	}
	declaration := declarationOfIdentifier(callee, context.Checker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	if tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	bound := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if !ast.IsCallExpression(bound) {
		return false
	}
	argumentsPassed := expandedArguments(bound, context.Checker)
	if len(argumentsPassed) != 1 || argumentsPassed[0] == nil {
		return false
	}
	bind := ast.SkipOuterExpressions(bound.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(bind) || bind.Name().Text() != "bind" {
		return false
	}
	member := ast.SkipOuterExpressions(bind.Expression(), ast.OEKAll)
	thisArgument := ast.SkipOuterExpressions(argumentsPassed[0], ast.OEKAll)
	sourceFile := ast.GetSourceFileOfNode(bound)
	return ast.IsPropertyAccessExpression(member) &&
		tsx.Text(sourceFile, thisArgument) == tsx.Text(sourceFile, ast.SkipOuterExpressions(member.Expression(), ast.OEKAll)) &&
		isSdkExecuteMember(member, context)
}

// Project wrappers may set the header before sending, leaving the request unproven.
func isSdkExecute(call *ast.Node, context *rule.Context) bool {
	if len(tsx.Arguments(call)) != 1 {
		return false
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	return isSdkExecuteMember(callee, context) || isBoundSdkExecute(callee, context)
}

// A write to a header other than PayPal-Request-Id.
func isOtherHeaderWrite(headers *ast.Node) bool {
	header := tsx.Parent(headers)
	if !ast.IsPropertyAccessExpression(header) && !ast.IsElementAccessExpression(header) {
		return false
	}
	name, known := coresyntaxast.StaticMemberName(header)
	assignment := tsx.Parent(header)
	return known && jskit.ToLowerCase(name) != payPalRequestIDHeader &&
		ast.IsBinaryExpression(assignment) && tsx.Unreparse(assignment.AsBinaryExpression().Left) == header &&
		assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken
}

func isWrapper(node *ast.Node) bool {
	return ast.IsParenthesizedExpression(node) || ast.IsAsExpression(node) ||
		ast.IsSatisfiesExpression(node) || ast.IsNonNullExpression(node) || ast.IsTypeAssertion(node)
}

// The SDK execute argument, setup calls and writes to other headers cannot set the header.
func isHarmlessReference(reference *ast.Node, context *rule.Context) bool {
	value := reference
	for isWrapper(tsx.Parent(value)) {
		value = tsx.Parent(value)
	}
	parent := tsx.Parent(value)
	if ast.IsCallExpression(parent) {
		arguments := tsx.Arguments(parent)
		return len(arguments) != 0 && tsx.Unreparse(arguments[0]) == value && isSdkExecute(parent, context)
	}
	if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != value {
		return false
	}
	name := parent.Name().Text()
	if name == "headers" {
		return isOtherHeaderWrite(parent)
	}
	call := tsx.Parent(parent)
	return (name == "requestBody" || name == "prefer") && ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == parent
}

// A later use in the same function cannot change the sent request unless a
// loop around the call, but not its declaration, sends it again.
func runsAfter(reference, execute, declaration *ast.Node) bool {
	if reference.Pos() < execute.End() {
		return false
	}
	owner := tsx.FindAncestor(execute, ast.IsFunctionLike)
	if tsx.FindAncestor(reference, ast.IsFunctionLike) != owner {
		return false
	}
	for node := tsx.Parent(execute); node != nil && node != owner; node = tsx.Parent(node) {
		declaredInside := declaration.Pos() >= node.Pos() && declaration.End() <= node.End()
		if ast.IsIterationStatement(node, false) && !declaredInside {
			return false
		}
	}
	return true
}

// A mutation or a helper receiving the request may set its header, so every
// other use before execute leaves the call unproven.
func onlyHarmlessReferences(declaration, execute *ast.Node, context *rule.Context) bool {
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	if scope == nil || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	name := declaration.Name().Text()
	harmless := true
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if !harmless {
			return
		}
		if ast.IsIdentifier(node) && node != declaration.Name() && node.Text() == name && declarationOfIdentifier(node, context.Checker) == declaration {
			harmless = runsAfter(node, execute, declaration) || isHarmlessReference(node, context)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return harmless
}

func checkPayPalLegacy(call *ast.Node, context *rule.Context) {
	if !isSdkExecute(call, context) {
		return
	}
	request := ast.SkipOuterExpressions(tsx.Arguments(call)[0], ast.OEKAll)
	if !ast.IsIdentifier(request) {
		return
	}
	declaration := declarationOfIdentifier(request, context.Checker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return
	}
	parent := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(parent) || parent.Flags&ast.NodeFlagsConst == 0 {
		return
	}
	requestName := legacyMoneyRequestName(declaration.Initializer(), context.Checker)
	if requestName == "" || !onlyHarmlessReferences(declaration, call, context) {
		return
	}
	context.Report(call, paymentRuleID, "PayPal `"+requestName+"` is executed without a `PayPal-Request-Id` header, "+retryRisk+" capture or refund twice. Call `request.payPalRequestId(id)` with a stable order or attempt id before `execute()`.", "", nil)
}

func CheckPaymentIdempotency(call *ast.Node, context *rule.Context) {
	checkPayPalLegacy(call, context)
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) {
		return
	}
	checkStripe(call, callee, context)
	checkAdyen(call, callee, context)
	checkPayPal(call, callee, context)
}
