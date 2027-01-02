package queryloopsrequest

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const httpTimeoutsRule = "http-call-without-timeout"

const handlerCallEvidence = "This call runs inside a request handler, so an upstream that is slow to answer keeps the incoming request waiting as well."

var (
	clientExtensions    = jsre.MustCompile(`\.[jt]sx$`, "i")
	clientOnlyDirectory = jsre.MustCompile(`/client-only/`, "")
	benchmarkFile       = jsre.MustCompile(`\.bench\.[cm]?[jt]sx?$`, "i")
	loopbackUrl         = jsre.MustCompile(`^https?://(?:localhost|127\.0\.0\.1|\[::1\])(?:[:/]|$)`, "i")
	timerDeadline       = jsre.MustCompile(`\b(?:setTimeout|AbortSignal\.timeout)\(`, "")
	clientFiles         = rule.NewKey[bool]("queryloopsrequest.clientFiles")
)

const (
	maxFetchPrototypeDepth = 8
	maxUrlTypeDepth        = 8
)

// The signals beside a call that explain why a missing limit may be fine.
type timeoutEvidence struct {
	raced          bool
	browserOptions bool
	loopbackConfig bool
}

// A URL spelled as a string, template or concatenation, as opposed to a config object.
func isUrlSyntax(argument *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return isUrlSyntax(conditional.WhenTrue) && isUrlSyntax(conditional.WhenFalse)
	}
	return ast.IsStringLiteralLike(value) || ast.IsTemplateExpression(value) ||
		(ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken)
}

// Whether a value of this type may be a URL. Any, unknown and an unconstrained type parameter
// stay reported. The fix builder, which reads syntax only, offers no edit for them.
func mayBeUrlType(value *checker.Type, typeChecker *checker.Checker, depth int) bool {
	if value.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsStringLike) != 0 {
		return true
	}
	if depth >= maxUrlTypeDepth {
		return false
	}
	isMemberUrl := func(member *checker.Type) bool { return mayBeUrlType(member, typeChecker, depth+1) }
	if value.IsUnion() {
		found := false
		for _, member := range value.Types() {
			if member.Flags()&(checker.TypeFlagsUndefined|checker.TypeFlagsNull) != 0 {
				continue
			}
			if !isMemberUrl(member) {
				return false
			}
			found = true
		}
		return found
	}
	if value.Flags()&checker.TypeFlagsIntersection != 0 {
		for _, member := range value.Types() {
			if isMemberUrl(member) {
				return true
			}
		}
		return false
	}
	if value.Flags()&checker.TypeFlagsTypeParameter == 0 {
		return false
	}
	symbol := value.Symbol()
	if symbol == nil || len(symbol.Declarations) == 0 || !ast.IsTypeParameterDeclaration(symbol.Declarations[0]) {
		return true
	}
	constraint := symbol.Declarations[0].AsTypeParameterDeclaration().Constraint
	return constraint == nil || isMemberUrl(typeChecker.GetTypeAtLocation(constraint))
}

func fetchDescription(callee *ast.Node) *model.HttpCallDescription {
	return &model.HttpCallDescription{Library: model.HttpLibraryFetch, Receiver: callee, OptionsIndex: 1, LimitKeys: []string{"signal"}, LimitProperty: "signal"}
}

// DescribeCall identifies which argument holds the options and which keys count as a limit.
func DescribeCall(call *ast.Node, isAxiosReceiver func(receiver *ast.Node) bool, isUrl func(argument *ast.Node) bool) *model.HttpCallDescription {
	if isAxiosReceiver == nil {
		isAxiosReceiver = func(receiver *ast.Node) bool { return receiver.Text() == "axios" }
	}
	if isUrl == nil {
		isUrl = isUrlSyntax
	}
	return describeClientCall(call, func(receiver *ast.Node) bool {
		return ast.IsIdentifier(receiver) && isAxiosReceiver(receiver)
	}, isUrl)
}

