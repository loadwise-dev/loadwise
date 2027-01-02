package asyncasync

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const floatingPromiseRule = "floating-promise"
const nullishFlags = checker.TypeFlagsNull | checker.TypeFlagsUndefined

var chainMethods = jskit.SetOf("then", "catch", "finally")
var fsPromiseMethods = jskit.SetOf(
	"access",
	"appendFile",
	"chmod",
	"chown",
	"copyFile",
	"cp",
	"lchmod",
	"lchown",
	"link",
	"lstat",
	"lutimes",
	"mkdir",
	"mkdtemp",
	"mkdtempDisposable",
	"open",
	"opendir",
	"readdir",
	"readFile",
	"readlink",
	"realpath",
	"rename",
	"rm",
	"rmdir",
	"stat",
	"statfs",
	"symlink",
	"truncate",
	"unlink",
	"utimes",
	"writeFile",
)

// `fs-extra/esm` is the documented ESM entry point for the fs-extra-only helpers.
var fsExtraModules = jskit.SetOf("fs-extra", "fs-extra/esm")
var fsExtraPromiseMethods = func() map[string]bool {
	methods := jskit.SetOf(
		"copy",
		"createFile",
		"createLink",
		"createSymlink",
		"emptyDir",
		"emptydir",
		"ensureDir",
		"ensureFile",
		"ensureLink",
		"ensureSymlink",
		"mkdirp",
		"mkdirs",
		"move",
		"outputFile",
		"outputJson",
		"outputJSON",
		"pathExists",
		"readJson",
		"readJSON",
		"remove",
		"writeJson",
		"writeJSON",
	)
	for method := range fsPromiseMethods {
		methods[method] = true
	}
	return methods
}()

// `pubsub.publish(...)` / `eventBus.emit(...)` fan an event out to subscribers; callers
// deliberately do not wait on it.
var eventPublishMethods = jskit.SetOf("publish", "emit", "emitAsync", "dispatch")
var eventBusReceiverName = jsre.MustCompile(`pub-?sub|event-?bus|event-?emitter|message-?bus`, "i")
var javaScriptFile = jsre.MustCompile(`\.[cm]?jsx?$`, "i")

func hasThenMethod(typeChecker *checker.Checker, typ *checker.Type) bool {
	then := typeChecker.GetPropertyOfType(typ, "then")
	if then == nil {
		return false
	}
	for _, declaration := range then.Declarations {
		if declaration.Kind == ast.KindMethodSignature || declaration.Kind == ast.KindMethodDeclaration {
			return true
		}
	}
	return false
}

// Promise, PromiseLike, ORM query promises and custom thenables; `any` has no `then` and stays
// quiet.
func isThenable(typeChecker *checker.Checker, typ *checker.Type) bool {
	if !typ.IsUnion() {
		return hasThenMethod(typeChecker, typ)
	}
	count := 0
	for _, member := range typ.Types() {
		if member.Flags()&(nullishFlags|checker.TypeFlagsVoid) != 0 {
			continue
		}
		count++
		if !hasThenMethod(typeChecker, member) {
			return false
		}
	}
	return count > 0
}

func hasRejectionHandler(call *ast.Node, handlerIndex int, context *rule.Context) bool {
	handler := argumentAt(call, handlerIndex)
	if handler == nil {
		return false
	}
	if argumentAt(call, 0).Kind == ast.KindSpreadElement || handler.Kind == ast.KindSpreadElement {
		return true
	}
	value := skipOuterExpressions(handler)
	if value.Kind == ast.KindNullKeyword || value.Kind == ast.KindVoidExpression {
		return false
	}
	return possiblyCallable(context.Checker.GetTypeAtLocation(value), context)
}

// A handler on an earlier promise cannot catch a failure created by a later callback.
func canStartRejection(call *ast.Node, context *rule.Context) bool {
	if !hasRejectionHandler(call, 0, context) {
		return false
	}
	callback := skipOuterExpressions(argumentAt(call, 0))
	if !isArrowOrFunctionExpression(callback) {
		return true
	}
	for _, parameter := range tsx.Parameters(callback) {
		if parameter.Initializer() != nil || parameter.Name().Kind != ast.KindIdentifier {
			return true
		}
	}
	if body := callback.Body(); body.Kind == ast.KindBlock {
		return escapesGuard(body, context, true)
	}
	return !relcore.PrimitiveValue(callback.Body(), context.Checker)
}

func rejectionHandled(call *ast.Node, context *rule.Context) bool {
	for current := call; current.Kind == ast.KindCallExpression; {
		callee := coresyntaxast.SkipParentheses(expressionOf(current))
		method, _ := coresyntaxast.StaticMemberName(callee)
		if !chainMethods[method] {
			return false
		}
		if method == "catch" && hasRejectionHandler(current, 0, context) {
			return handlesRejection(argumentAt(current, 0), context, nil)
		}
		if method == "then" && hasRejectionHandler(current, 1, context) {
			// The two callbacks are siblings. A rejection created by either is
			// forwarded to the next link, never to the other callback.
			return handlesRejection(argumentAt(current, 1), context, nil) &&
				(!hasRejectionHandler(current, 0, context) || handlesRejection(argumentAt(current, 0), context, nil))
		}
		if method != "catch" && canStartRejection(current, context) {
			return false
		}
		current = coresyntaxast.SkipParentheses(expressionOf(callee))
	}
	return false
}