// A tracked factory can also identify its own private field by node identity.
func describeClientCall(call *ast.Node, isAxiosReceiver func(*ast.Node) bool, isUrl func(*ast.Node) bool) *model.HttpCallDescription {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsIdentifier(callee) && callee.Text() == "fetch" {
		return fetchDescription(callee)
	}
	receiver := callee
	optionsIndex := 1
	if isAxiosReceiver(callee) {
		arguments := tsx.Arguments(call)
		// axios(config) and axios(url, config): a lone argument is the config unless it is a URL.
		if len(arguments) > 0 {
			first := tsx.Unreparse(arguments[0])
			if ast.IsObjectLiteralExpression(sharedmisc.UnwrapExpression(first)) || (len(arguments) == 1 && !isUrl(first)) {
				optionsIndex = 0
			}
		}
	} else if ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee) {
		method, _ := coresyntaxast.StaticMemberName(callee)
		receiver = sharedmisc.UnwrapExpression(callee.Expression())
		switch method {
		case "fetch":
			if ast.IsIdentifier(receiver) && receiver.Text() == "globalThis" {
				return fetchDescription(callee)
			}
			return nil
		case "get", "delete", "head", "options":
			optionsIndex = 1
		case "request":
			optionsIndex = 0
		case "post", "put", "patch":
			optionsIndex = 2
		default:
			return nil
		}
		if !isAxiosReceiver(receiver) {
			return nil
		}
	} else {
		return nil
	}
	return &model.HttpCallDescription{Library: model.HttpLibraryAxios, Receiver: receiver, OptionsIndex: optionsIndex, LimitKeys: []string{"timeout", "signal"}, LimitProperty: "timeout"}
}

func importsClientModule(sourceFile *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if !ast.IsStringLiteral(declaration.ModuleSpecifier) {
			continue
		}
		specifier := declaration.ModuleSpecifier.Text()
		if specifier == "client-only" {
			return true
		}
		clause := declaration.ImportClause
		reactQuery := specifier == "@tanstack/react-query" || specifier == "react-query"
		if (specifier != "react" && !reactQuery) || clause == nil || clause.IsTypeOnly() {
			continue
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		// React forbids hooks in server components, so a module that imports one renders in the browser.
		for _, element := range bindings.AsNamedImports().Elements.Nodes {
			if element.IsTypeOnly() {
				continue
			}
			name := element.AsImportSpecifier().PropertyName
			if name == nil {
				name = element.Name()
			}
			if isClientHook(name.Text(), reactQuery) {
				return true
			}
		}
	}
	return false
}

func isClientHook(name string, reactQuery bool) bool {
	if reactQuery {
		// Mutation hooks run in a component. QueryClient itself can also run on the server.
		return name == "useMutation"
	}
	switch name {
	case "useState", "useEffect", "useLayoutEffect", "useCallback", "useRef", "useMemo", "useReducer", "useContext", "useTransition":
		return true
	}
	return false
}

func isImmediatelyInvoked(node *ast.Node) bool {
	expression := node
	for ast.IsParenthesizedExpression(tsx.Parent(expression)) {
		expression = tsx.Parent(expression)
	}
	parent := tsx.Parent(expression)
	return ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == expression
}

// Unguarded window.x or document.x while the module loads throws in Node, so the file only runs in a browser.
func readsBrowserGlobalOnLoad(sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return isImmediatelyInvoked(node) && node.Body() != nil && visit(tsx.Unreparse(node.Body()))
		}
		switch node.Kind {
		case ast.KindIfStatement, ast.KindConditionalExpression, ast.KindTryStatement, ast.KindTypeOfExpression:
			return false
		case ast.KindBinaryExpression:
			operator := node.AsBinaryExpression().OperatorToken.Kind
			if operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
				return false
			}
		case ast.KindPropertyAccessExpression:
			expression := tsx.Unreparse(node.Expression())
			if ast.IsIdentifier(expression) && (expression.Text() == "window" || expression.Text() == "document") && coresyntaxast.IsUnshadowedGlobal(expression, expression.Text(), typeChecker) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if visit(statement) {
			return true
		}
	}
	return false
}

// Restrict the exemption to the inline callback. A shared module may also export server functions.
func inBrowserCallback(node *ast.Node, typeChecker *checker.Checker) bool {
	for callback := tsx.Parent(node); callback != nil; callback = tsx.Parent(callback) {
		if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
			continue
		}
		call := tsx.Parent(callback)
		if call == nil || !ast.IsCallExpression(call) {
			continue
		}
		callee := sharedmisc.UnwrapExpression(call.Expression())
		method, ok := coresyntaxast.StaticMemberName(callee)
		if !ok {
			continue
		}
		receiver := sharedmisc.UnwrapExpression(callee.Expression())
		args := tsx.Arguments(call)
		switch method {
		case "addEventListener":
			if len(args) > 1 && args[1] == callback && (coresyntaxast.IsUnshadowedGlobal(receiver, "window", typeChecker) ||
				coresyntaxast.IsUnshadowedGlobal(receiver, "document", typeChecker)) {
				return true
			}
		case "forEach":
			if len(args) > 0 && args[0] == callback && isDocumentQuery(receiver, typeChecker) {
				return true
			}
		case "call":
			if name, _ := coresyntaxast.StaticMemberName(receiver); name == "forEach" && len(args) > 1 &&
				args[1] == callback && isDocumentQuery(sharedmisc.UnwrapExpression(args[0]), typeChecker) {
				return true
			}
		}
	}
	return false
}

func isDocumentQuery(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(node.Expression())
	method, _ := coresyntaxast.StaticMemberName(callee)
	return method == "querySelectorAll" && coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "document", typeChecker)
}

// Browser code and test files talk to their own servers. A missing timeout there is not a server hazard.
func isTestFile(sourceFile *ast.SourceFile, context *rule.Context) bool {
	fileName := sourceFile.FileName()
	if benchmarkFile.Test(fileName) {
		return true
	}
	// Test helpers can live in their own workspace, outside the package-relative test path.
	if strings.Contains(fileName, "test-helpers") {
		relative := requestnode.RootRelativePath(context.FS(), fileName)
		if strings.Contains("/"+relative, "/test-helpers/") {
			return true
		}
	}
	return sharedmisc.TestPathKindInProjectOf(context, fileName, func(file string) string {
		return requestnode.TestRelativePath(context.FS(), file)
	}) != sharedmisc.TestPathNone
}

func isClientFile(sourceFile *ast.SourceFile, context *rule.Context) bool {
	return clientFiles.InFile(context, func() bool {
		fileName := system.NormalizeSlashes(sourceFile.FileName())
		return isTestFile(sourceFile, context) || clientExtensions.Test(fileName) || clientOnlyDirectory.Test(fileName) || sharedmisc.HasUseClientDirective(sourceFile) ||
			importsClientModule(sourceFile) || readsBrowserGlobalOnLoad(sourceFile, context.Checker)
	})
}

// IsGlobalFetch accepts lib.dom, undici or an ambient declaration, excluding a project function named fetch.
func IsGlobalFetch(callee *ast.Node, context *rule.Context) bool {
	if method, _ := coresyntaxast.StaticMemberName(callee); method == "fetch" {
		return coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "globalThis", context.Checker)
	}
	return coresyntaxast.IsUnshadowedGlobal(callee, "fetch", context.Checker)
}

// A project may declare its own global fetch, such as a cache lookup by id. No Fetch call takes these as its URL.
func isNonUrlPrimitive(argument *ast.Node, typeChecker *checker.Checker) bool {
	const nonUrlFlags = checker.TypeFlagsNumberLike | checker.TypeFlagsBigIntLike | checker.TypeFlagsBooleanLike
	value := typeChecker.GetTypeAtLocation(argument)
	if !value.IsUnion() {
		return value.Flags()&nonUrlFlags != 0
	}
	for _, member := range value.Types() {
		if member.Flags()&nonUrlFlags == 0 {
			return false
		}
	}
	return true
}