// A builder method that returns its own receiver type (supertest `.set()`, query-builder
// `.leftJoin()`) mutates the builder in place; the promise only matters once the builder itself is
// awaited.
func returnsReceiverType(call *ast.Node, context *rule.Context) bool {
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	if method, known := coresyntaxast.StaticMemberName(callee); !known || chainMethods[method] {
		return false
	}
	resultSymbol := context.Checker.GetTypeAtLocation(call).Symbol()
	return resultSymbol != nil && resultSymbol == context.Checker.GetTypeAtLocation(expressionOf(callee)).Symbol()
}

// A plain callback passed to `forEach` runs inside the function that calls `forEach`, so a promise it drops is
// judged by that function: `emails.forEach((email) => { send(email); })` in an async function floats `send()`.
// A generator callback's body never runs, since `forEach` only creates the generator. A `forEach` that project or
// package code declares may store the callback for later, so only the standard one (or an untyped call) counts.
func isForEachCallback(owner *ast.Node, context *rule.Context) bool {
	call := tsx.Parent(owner)
	if !(owner.Kind == ast.KindArrowFunction || (owner.Kind == ast.KindFunctionExpression && !hasAsteriskToken(owner))) ||
		coresyntaxast.IsAsyncFunction(owner) ||
		call == nil || call.Kind != ast.KindCallExpression ||
		argumentAt(call, 0) != owner {
		return false
	}
	name, ok := coresyntaxast.CalleeName(call, coresyntaxast.SkipParentheses)
	return ok && name == "forEach" && !declaredOutsideDefaultLibrary(call, context)
}

func declaredOutsideDefaultLibrary(call *ast.Node, context *rule.Context) bool {
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	name := callee
	if callee.Kind == ast.KindPropertyAccessExpression {
		name = callee.Name()
	}
	symbol := context.Checker.GetSymbolAtLocation(name)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

func runsInAsyncOrHandler(node *ast.Node, context *rule.Context) bool {
	owner := tsx.FindAncestor(node, ast.IsFunctionLike)
	for owner != nil && isForEachCallback(owner, context) {
		owner = tsx.FindAncestor(tsx.Parent(owner), ast.IsFunctionLike)
	}
	return owner != nil && (coresyntaxast.IsAsyncFunction(owner) || requestsources.IsRequestHandler(owner))
}

func isStatement(call *ast.Node) bool {
	expression := call
	for parent := tsx.Parent(expression); parent != nil && parent.Kind == ast.KindParenthesizedExpression; parent = tsx.Parent(expression) {
		expression = parent
	}
	parent := tsx.Parent(expression)
	return parent != nil && parent.Kind == ast.KindExpressionStatement
}

func awaitsInside(callback *ast.Node) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found || (ast.IsFunctionLike(node) && node != callback) {
			return
		}
		if node.Kind == ast.KindAwaitExpression ||
			(node.Kind == ast.KindForOfStatement && node.AsForInOrOfStatement().AwaitModifier != nil) {
			found = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(callback)
	return found
}

// An untyped receiver, such as a JavaScript parameter, is taken for an array: a `forEach` that waits
// for the promises its callback returns is rare.
func isUntypedForEach(call *ast.Node, context *rule.Context) bool {
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	return callee.Kind == ast.KindPropertyAccessExpression &&
		context.Checker.GetTypeAtLocation(expressionOf(callee)).Flags()&checker.TypeFlagsAny != 0
}

func isPrismaModelCall(call *ast.Node, context *rule.Context) bool {
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	if callee.Kind != ast.KindPropertyAccessExpression {
		return false
	}
	modelName, ok := ormprisma.PrismaModelName(context.FS(), callee.Name(), context.Checker)
	return ok && modelName != ""
}

func throwsOutsideNestedFunctions(node *ast.Node) bool {
	found := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if found || (child != node && ast.IsFunctionLike(child)) {
			return
		}
		if child.Kind == ast.KindTryStatement && child.AsTryStatement().CatchClause != nil {
			visit(child.AsTryStatement().CatchClause)
			if finallyBlock := child.AsTryStatement().FinallyBlock; finallyBlock != nil {
				visit(finallyBlock)
			}
			return
		}
		if child.Kind == ast.KindThrowStatement {
			found = true
		} else {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(node)
	return found
}

func unknownShape(typ *checker.Type) bool {
	return typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsTypeParameter|checker.TypeFlagsNonPrimitive) != 0
}

func possiblyCallable(typ *checker.Type, context *rule.Context) bool {
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if possiblyCallable(member, context) {
				return true
			}
		}
		return false
	}
	if unknownShape(typ) || len(context.Checker.GetSignaturesOfType(typ, checker.SignatureKindCall)) > 0 {
		return true
	}
	symbol := typ.Symbol()
	return symbol != nil && symbol.Name == "Function"
}