func startsRootRelative(text string) bool {
	return strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "//")
}

// Node's fetch rejects a URL without an origin, so fetch('/api/x') only ever runs in a browser.
// A const still being resolved is false, which stops a const that refers to itself.
func isRootRelativeUrl(argument *ast.Node, typeChecker *checker.Checker, known map[*ast.Node]bool) bool {
	url := sharedmisc.UnwrapExpression(argument)
	if ast.IsIdentifier(url) {
		url = sharedmisc.ConstInitializer(url, typeChecker)
	}
	if url == nil {
		return false
	}
	if answer, found := known[url]; found {
		return answer
	}
	known[url] = false
	relative := false
	switch url.Kind {
	case ast.KindConditionalExpression:
		conditional := url.AsConditionalExpression()
		relative = isRootRelativeUrl(conditional.WhenTrue, typeChecker, known) && isRootRelativeUrl(conditional.WhenFalse, typeChecker, known)
	case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral:
		relative = startsRootRelative(url.Text())
	case ast.KindTemplateExpression:
		relative = startsRootRelative(url.AsTemplateExpression().Head.Text())
	}
	known[url] = relative
	return relative
}

func isRequestObject(argument *ast.Node, context *rule.Context) bool {
	symbol := context.Checker.GetTypeAtLocation(argument).Symbol()
	return symbol != nil && symbol.Name == "Request"
}

// A later spread of anything but a literal, or a dynamic computed key, could supply a limit.
func literalLacksLimit(literal *ast.Node, limitKeys []string) bool {
	for _, key := range limitKeys {
		if property, unknown := coresyntaxast.EffectiveProperty(literal, key, nil, 0); property != nil || unknown {
			return false
		}
	}
	return true
}

func mayInheritFetchSignal(literal *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if property, unknown := coresyntaxast.EffectiveProperty(literal, "signal", nil, 0); property != nil || unknown {
		return false
	}
	for _, property := range literal.Properties() {
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			continue
		}
		if name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil); name != "__proto__" {
			continue
		}
		prototype := sharedmisc.UnwrapExpression(property.Initializer())
		if prototype.Kind == ast.KindNullKeyword {
			return false
		}
		if depth >= maxFetchPrototypeDepth || !ast.IsObjectLiteralExpression(prototype) {
			return true
		}
		set, known := coresyntaxast.IsEffectivelySet(prototype, "signal", typeChecker)
		return !known || set || mayInheritFetchSignal(prototype, typeChecker, depth+1)
	}
	return false
}

func lacksFetchSignal(literal *ast.Node, typeChecker *checker.Checker) bool {
	set, known := coresyntaxast.IsEffectivelySet(literal, "signal", typeChecker)
	return known && !set && !mayInheritFetchSignal(literal, typeChecker, 0)
}

// A spread of a helper parameter cannot supply a signal when every caller omits it.
func spreadsOmitSignal(literal *ast.Node, typeChecker *checker.Checker) bool {
	for _, property := range literal.Properties() {
		if !ast.IsSpreadAssignment(property) {
			name, known := coresyntaxast.StaticPropertyName(property.Name(), typeChecker)
			if !known || name == "signal" {
				return false
			}
			continue
		}
		spread := sharedmisc.UnwrapExpression(property.Expression())
		// A literal spread is judged by isEffectivelySet, which also guards the getters it runs.
		if ast.IsObjectLiteralExpression(spread) || !requestsql.CallersOmitSignal(spread, typeChecker, func(options *ast.Node) bool {
			return lacksFetchSignal(options, typeChecker)
		}) {
			return false
		}
	}
	return true
}

// UnchangedOptionsLiteral returns a const options object, unless the file may write or delete a limit property.
func UnchangedOptionsLiteral(identifier *ast.Node, limitKeys []string, checker *checker.Checker) *ast.Node {
	literal := sharedmisc.ConstInitializer(identifier, checker)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) || ast.GetSourceFileOfNode(literal) != ast.GetSourceFileOfNode(identifier) {
		return nil
	}
	var truthyKeys []string
	for _, key := range limitKeys {
		property, unknown := coresyntaxast.EffectiveProperty(literal, key, nil, 0)
		if property == nil || unknown || tsx.Parent(property) != literal || !ast.IsPropertyAssignment(property) || !coresyntaxast.StaticFalsy(tsx.Unreparse(property.Initializer()), checker) {
			truthyKeys = append(truthyKeys, key)
		}
	}
	if requestnode.MayWriteLimit(literal, identifier, limitKeys, truthyKeys, checker) {
		return nil
	}
	return literal
}

// Fetch options that only the browser acts on. Node's fetch ignores them.
func hasBrowserOnlyOption(literal *ast.Node) bool {
	for _, property := range literal.Properties() {
		key, _ := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if key == "mode" || key == "credentials" {
			return true
		}
	}
	return false
}

// The array element a call belongs to, looking through .catch() / .then() chains and await.
func raceElement(call *ast.Node) *ast.Node {
	element := call
	for {
		parent := tsx.Parent(element)
		if !ast.IsParenthesizedExpression(parent) && !ast.IsAwaitExpression(parent) &&
			!((ast.IsPropertyAccessExpression(parent) || ast.IsCallExpression(parent)) && tsx.Unreparse(parent.Expression()) == element) {
			return element
		}
		element = parent
	}
}

func hasTimerDeadline(expression *ast.Node, typeChecker *checker.Checker) bool {
	if timerDeadline.Test(tsx.Text(ast.GetSourceFileOfNode(expression), expression)) {
		return true
	}
	if typeChecker == nil {
		return false
	}
	unwrapped := sharedmisc.UnwrapExpression(expression)
	if !ast.IsIdentifier(unwrapped) {
		return false
	}
	initializer := sharedmisc.ConstInitializer(unwrapped, typeChecker)
	return initializer != nil && timerDeadline.Test(tsx.Text(ast.GetSourceFileOfNode(initializer), initializer))
}

// Promise.race([fetch(url), delay]) stops waiting on its own deadline.
func isRacedAgainstTimer(call *ast.Node, typeChecker *checker.Checker) bool {
	element := raceElement(call)
	list := tsx.Parent(element)
	race := tsx.Parent(list)
	if !ast.IsArrayLiteralExpression(list) || !ast.IsCallExpression(race) {
		return false
	}
	access := tsx.Unreparse(race.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return false
	}
	expression := tsx.Unreparse(access.Expression())
	if !ast.IsIdentifier(expression) || expression.Text() != "Promise" || access.Name().Text() != "race" {
		return false
	}
	for _, sibling := range list.Elements() {
		sibling = tsx.Unreparse(sibling)
		if sibling != element && hasTimerDeadline(sibling, typeChecker) {
			return true
		}
	}
	return false
}

func firstUrlText(call *ast.Node) string {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return ""
	}
	url := sharedmisc.UnwrapExpression(arguments[0])
	if ast.IsStringLiteralLike(url) {
		return url.Text()
	}
	if ast.IsTemplateExpression(url) {
		return url.AsTemplateExpression().Head.Text()
	}
	return ""
}

func contextualReason(call *ast.Node, evidence timeoutEvidence, context *rule.Context) string {
	switch {
	case runsAsScript(call, context):
		return "Runs in a script or release tool rather than a request path; assess only if it shares a process with request handling."
	case evidence.raced:
		return "The surrounding Promise.race stops the caller waiting, but the request itself is not aborted and keeps its socket until the upstream answers."
	case evidence.browserOptions:
		return "The fetch options (mode or credentials) suggest browser code, though Node accepts them; assess only if this also runs on a server."
	case evidence.loopbackConfig || loopbackUrl.Test(firstUrlText(call)):
		return "Calls a service on this machine (loopback address); assess only if that service can hang."
	}
	return ""
}