// A signature alone cannot prove that reading then is safe. Only trust concrete data fields.
func mayAdoptThenable(typ *checker.Type, context *rule.Context) bool {
	typeChecker := context.Checker
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if mayAdoptThenable(member, context) {
				return true
			}
		}
		return false
	}
	if unknownShape(typ) {
		return true
	}
	then := typeChecker.GetPropertyOfType(typ, "then")
	if then == nil {
		if typ.Flags()&(checker.TypeFlagsObject|checker.TypeFlagsIntersection) == 0 {
			return false
		}
		for _, index := range typeChecker.GetIndexInfosOfType(typ) {
			if index.KeyType().Flags()&checker.TypeFlagsString != 0 && possiblyCallable(index.ValueType(), context) {
				return true
			}
		}
		return false
	}
	declaration := then.ValueDeclaration
	if declaration == nil && len(then.Declarations) > 0 {
		declaration = then.Declarations[0]
	}
	if declaration == nil ||
		!(declaration.Kind == ast.KindPropertyAssignment || declaration.Kind == ast.KindPropertyDeclaration ||
			declaration.Kind == ast.KindShorthandPropertyAssignment) {
		return true
	}
	return possiblyCallable(typeChecker.GetTypeAtLocation(declaration.Name()), context)
}

func awaitsPlainValue(node *ast.Node, context *rule.Context) bool {
	value := skipOuterExpressions(expressionOf(node))
	if relcore.PrimitiveValue(value, context.Checker) {
		return true
	}
	if value.Kind != ast.KindCallExpression || len(astkit.Arguments(value)) > 1 {
		return false
	}
	for _, argument := range astkit.Arguments(value) {
		if !relcore.PrimitiveValue(argument, context.Checker) {
			return false
		}
	}
	if !resolvesWithoutRejection(value, context) {
		return false
	}
	signature := context.Checker.GetResolvedSignature(value)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	return reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(signature.Declaration()))
}