// Keep every shape explicitRemoteURL can prove, including const aliases and
// templates whose first substitution supplies the origin.
func possibleRemoteURL(argument *ast.Node) bool {
	url := sharedmisc.UnwrapExpression(argument)
	if ast.IsObjectLiteralExpression(url) {
		return axiosLiteralURL(url) != nil
	}
	return ast.IsIdentifier(url) || ast.IsTemplateExpression(url) || ast.IsPropertyAccessExpression(url) || ast.IsNewExpression(url) ||
		(ast.IsStringLiteralLike(url) && strings.Contains(url.Text(), "://"))
}

func HttpTimeoutsCheck(node *ast.Node, context *rule.Context) {
	proofOnly := context.Scan.ProofOnly(httpTimeoutsRule)
	arguments := tsx.Arguments(node)
	// Avoid resolving every awaited helper's imports and types when its
	// arguments cannot establish a remote request.
	if len(arguments) == 0 || (proofOnly && (!possibleRemoteURL(arguments[0]) || awaitedRequest(node, context) == nil)) {
		return
	}
	target := DescribeCall(node, func(receiver *ast.Node) bool {
		return receiver.Text() == "axios" || requestsql.ImportsDefaultAxios(receiver, context.Checker)
	}, func(argument *ast.Node) bool {
		return isUrlSyntax(argument) || mayBeUrlType(context.Checker.GetTypeAtLocation(argument), context.Checker, 0)
	})
	if target == nil || (proofOnly && !directRequest(node, target, context)) {
		return
	}
	sourceFile := ast.GetSourceFileOfNode(node)
	for _, argument := range arguments {
		if ast.IsSpreadElement(tsx.Unreparse(argument)) {
			return
		}
	}
	// A loader or route handler runs on the server even when its module also renders components.
	serverCode := requestsql.RunsOnServerInJsxFile(node)
	if (serverCode && isTestFile(sourceFile, context)) || (!serverCode && isClientFile(sourceFile, context)) {
		return
	}
	runtime := sharedmisc.ClassifyExecutionContextOf(context, sourceFile, context.Program.TS).Runtime
	fetch := target.Library == model.HttpLibraryFetch
	if fetch && !serverCode && (runtime == sharedmisc.RuntimeBrowser || inBrowserCallback(node, context.Checker)) {
		return
	}
	evidence := timeoutEvidence{}
	if fetch {
		first := tsx.Unreparse(arguments[0])
		if !IsGlobalFetch(target.Receiver, context) || isRequestObject(first, context) {
			return
		}
		if isRootRelativeUrl(first, context.Checker, make(map[*ast.Node]bool)) || isNonUrlPrimitive(first, context.Checker) {
			return
		}
		evidence.raced = isRacedAgainstTimer(node, context.Checker)
	} else if !requestsql.IsDefaultAxios(target.Receiver, context) || requestsql.HasPriorAxiosTimeout(node, target.Receiver, context.Checker) {
		return
	}
	if literal := requestConfig(node, target, context.Checker); literal != nil {
		if ast.IsIdentifier(literal) {
			literal = UnchangedOptionsLiteral(literal, target.LimitKeys, context.Checker)
		}
		if literal == nil || !ast.IsObjectLiteralExpression(literal) {
			return
		}
		allUnset := true
		for _, key := range target.LimitKeys {
			if set, known := coresyntaxast.IsEffectivelySet(literal, key, context.Checker); !known || set {
				allUnset = false
				break
			}
		}
		if !allUnset && !(fetch && spreadsOmitSignal(literal, context.Checker)) {
			return
		}
		if fetch && mayInheritFetchSignal(literal, context.Checker, 0) {
			return
		}
		evidence.browserOptions = fetch && hasBrowserOnlyOption(literal)
		if !fetch && target.OptionsIndex == 0 {
			if url := axiosLiteralURL(literal); url != nil {
				evidence.loopbackConfig = loopbackUrl.Test(url.Text())
			}
		}
	}
	reason := contextualReason(node, evidence, context)
	var details *rule.Object
	if reason == "" {
		if confirmation := deadlineEvidence(node, target, runtime, context); confirmation != "" {
			details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", confirmation)
		}
	}
	context.Report(node, httpTimeoutsRule, httpTimeoutsMessage(target), reason, details)
}