// An unawaited return bypasses every enclosing catch, but a nested try can handle recovery awaits.
func escapesGuard(block *ast.Node, context *rule.Context, recovery bool) bool {
	found := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if found || ast.IsFunctionLike(child) {
			return
		}
		if recovery && child.Kind == ast.KindTryStatement && child.AsTryStatement().CatchClause != nil {
			found = !catchesWithoutRethrow(child, context)
			return
		}
		if recovery &&
			(child.Kind == ast.KindThrowStatement ||
				(child.Kind == ast.KindAwaitExpression && !awaitsPlainValue(child, context)) ||
				(child.Kind == ast.KindCallExpression && throwsSynchronously(child, context)) ||
				((child.Kind == ast.KindPropertyAccessExpression || child.Kind == ast.KindNewExpression) && throwsOnAccess(child, context)) ||
				(child.Kind == ast.KindForOfStatement && child.AsForInOrOfStatement().AwaitModifier != nil)) {
			found = true
		} else if child.Kind == ast.KindReturnStatement && child.Expression() != nil &&
			skipOuterExpressions(expressionOf(child)).Kind != ast.KindAwaitExpression {
			returned := expressionOf(child)
			found = !isResultConstructorCall(returned, context.Checker) &&
				mayAdoptThenable(context.Checker.GetTypeAtLocation(returned), context)
			if !found {
				visit(returned)
			}
		} else {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(block)
	return found
}

func catchesWithoutRethrow(statement *ast.Node, context *rule.Context) bool {
	if statement.Kind != ast.KindTryStatement {
		return false
	}
	tryStatement := statement.AsTryStatement()
	if tryStatement.CatchClause == nil {
		return false
	}
	catchClause := tryStatement.CatchClause.AsCatchClause()
	if catchClause.VariableDeclaration != nil && catchClause.VariableDeclaration.Name().Kind != ast.KindIdentifier {
		return false
	}
	completed := recoveryFacts(context, containedCatches)
	if contained, known := completed.lookup(statement); known {
		return contained
	}
	contained := !escapesGuard(tryStatement.TryBlock, context, false) &&
		!escapesGuard(catchClause.Block, context, true) &&
		!(tryStatement.FinallyBlock != nil && escapesGuard(tryStatement.FinallyBlock, context, true))
	completed.remember(statement, contained)
	return contained
}

func containedByTryCatch(callee *ast.Node, context *rule.Context) bool {
	body := callee.Body()
	if !coresyntaxast.IsAsyncFunction(callee) || body == nil || body.Kind != ast.KindBlock {
		return false
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 || !ast.IsTryStatement(statements[len(statements)-1]) {
		return false
	}
	// Declaring a local callback does not run its body. A factory call, on
	// the other hand, could fail before the try block is reached.
	for _, setup := range statements[:len(statements)-1] {
		if ast.IsFunctionDeclaration(setup) {
			continue
		}
		if !ast.IsVariableStatement(setup) {
			return false
		}
		declarations := setup.AsVariableStatement().DeclarationList
		if declarations.Flags&ast.NodeFlagsConst == 0 {
			return false
		}
		for _, local := range declarations.AsVariableDeclarationList().Declarations.Nodes {
			if !ast.IsIdentifier(local.Name()) || local.Initializer() == nil ||
				!isArrowOrFunctionExpression(skipOuterExpressions(local.Initializer())) {
				return false
			}
		}
	}
	return catchesWithoutRethrow(statements[len(statements)-1], context)
}

// An omitted final option is undefined, so an optional-chain test cannot
// rethrow unless the parameter is reassigned. Check every other failure path.
func rethrowRequiresOmittedOption(call, helper *ast.Node, context *rule.Context) bool {
	if !coresyntaxast.IsAsyncFunction(helper) || !ast.IsBlock(helper.Body()) {
		return false
	}
	parameters, arguments := tsx.Parameters(helper), astkit.Arguments(call)
	if len(parameters) != len(arguments)+1 || parameters[0].Name().Text() == "this" {
		return false
	}
	option := parameters[len(arguments)]
	if option.Initializer() != nil || option.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	for _, argument := range arguments {
		if argument.Kind == ast.KindSpreadElement {
			return false
		}
	}
	statements := tsx.Statements(helper.Body())
	if len(statements) == 2 && isEarlyExit(statements[0], context) {
		statements = statements[1:]
	}
	if len(statements) != 1 || !ast.IsTryStatement(statements[0]) {
		return false
	}
	if !catchesUnlessEnabled(statements[0], helper.Body(), option.Name(), context) {
		return false
	}
	if ast.IsFunctionDeclaration(helper) && helper.Name() != nil {
		symbol := context.Checker.GetSymbolAtLocation(helper.Name())
		return symbol != nil && !assignedBindings(ast.GetSourceFileOfNode(helper), context)[symbol]
	}
	return true
}

func isEarlyExit(statement *ast.Node, context *rule.Context) bool {
	if !ast.IsIfStatement(statement) {
		return false
	}
	guard := statement.AsIfStatement()
	if guard.ElseStatement != nil || escapesGuard(statement, context, true) {
		return false
	}
	branch := singleBranchStatement(guard.ThenStatement)
	return ast.IsReturnStatement(branch) && branch.Expression() == nil
}

func singleBranchStatement(branch *ast.Node) *ast.Node {
	if ast.IsBlock(branch) && len(tsx.Statements(branch)) == 1 {
		return tsx.Statements(branch)[0]
	}
	return branch
}

func catchesUnlessEnabled(statement, body, option *ast.Node, context *rule.Context) bool {
	guarded := statement.AsTryStatement()
	if guarded.CatchClause == nil || guarded.FinallyBlock != nil {
		return false
	}
	recovery := guarded.CatchClause.AsCatchClause()
	if recovery.VariableDeclaration != nil && !ast.IsIdentifier(recovery.VariableDeclaration.Name()) {
		return false
	}
	steps := tsx.Statements(recovery.Block)
	if len(steps) == 0 || !ast.IsIfStatement(steps[len(steps)-1]) {
		return false
	}
	rethrow := steps[len(steps)-1].AsIfStatement()
	test := skipOuterExpressions(expressionOf(steps[len(steps)-1]))
	if rethrow.ElseStatement != nil || !ast.IsThrowStatement(singleBranchStatement(rethrow.ThenStatement)) ||
		!ast.IsPropertyAccessExpression(test) || test.AsPropertyAccessExpression().QuestionDotToken == nil {
		return false
	}
	uses := coresyntaxast.ReferencesOf(option, body, context.Checker)
	if len(uses) != 1 || uses[0] != expressionOf(test) {
		return false
	}
	for _, step := range steps[:len(steps)-1] {
		if escapesGuard(step, context, true) {
			return false
		}
	}
	return !escapesGuard(guarded.TryBlock, context, false)
}

func throwsOnAccess(node *ast.Node, context *rule.Context) bool {
	if node.Kind == ast.KindNewExpression {
		signature := context.Checker.GetResolvedSignature(node)
		if signature == nil {
			return false
		}
		declaration := signature.Declaration()
		return declaration != nil && declaration.Kind == ast.KindConstructor && throwsOutsideNestedFunctions(declaration)
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if declaration.Kind == ast.KindGetAccessor && throwsOutsideNestedFunctions(declaration) {
			return true
		}
	}
	return false
}

func throwsSynchronously(call *ast.Node, context *rule.Context) bool {
	if context.Checker.GetTypeAtLocation(call).Flags()&checker.TypeFlagsNever != 0 {
		return true
	}
	target := skipOuterExpressions(expressionOf(call))
	var implementation *ast.Node
	if isArrowOrFunctionExpression(target) {
		implementation = target
	} else if implementation = calleeImplementation(call, context); implementation == nil {
		implementation = declaredImplementation(target, context)
	}
	return implementation != nil &&
		!hasAsteriskToken(implementation) &&
		!coresyntaxast.IsAsyncFunction(implementation) &&
		throwsOutsideNestedFunctions(implementation)
}

// declaredImplementation is the first function or method declaration with a body that the target names.
func declaredImplementation(target *ast.Node, context *rule.Context) *ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(target)
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if (declaration.Kind == ast.KindFunctionDeclaration || declaration.Kind == ast.KindMethodDeclaration) &&
			declaration.Body() != nil {
			return declaration
		}
	}
	return nil
}

// A logger acquired before the guard may still throw synchronously. Only credit a
// zero-argument factory whose result is used exclusively for catch diagnostics.
func diagnosticSetup(statement *ast.Node, body *ast.Node, recovery *ast.Node, context *rule.Context) bool {
	if statement.Kind != ast.KindVariableStatement {
		return false
	}
	declarationList := statement.AsVariableStatement().DeclarationList
	declarations := declarationList.AsVariableDeclarationList().Declarations.Nodes
	if declarationList.Flags&ast.NodeFlagsConst == 0 || len(declarations) != 1 {
		return false
	}
	name := declarations[0].Name()
	if name.Kind != ast.KindIdentifier || declarations[0].Initializer() == nil {
		return false
	}
	initializer := tsx.Unreparse(declarations[0].Initializer())
	if initializer.Kind != ast.KindCallExpression || expressionOf(initializer).Kind != ast.KindIdentifier ||
		len(astkit.Arguments(initializer)) > 0 {
		return false
	}
	if mayAdoptThenable(context.Checker.GetTypeAtLocation(initializer), context) || throwsSynchronously(initializer, context) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(name, body, context.Checker)
	if len(uses) == 0 {
		return false
	}
	for _, use := range uses {
		access := tsx.Parent(use)
		if !(use.Pos() >= recovery.Pos() &&
			use.End() <= recovery.End() &&
			access.Kind == ast.KindPropertyAccessExpression &&
			expressionOf(access) == use &&
			isDiagnosticLogMethod(access.Name().Text()) &&
			tsx.Parent(access).Kind == ast.KindCallExpression &&
			expressionOf(tsx.Parent(access)) == access) {
			return false
		}
	}
	return true
}

func isDiagnosticLogMethod(name string) bool {
	return name == "warn" || name == "error" || name == "log"
}

// disabledOption is the name of the option a call such as `helper({ option: false })` turns off; false where
// TypeScript returns undefined.
func disabledOption(call *ast.Node) (string, bool) {
	arguments := astkit.Arguments(call)
	if len(arguments) != 1 || expressionOf(call).Kind != ast.KindIdentifier {
		return "", false
	}
	argument := skipOuterExpressions(arguments[0])
	if argument.Kind != ast.KindObjectLiteralExpression || len(argument.Properties()) != 1 {
		return "", false
	}
	property := argument.Properties()[0]
	if property.Kind != ast.KindPropertyAssignment {
		return "", false
	}
	name := property.Name()
	if !(name.Kind == ast.KindIdentifier || name.Kind == ast.KindStringLiteral) ||
		name.Text() == "__proto__" ||
		tsx.Unreparse(property.Initializer()).Kind != ast.KindFalseKeyword {
		return "", false
	}
	return name.Text(), true
}

// Follow a literal option through a constant binding to an async helper.
// Only a disabled branch and a final try/catch are allowed after setup.
func skipsUnguardedBranch(call *ast.Node, callee *ast.Node, context *rule.Context) bool {
	option, _ := disabledOption(call)
	body := callee.Body()
	parameters := tsx.Parameters(callee)
	parent := tsx.Parent(callee)
	if option == "" || parent == nil || parent.Kind != ast.KindVariableDeclaration ||
		tsx.Parent(parent).Flags&ast.NodeFlagsConst == 0 ||
		body == nil || body.Kind != ast.KindBlock ||
		!coresyntaxast.IsAsyncFunction(callee) ||
		len(parameters) != 1 ||
		parameters[0].AsParameterDeclaration().DotDotDotToken != nil ||
		parameters[0].Name().Kind != ast.KindIdentifier {
		return false
	}
	statements := tsx.Statements(body)
	if len(statements) < 2 || len(statements) > 3 {
		return false
	}
	guard := statements[len(statements)-2]
	last := statements[len(statements)-1]
	if guard.Kind != ast.KindIfStatement || guard.AsIfStatement().ElseStatement != nil ||
		last.Kind != ast.KindTryStatement || last.AsTryStatement().CatchClause == nil {
		return false
	}
	test := skipOuterExpressions(expressionOf(guard))
	if test.Kind != ast.KindPropertyAccessExpression || test.Name().Text() != option ||
		expressionOf(test).Kind != ast.KindIdentifier {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(expressionOf(test))
	if symbol == nil || symbol.ValueDeclaration != parameters[0] {
		return false
	}
	return (len(statements) == 2 ||
		diagnosticSetup(statements[0], body, last.AsTryStatement().CatchClause.AsCatchClause().Block, context)) &&
		catchesWithoutRethrow(last, context)
}

func containedByCatchHandler(callee *ast.Node, context *rule.Context) bool {
	result := callee.Body()
	if result == nil {
		return false
	}
	if result.Kind == ast.KindBlock {
		statements := tsx.Statements(result)
		if len(statements) != 1 || statements[0].Kind != ast.KindReturnStatement || statements[0].Expression() == nil {
			return false
		}
		result = expressionOf(statements[0])
	}
	result = coresyntaxast.SkipParentheses(result)
	if result.Kind != ast.KindCallExpression || len(astkit.Arguments(result)) != 1 {
		return false
	}
	method := coresyntaxast.SkipParentheses(expressionOf(result))
	if method.Kind != ast.KindPropertyAccessExpression || method.Name().Text() != "catch" {
		return false
	}
	handler := coresyntaxast.SkipParentheses(argumentAt(result, 0))
	if isArrowOrFunctionExpression(handler) {
		if throwsOutsideNestedFunctions(handler) {
			return false
		}
	} else if handler.Kind != ast.KindIdentifier {
		return false
	}
	// A handler whose result is itself a promise can reject the chain again.
	signatures := context.Checker.GetSignaturesOfType(context.Checker.GetTypeAtLocation(handler), checker.SignatureKindCall)
	if len(signatures) == 0 {
		return false
	}
	for _, signature := range signatures {
		if isThenable(context.Checker, context.Checker.GetReturnTypeOfSignature(signature)) {
			return false
		}
	}
	return true
}

func calleeSymbol(call *ast.Node, context *rule.Context) *ast.Symbol {
	symbol := context.Checker.GetSymbolAtLocation(coresyntaxast.SkipParentheses(expressionOf(call)))
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	return symbol
}

// calleeImplementation is the function a call resolves to when the project declares exactly one.
func calleeImplementation(call *ast.Node, context *rule.Context) *ast.Node {
	return singleImplementation(calleeSymbol(call, context))
}

func singleImplementation(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	declaration := symbol.Declarations[0]
	implementation := declaration
	if declaration.Kind == ast.KindVariableDeclaration && declaration.Initializer() != nil {
		implementation = coresyntaxast.SkipParentheses(tsx.Unreparse(declaration.Initializer()))
	} else if declaration.Kind == ast.KindPropertyAssignment && declaration.Initializer() != nil {
		implementation = coresyntaxast.SkipParentheses(tsx.Unreparse(declaration.Initializer()))
	}
	if (implementation.Kind == ast.KindFunctionDeclaration || implementation.Kind == ast.KindMethodDeclaration ||
		implementation.Kind == ast.KindArrowFunction || implementation.Kind == ast.KindFunctionExpression) &&
		implementation.Body() != nil {
		return implementation
	}
	return nil
}

// Overloads can reject only for particular argument shapes. Follow a direct
// guard after excluding an alternate path gated by an omitted parameter.
func overloadedGuard(call *ast.Node, declarations []*ast.Node) *ast.Node {
	implementation := declarations[len(declarations)-1]
	if !ast.IsFunctionDeclaration(implementation) || implementation.Body() == nil || !coresyntaxast.IsAsyncFunction(implementation) {
		return nil
	}
	for _, signature := range declarations[:len(declarations)-1] {
		if !ast.IsFunctionDeclaration(signature) || signature.Body() != nil || tsx.Parent(signature) != tsx.Parent(implementation) {
			return nil
		}
	}
	statements := tsx.Statements(implementation.Body())
	if len(statements) == 2 && ast.IsIfStatement(statements[0]) {
		branch := statements[0].AsIfStatement()
		if branch.ElseStatement != nil || !omittedParameter(call, implementation, branch.Expression) {
			return nil
		}
		statements = statements[1:]
	}
	if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) || !ast.IsCallExpression(statements[0].Expression()) {
		return nil
	}
	return implementation
}