func isAwsSdkClient(node *ast.Node, context *rule.Context) bool {
	signature := context.Checker.GetResolvedSignature(node)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	filename := system.NormalizeSlashes(ast.GetSourceFileOfNode(signature.Declaration()).FileName())
	return strings.Contains(filename, "/node_modules/@aws-sdk/client-")
}

func isPrivateMember(member *ast.Node) bool {
	return ast.IsPrivateIdentifier(member.Name()) || tsx.HasModifier(member, ast.KindPrivateKeyword)
}

// Every use of the private field this.<name> within its class.
func privateFieldUses(classNode *ast.Node, name string) []*ast.Node {
	file := ast.GetSourceFileOfNode(classNode)
	var member *ast.Node
	for _, candidate := range classNode.Members() {
		if ast.IsPropertyDeclaration(candidate) && tsx.Text(file, candidate.Name()) == name {
			member = candidate
			break
		}
	}
	if member == nil || !isPrivateMember(member) {
		return nil
	}
	uses := []*ast.Node{}
	tsx.ForEachDescendant(classNode, func(node *ast.Node) {
		if ast.IsPropertyAccessExpression(node) && tsx.Unreparse(node.Expression()).Kind == ast.KindThisKeyword &&
			tsx.Text(file, node.Name()) == name && tsx.FindAncestor(node, ast.IsClassLike) == classNode {
			uses = append(uses, node)
		}
	})
	return uses
}

// Every use of a non-exported const in its file.
func constUses(declaration *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	list := tsx.Parent(declaration)
	statement := tsx.Parent(list)
	if list.Flags&ast.NodeFlagsConst == 0 || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	if ast.IsVariableStatement(statement) && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
		return nil
	}
	return requestnode.BindingUses(declaration, typeChecker)
}

// The uses of the variable or private field that holds this client, when every one of them is visible here.
func clientUses(node *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	expression := node
	for ast.IsParenthesizedExpression(tsx.Parent(expression)) {
		expression = tsx.Parent(expression)
	}
	holder := tsx.Parent(expression)
	if ast.IsVariableDeclaration(holder) && tsx.Unreparse(holder.Initializer()) == expression {
		return constUses(holder, typeChecker)
	}
	classNode := tsx.FindAncestor(holder, ast.IsClassLike)
	if classNode == nil {
		return nil
	}
	file := ast.GetSourceFileOfNode(classNode)
	if ast.IsPropertyDeclaration(holder) && tsx.Unreparse(holder.Initializer()) == expression {
		return privateFieldUses(classNode, tsx.Text(file, holder.Name()))
	}
	if !ast.IsBinaryExpression(holder) {
		return nil
	}
	assignment := holder.AsBinaryExpression()
	left := tsx.Unreparse(assignment.Left)
	if assignment.OperatorToken.Kind != ast.KindEqualsToken || tsx.Unreparse(assignment.Right) != expression ||
		!ast.IsPropertyAccessExpression(left) || tsx.Unreparse(left.Expression()).Kind != ast.KindThisKeyword {
		return nil
	}
	uses := privateFieldUses(classNode, tsx.Text(file, left.Name()))
	filtered := uses[:0]
	for _, use := range uses {
		if use != left {
			filtered = append(filtered, use)
		}
	}
	return filtered
}