func omittedParameter(call, helper, condition *ast.Node) bool {
	if !ast.IsIdentifier(condition) {
		return false
	}
	for index, parameter := range tsx.Parameters(helper) {
		if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == condition.Text() {
			arguments := astkit.Arguments(call)
			return parameter.AsParameterDeclaration().DotDotDotToken == nil && parameter.Initializer() == nil &&
				len(arguments) <= index && !slices.ContainsFunc(arguments, ast.IsSpreadElement)
		}
	}
	return false
}

func inspectableHelper(call *ast.Node, context *rule.Context) *ast.Node {
	return inspectableHelperForSymbol(call, calleeSymbol(call, context))
}

// Parameter evaluation precedes a helper's try/catch. Also avoid crediting
// a mutable binding with the behavior of its initial function.
func inspectableHelperForSymbol(call *ast.Node, symbol *ast.Symbol) *ast.Node {
	helper := singleImplementation(symbol)
	if symbol != nil && len(symbol.Declarations) > 1 {
		helper = overloadedGuard(call, symbol.Declarations)
	}
	if helper == nil || hasAsteriskToken(helper) {
		return nil
	}
	if parent := tsx.Parent(helper); parent != nil && ast.IsVariableDeclaration(parent) && !coresyntaxast.IsImmutableVariable(parent) {
		return nil
	}
	for index, parameter := range tsx.Parameters(helper) {
		if !ast.IsIdentifier(parameter.Name()) {
			return nil
		}
		if parameter.Initializer() != nil {
			argument := argumentAt(call, index)
			if index != 0 || argument == nil || !ast.IsObjectLiteralExpression(argument) {
				return nil
			}
		}
	}
	return helper
}

func isEventPublish(call *ast.Node) bool {
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	if callee.Kind != ast.KindPropertyAccessExpression || !eventPublishMethods[callee.Name().Text()] {
		return false
	}
	receiver := coresyntaxast.SkipParentheses(expressionOf(callee))
	receiverName := ""
	hasName := false
	if receiver.Kind == ast.KindPropertyAccessExpression {
		receiverName, hasName = receiver.Name().Text(), true
	} else if receiver.Kind == ast.KindIdentifier || ast.IsLiteralExpression(receiver) {
		receiverName, hasName = receiver.Text(), true
	}
	return hasName && eventBusReceiverName.Test(receiverName)
}

func contextualReason(call, callee *ast.Node, context *rule.Context) string {
	if isEventPublish(call) {
		return "Publishing to a pub/sub or event bus is usually deliberate fire-and-forget fan-out. Confirm a failed publish may go unnoticed."
	}
	if callee == nil {
		return ""
	}
	if coresyntaxast.IsAsyncFunction(callee) && ast.IsBlock(callee.Body()) && len(tsx.Statements(callee.Body())) == 0 {
		return "The declared async helper has an empty body. Check whether a runtime override can reject or needs to complete first."
	}
	if skipsUnguardedBranch(call, callee, context) {
		return "This literal option skips the branch before the helper catches its awaited failures. Check whether setup or logging can throw and whether the caller must wait for completion."
	}
	if containedByTryCatch(callee, context) || containedByCatchHandler(callee, context) {
		return "The called helper catches its own failures without rethrowing, so this is likely deliberate background work. Confirm the caller does not need it to finish first."
	}
	if rethrowRequiresOmittedOption(call, callee, context) {
		return "The helper catches failures and only rethrows when an option omitted by this call is enabled. Confirm the caller can continue before the work finishes."
	}
	return ""
}