// client.send(command, { abortSignal }) sets its own deadline.
func isLimitedSend(use *ast.Node) bool {
	access := tsx.Parent(use)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != use || access.Name().Text() != "send" {
		return false
	}
	call := tsx.Parent(access)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return false
	}
	options := sharedmisc.UnwrapExpression(arguments[1])
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil); name == "abortSignal" {
			return true
		}
	}
	return false
}

// Uses that make no request: a presence check, or presigning a URL locally.
func isOfflineUse(use *ast.Node) bool {
	parent := tsx.Parent(use)
	if ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return true
	}
	if ast.IsIfStatement(parent) && tsx.Unreparse(parent.Expression()) == use {
		return true
	}
	if !ast.IsCallExpression(parent) {
		return false
	}
	arguments := tsx.Arguments(parent)
	callee := tsx.Unreparse(parent.Expression())
	return len(arguments) > 0 && tsx.Unreparse(arguments[0]) == use && ast.IsIdentifier(callee) && callee.Text() == "getSignedUrl"
}

func everySendHasDeadline(node *ast.Node, typeChecker *checker.Checker) bool {
	uses := clientUses(node, typeChecker)
	if uses == nil {
		return false
	}
	sends := make(map[*ast.Node]bool)
	for _, use := range uses {
		if isLimitedSend(use) {
			sends[use] = true
		}
	}
	if len(sends) == 0 {
		return false
	}
	for _, use := range uses {
		if !sends[use] && !isOfflineUse(use) {
			return false
		}
	}
	return true
}

// AWS SDK v3 clients default to no request or connection timeout, so a hung endpoint holds the caller.
func CheckAwsClient(node *ast.Node, context *rule.Context) {
	if context.Scan.ProofOnly(httpTimeoutsRule) {
		return
	}
	callee := tsx.Unreparse(node.Expression())
	name := callee
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	} else if !ast.IsIdentifier(callee) {
		return
	}
	if !strings.HasSuffix(name.Text(), "Client") || isClientFile(ast.GetSourceFileOfNode(node), context) {
		return
	}
	if arguments := tsx.Arguments(node); len(arguments) > 0 {
		literal := sharedmisc.UnwrapExpression(arguments[0])
		if !ast.IsObjectLiteralExpression(literal) || !literalLacksLimit(literal, []string{"requestHandler"}) {
			return
		}
	}
	if !isAwsSdkClient(node, context) || everySendHasDeadline(node, context.Checker) {
		return
	}
	context.Report(node, httpTimeoutsRule,
		"`new "+name.Text()+"()` has no `requestHandler` timeouts, and AWS SDK v3 waits indefinitely by default, so a slow or hung endpoint holds every request that calls it and can exhaust the server's sockets. "+
			"Pass `requestHandler: { requestTimeout: 30_000, connectionTimeout: 5_000 }` (pick limits that fit the largest expected transfer).", "", nil)
}

func httpTimeoutsMessage(target *model.HttpCallDescription) string {
	if target.Library == model.HttpLibraryFetch {
		return "`fetch()` has no overall timeout (Node waits up to 5 minutes for response headers and again between body chunks, the undici defaults), " +
			"so a slow or hung upstream holds this request (and its socket) for that long, and a few stuck upstream calls can exhaust the server. Pass `signal: AbortSignal.timeout(10_000)` " +
			"(pick a limit that fits this API) and handle the resulting `TimeoutError`. Skip it only for streams that are meant to stay open."
	}
	return "`axios` call has no timeout (axios waits forever by default), so a slow or hung upstream holds this request " +
		"(and its socket) indefinitely, and a few stuck calls can exhaust the server. Pass `timeout: 10_000` " +
		"(pick a limit that fits this API) or set it once with `axios.create({ timeout })`. Skip it only for long-lived streams."
}