func hasCallbackArgument(call *ast.Node, context *rule.Context) bool {
	arguments := astkit.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	value := coresyntaxast.SkipParentheses(arguments[len(arguments)-1])
	if value.Kind == ast.KindSpreadElement || isArrowOrFunctionExpression(value) {
		return true
	}
	typ := context.Checker.GetTypeAtLocation(value)
	// An untyped argument after the path may be the callback, so it cannot prove promise mode.
	if len(arguments) > 1 && typ.Flags()&checker.TypeFlagsAny != 0 {
		return true
	}
	return len(context.Checker.GetSignaturesOfType(context.Checker.GetNonNullableType(typ), checker.SignatureKindCall)) > 0
}

// The module a call receiver stands for: an imported or required binding, an inline
// `require('fs-extra')`, or `fs.promises` and the `promises` export of `fs` as `fs/promises`. False where
// TypeScript returns undefined.
func receiverModule(receiver *ast.Node, context *rule.Context) (string, bool) {
	if receiver.Kind == ast.KindCallExpression && expressionOf(receiver).Kind == ast.KindIdentifier &&
		expressionOf(receiver).Text() == "require" && requireIsAmbient(receiver, context) &&
		len(astkit.Arguments(receiver)) == 1 && ast.IsStringLiteralLike(argumentAt(receiver, 0)) {
		return securitybindings.ModuleName(argumentAt(receiver, 0).Text()), true
	}
	if receiver.Kind == ast.KindPropertyAccessExpression && receiver.Name().Text() == "promises" {
		module, ok := receiverModule(coresyntaxast.SkipParentheses(expressionOf(receiver)), context)
		if ok && module == "fs" {
			return "fs/promises", true
		}
		return "", false
	}
	binding := securitybindings.ImportedFrom(receiver, context.Checker)
	if binding == nil {
		return "", false
	}
	if binding.Module == "fs" && binding.Exported != nil && *binding.Exported == "promises" {
		return "fs/promises", true
	}
	return binding.Module, true
}

// requireIsAmbient: a `require` declared in project source is a local function, not Node's module loader.
func requireIsAmbient(receiver *ast.Node, context *rule.Context) bool {
	symbol := context.Checker.GetSymbolAtLocation(expressionOf(receiver))
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// When `@types/fs-extra` or `@types/node` is absent, calls to `fs-extra` and `fs/promises` degrade
// to `any` even though they return promises (for `fs-extra`, when no callback is passed).
func isUntypedPromiseModuleCall(call *ast.Node, context *rule.Context) bool {
	if context.Checker.GetTypeAtLocation(call).Flags()&checker.TypeFlagsAny == 0 {
		return false
	}
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	if callee.Kind == ast.KindPropertyAccessExpression {
		receiver := coresyntaxast.SkipParentheses(expressionOf(callee))
		method := callee.Name().Text()
		// `.then()` / `.finally()` on an untyped module call is still that promise; handled chains return earlier.
		if chainMethods[method] {
			return receiver.Kind == ast.KindCallExpression && isUntypedPromiseModuleCall(receiver, context)
		}
		source, ok := receiverModule(receiver, context)
		if ok && source == "fs/promises" {
			return fsPromiseMethods[method]
		}
		if ok && fsExtraModules[source] {
			return fsExtraPromiseMethods[method] && !hasCallbackArgument(call, context)
		}
		return false
	}
	if callee.Kind != ast.KindIdentifier {
		return false
	}
	binding := securitybindings.ImportedFrom(callee, context.Checker)
	if binding == nil || binding.Exported == nil || *binding.Exported == "" {
		return false
	}
	if binding.Module == "fs/promises" {
		return fsPromiseMethods[*binding.Exported]
	}
	if fsExtraModules[binding.Module] {
		return fsExtraPromiseMethods[*binding.Exported] && !hasCallbackArgument(call, context)
	}
	return false
}

// Plain JavaScript has no types to prove a promise, but `.then(() => ...)` or `.finally(() => ...)` with
// inline callbacks on an untyped receiver is promise chaining; TypeScript keeps relying on the type.
func isUntypedJavaScriptChain(call *ast.Node, context *rule.Context) bool {
	if !javaScriptFile.Test(ast.GetSourceFileOfNode(call).FileName()) {
		return false
	}
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	if method, _ := coresyntaxast.StaticMemberName(callee); !chainMethods[method] {
		return false
	}
	arguments := astkit.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	for _, argument := range arguments {
		if !isArrowOrFunctionExpression(coresyntaxast.SkipParentheses(argument)) {
			return false
		}
	}
	return context.Checker.GetTypeAtLocation(expressionOf(callee)).Flags()&checker.TypeFlagsAny != 0
}

// `Promise.resolve()` or `Promise.resolve(value)` with a value that is not thenable cannot reject.
func resolvesWithoutRejection(call *ast.Node, context *rule.Context) bool {
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	if callee.Kind != ast.KindPropertyAccessExpression ||
		!coresyntaxast.IsUnshadowedGlobal(expressionOf(callee), "Promise", context.Checker) ||
		callee.Name().Text() != "resolve" {
		return false
	}
	value := argumentAt(call, 0)
	return value == nil || !mayAdoptThenable(context.Checker.GetTypeAtLocation(value), context)
}

func returnsRejectingCall(callback *ast.Node, context *rule.Context) bool {
	value := singleBranchStatement(callback.Body())
	if ast.IsReturnStatement(value) {
		if value.Expression() == nil {
			return false
		}
		value = expressionOf(value)
	}
	call := skipOuterExpressions(value)
	if !ast.IsCallExpression(call) || !isStandardPromise(context.Checker.GetTypeAtLocation(call), context) ||
		resolvesWithoutRejection(call, context) || rejectionHandled(call, context) {
		return false
	}
	if name, ok := coresyntaxast.CalleeName(call, coresyntaxast.SkipParentheses); ok && fireAndForgetNames(context)[name] {
		return false
	}
	symbol := calleeSymbol(call, context)
	helper := inspectableHelperForSymbol(call, symbol)
	return contextualReason(call, helper, context) == "" && discardedRejectionForSymbol(call, helper, symbol, context)
}

func FloatingPromisesCheck(call *ast.Node, context *rule.Context) {
	if !isStatement(call) || requestnode.IsTestSource(context.FS(), context.FileName()) {
		return
	}
	typeChecker := context.Checker
	name, hasName := coresyntaxast.CalleeName(call, coresyntaxast.SkipParentheses)
	isForEach := hasName && name == "forEach"
	standardArrayForEach := isForEach && collections.IsStandardArrayCall(call, typeChecker)
	if isForEach && (standardArrayForEach || isUntypedForEach(call, context)) {
		callback := asyncCallbackAt(call, 0)
		if callback == nil {
			return
		}
		if !awaitsInside(callback) {
			// A custom collection can borrow Array's signature while handling callback results.
			callee := skipOuterExpressions(expressionOf(call))
			if standardArrayForEach && ast.IsPropertyAccessExpression(callee) &&
				collections.IsArrayType(typeChecker.GetTypeAtLocation(expressionOf(callee)), typeChecker) &&
				returnsRejectingCall(callback, context) {
				context.Report(
					callback,
					floatingPromiseRule,
					"Array `forEach` ignores the promise returned by this async callback, so a rejection can go unhandled. "+
						"Await the work in a `for...of` loop or use `await Promise.all(items.map(...))` for independent work.",
					"",
					rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.DiscardedRejection),
				)
			}
			return
		}
		if !standardArrayForEach {
			// The fixer anchors to the method name only when the checker can establish array semantics.
			context.Report(
				callback,
				floatingPromiseRule,
				"An async callback passed to `forEach` on an untyped receiver may return a promise the method ignores. Check whether the method waits for callbacks and handles rejections.",
				"",
				nil,
			)
			return
		}
		reported := call
		if expressionOf(call).Kind == ast.KindPropertyAccessExpression {
			reported = expressionOf(call).Name()
		}
		context.Report(
			reported,
			floatingPromiseRule,
			"`forEach` ignores the promises its async callback returns, so the loop does not wait for the awaits inside and a rejection can go unhandled. "+
				"Use `await Promise.all(items.map(async (item) => ...))` to run them together, or a `for...of` loop with `await` to keep them in order.",
			"",
			nil,
		)
		return
	}
	if !runsInAsyncOrHandler(call, context) {
		return
	}
	if hasName && fireAndForgetNames(context)[name] {
		return
	}
	// A stable helper or a known rejecting operation is needed for a confirmed report.
	var helper *ast.Node
	var symbol *ast.Symbol
	proofOnly := context.Scan.ProofOnly(floatingPromiseRule)
	if proofOnly {
		symbol = calleeSymbol(call, context)
		helper = inspectableHelperForSymbol(call, symbol)
		if !discardedRejectionForSymbol(call, helper, symbol, context) {
			return
		}
	}
	if resolvesWithoutRejection(call, context) ||
		rejectionHandled(call, context) ||
		returnsReceiverType(call, context) ||
		(!isThenable(typeChecker, typeChecker.GetTypeAtLocation(call)) &&
			!isUntypedPromiseModuleCall(call, context) &&
			!isUntypedJavaScriptChain(call, context)) {
		return
	}
	if isPrismaModelCall(call, context) {
		context.Report(
			call,
			floatingPromiseRule,
			"`"+name+"()` returns a lazy PrismaPromise, so this query never runs: Prisma sends it only when it is awaited or `.then()` is called, and `void` does not start it either. "+
				"Await it, or return it to a caller that awaits it.",
			"",
			nil,
		)
		return
	}
	displayName := "This call"
	if hasName {
		displayName = name
	}
	if !proofOnly {
		symbol = calleeSymbol(call, context)
		helper = inspectableHelperForSymbol(call, symbol)
	}
	reason := contextualReason(call, helper, context)
	var details *rule.Object
	if reason == "" && (proofOnly || discardedRejectionForSymbol(call, helper, symbol, context)) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.DiscardedRejection)
	}
	context.Report(
		call,
		floatingPromiseRule,
		"`"+displayName+"()` returns a promise that is neither awaited nor given a rejection handler. The caller carries on before the work is done, and a rejection can go unhandled. "+
			"Await it, return it, or add `.catch(handler)`. For deliberate background work, mark it with `void` and handle failures with `.catch`, or list the helper under `fireAndForget` in the query policy.",
		reason,
		details,
	)
}
