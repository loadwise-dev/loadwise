package architecturequalitydata

import (
	"cmp"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	typescriptFile = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
	// `.mjs`, `.cjs`, `.mts` and `.cts` files always get their own scope, so a top-level `var` is not a global.
	ownScopeFile = jsre.MustCompile(`\.[cm][jt]s$`, "i")
	// Build output checked into the source tree, such as a Tauri plugin's `dist-js/index.cjs`.
	buildOutputPath    = jsre.MustCompile(`(?:^|\/)dist(?:-[\w-]+)?\/`, "i")
	mjsSuffix          = jsre.MustCompile(`\.mjs$`, "")
	compatibilityShim  = jsre.MustCompile(`\bcompatibility shims?\b`, "i")
	immediateRejection = jsre.MustCompile(`\b(?:attach|register|install) (?:the )?rejection handlers? (?:immediately|synchronously)\b`, "i")
)

const (
	maxThenArguments = 2
	promiseName      = "Promise"
	argumentsName    = "arguments"
	// Formatted source stays well below this; a longer line is minified or obfuscated code.
	minifiedLineLength   = 300
	testChainContext     = "This source is a test, where asserting on a request or client chain inside `.then()` is a common style."
	oneStepChainContext  = "The chain only maps or probes the settled value in one step, which reads about as clearly as a separate `await`."
	settledChainContext  = "The chain turns success and failure into one value for a variable, which `try`/`catch` would need a `let` for."
	observedChainContext = "This wrapper observes a promise only after checking its type and returns synchronous results directly."
)

var (
	noVarRules            = []string{"no-var"}
	preferRestParamsRules = []string{"prefer-rest-params"}
	chainMethods          = map[string]bool{"then": true, "catch": true, "finally": true}
)

type modernRule struct {
	ruleId  string
	message string
}

var (
	thenChainRule = modernRule{
		ruleId:  "then-chain-in-async",
		message: "This async function awaits or returns a `.then()` chain, mixing two promise styles. Write `const value = await promise;` and handle failures with try/catch, so the function reads top to bottom and one error path covers every step.",
	}
	promiseWrapperRule = modernRule{
		ruleId:  "redundant-promise-wrapper",
		message: "This `new Promise` forwards another promise. Return it directly only if evaluating it cannot throw synchronously. Otherwise, evaluate it inside an async function so exceptions still become rejections. Check that failures reach the caller.",
	}
	varRule = modernRule{
		ruleId:  "var-declaration",
		message: "`var` is function-scoped and hoisted, so the name leaks out of its block and loop and can be read before it is assigned. Use `const`, or `let` when the variable is reassigned.",
	}
	argumentsRule = modernRule{
		ruleId:  "arguments-object",
		message: "The `arguments` object is array-like, has no type and does not exist in arrow functions. Declare a rest parameter (`function name(...args)`) and use the real array instead.",
	}
)

// An empty contextualReason means none.
func modernSyntaxFindingAt(sourceFile *ast.SourceFile, file string, node *ast.Node, modern modernRule, contextualReason string) *rule.Finding {
	line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
	return rule.NewFinding(file, line+1, character+1, modern.ruleId, modern.message).
		SetIf(contextualReason != "", "contextualReason", contextualReason)
}

func enclosingFunction(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
}

func isAsyncFunction(node *ast.Node) bool {
	return node != nil && tsx.HasModifier(node, ast.KindAsyncKeyword)
}

// An explicit stack, since a callback can return an operator chain thousands deep.
func containsAwait(root *ast.Node) bool {
	return maintanalysis.SearchNodes(root, func(node *ast.Node) model.WalkStep {
		if node == root {
			return model.WalkStepContinue
		}
		if ast.IsAwaitExpression(node) {
			return model.WalkStepStop
		}
		if ast.IsFunctionLike(node) {
			return model.WalkStepSkipChildren
		}
		return model.WalkStepContinue
	})
}

// A reference (`.then(parse)`) or a callback that returns or throws one expression: `(res) => res.json()`,
// `() => true`, `async (res) => res.arrayBuffer()` or `(error) => { throw wrap(error); }`.
func isOneStepCallback(argument *ast.Node) bool {
	callback := sharedmisc.UnwrapExpression(argument)
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return true
	}
	if !ast.IsBlock(callback.Body()) {
		body := sharedmisc.UnwrapExpression(callback.Body())
		if ast.IsAwaitExpression(body) {
			return !containsAwait(body.Expression())
		}
		return !containsAwait(body)
	}
	if isAsyncFunction(callback) {
		return false
	}
	statements := tsx.Statements(callback.Body())
	if len(statements) > 1 {
		return false
	}
	return len(statements) == 0 || ast.IsReturnStatement(statements[0]) || ast.IsThrowStatement(statements[0])
}

type chainShape string

const (
	chainShapeNone      chainShape = ""
	chainShapeOneStep   chainShape = "one-step"
	chainShapeSettled   chainShape = "settled"
	chainShapeObserved  chainShape = "observed"
	chainShapeMultiStep chainShape = "multi-step"
)

type chainHandlers struct {
	base             *ast.Node
	success          *ast.Node
	thenCount        int
	oneStepSuccess   bool
	oneStepRejection bool
	hasRejection     bool
}

// `p.then(f)`, `p.then(f).catch(g)` or `p.catch(g).then(f)`: a chain of promise methods with at least one
// `.then`. A chain of only `.catch` or `.finally` (`await load().catch(() => null)`) is a compact fallback,
// and `await import('./m').then((m) => m.x)` is the idiomatic way to pick one export of a lazy module.
// A nil result is undefined.
func chainHandlersOf(expression *ast.Node) *chainHandlers {
	current := sharedmisc.UnwrapExpression(expression)
	handlers := &chainHandlers{thenCount: 0, oneStepSuccess: true, oneStepRejection: true, hasRejection: false}
	for current != nil &&
		ast.IsCallExpression(current) &&
		ast.IsPropertyAccessExpression(current.Expression()) &&
		chainMethods[current.Expression().Name().Text()] {
		method := current.Expression().Name().Text()
		arguments := tsx.Arguments(current)
		first := firstArgumentAt(arguments, 0)
		second := firstArgumentAt(arguments, 1)
		if method == "then" && len(arguments) >= 1 && len(arguments) <= maxThenArguments {
			handlers.thenCount++
			handlers.success = sharedmisc.UnwrapExpression(first)
		}
		// `.finally` handlers count with the success path: neither turns a failure into a value.
		var success *ast.Node
		if method != "catch" {
			success = first
		}
		var rejection *ast.Node
		if method == "then" {
			rejection = second
		} else if method == "catch" {
			rejection = first
		}
		if !isOneStepCallback(success) {
			handlers.oneStepSuccess = false
		}
		if rejection != nil {
			handlers.hasRejection = true
		}
		if !isOneStepCallback(rejection) {
			handlers.oneStepRejection = false
		}
		current = sharedmisc.UnwrapExpression(current.Expression().Expression())
	}
	if current != nil && ast.IsCallExpression(current) && current.Expression().Kind == ast.KindImportKeyword {
		return nil
	}
	if handlers.thenCount == 0 {
		return nil
	}
	handlers.base = current
	return handlers
}

// `const value = await ...` or `value = await ...`.
func storesValue(node *ast.Node) bool {
	outer := sharedmisc.OutermostExpression(node)
	parent := tsx.Parent(outer)
	if ast.IsVariableDeclaration(parent) {
		return parent.Initializer() == outer
	}
	return ast.IsBinaryExpression(parent) &&
		parent.AsBinaryExpression().Right == outer &&
		ast.IsAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind)
}

// A single `.then` whose handlers each map or probe the value in one expression is one step, as in
// `await fetch(url).then((res) => res.json())` or `.then(() => true).catch(() => false)`. Stored with a
// longer failure handler, `const found = await probe().then(() => true, (error) => { ... })` settles both
// outcomes into a `const`. A second `.then` or a longer handler elsewhere is code `await` reads better.
func thenChainShape(node *ast.Node) chainShape {
	handlers := chainHandlersOf(asyncOperand(node))
	if handlers == nil {
		return chainShapeNone
	}
	if handlers.thenCount == 1 && !handlers.oneStepSuccess && handlers.oneStepRejection && observesConditionalPromise(node, handlers) {
		return chainShapeObserved
	}
	if handlers.thenCount > 1 || !handlers.oneStepSuccess {
		return chainShapeMultiStep
	}
	if handlers.oneStepRejection {
		return chainShapeOneStep
	}
	if ast.IsAwaitExpression(node) && handlers.hasRejection && storesValue(node) {
		return chainShapeSettled
	}
	return chainShapeMultiStep
}

// The value an async function awaits or returns. Fire-and-forget statements and promise combinator
// arguments are not reached, because neither is the operand of `await` or `return`. nil is undefined.
func asyncOperand(node *ast.Node) *ast.Node {
	if ast.IsAwaitExpression(node) {
		if isAsyncFunction(enclosingFunction(node)) {
			return node.Expression()
		}
		return nil
	}
	if ast.IsReturnStatement(node) {
		if isAsyncFunction(enclosingFunction(node)) {
			return node.Expression()
		}
		return nil
	}
	if ast.IsArrowFunction(node) && isAsyncFunction(node) && !ast.IsBlock(node.Body()) {
		return node.Body()
	}
	return nil
}

// optionalName is `string | undefined`.
type optionalName struct {
	text    string
	defined bool
}

func (name optionalName) equals(text string) bool {
	return name.defined && name.text == text
}

func identifierName(node *ast.Node) optionalName {
	var value *ast.Node
	if node != nil && ast.IsParameterDeclaration(node) {
		value = node.Name()
	} else {
		value = sharedmisc.UnwrapExpression(node)
	}
	if value != nil && ast.IsIdentifier(value) {
		return optionalName{text: value.Text(), defined: true}
	}
	return optionalName{}
}

// `source.then(resolve, reject)`, `source.then(resolve).catch(reject)` or `source.then(resolve)`.
func forwardsToExecutor(expression *ast.Node, resolve string, reject optionalName) bool {
	current := sharedmisc.UnwrapExpression(expression)
	forwardsValue := false
	for current != nil && ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(current.Expression()) {
		method := current.Expression().Name().Text()
		// `api.get(url).then(resolve, reject)`: the chain ends at the source promise's own call.
		if method != "then" && method != "catch" {
			break
		}
		arguments := tsx.Arguments(current)
		if len(arguments) > 2 {
			return false
		}
		var first optionalName
		if len(arguments) > 0 {
			first = identifierName(arguments[0])
		}
		if method == "then" {
			// An inline rejection handler can change the value passed to reject.
			if !first.equals(resolve) || (len(arguments) == 2 && (!reject.defined || !identifierName(arguments[1]).equals(reject.text))) {
				return false
			}
			forwardsValue = true
		} else if !reject.defined || !first.equals(reject.text) || len(arguments) != 1 {
			return false
		}
		current = sharedmisc.UnwrapExpression(current.Expression().Expression())
	}
	return forwardsValue
}

// executorBodyExpression returns nil for undefined.
func executorBodyExpression(executor *ast.Node) *ast.Node {
	if !ast.IsBlock(executor.Body()) {
		return executor.Body()
	}
	statements := tsx.Statements(executor.Body())
	if len(statements) != 1 {
		return nil
	}
	if ast.IsExpressionStatement(statements[0]) || ast.IsReturnStatement(statements[0]) {
		return statements[0].Expression()
	}
	return nil
}

// jqXHR is a jQuery Deferred. Returning it directly would expose a different API.
func callsJQueryAjax(source, block, executor *ast.Node) bool {
	if !ast.IsCallExpression(source) {
		return false
	}
	callee := source.Expression()
	if ast.IsIdentifier(callee) {
		if ast.IsFunctionExpression(executor) && identifierName(executor.Name()).equals(callee.Text()) {
			return false
		}
		for _, parameter := range tsx.Parameters(executor) {
			if identifierName(parameter).equals(callee.Text()) {
				return false
			}
		}
		callee = localAjaxSource(block, callee)
	}
	if callee == nil || !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "ajax" || !ast.IsIdentifier(callee.Expression()) {
		return false
	}
	file := ast.GetSourceFileOfNode(source)
	if !strings.Contains(file.Text(), "jquery") {
		return false
	}
	name := callee.Expression().Text()
	var imported, shadowed bool
	var namespaceWrites []*ast.Node
	written := map[string]bool{}
	maintanalysis.WalkNodes(file.AsNode(), func(node *ast.Node) {
		recordWrite(node, written, &namespaceWrites)
		if binding := declaredIdentifier(node); binding == nil || binding.Text() != name {
			return
		}
		if ast.IsImportClause(node) && !node.IsTypeOnly() && ast.IsImportDeclaration(node.Parent) {
			module := node.Parent.AsImportDeclaration().ModuleSpecifier
			if ast.IsStringLiteral(module) && module.Text() == "jquery" {
				imported = true
				return
			}
		}
		shadowed = true
	})
	return imported && !shadowed && !written[name]
}

// A configurable transport can default to jQuery even when a native one is injected.
func localAjaxSource(block, callee *ast.Node) *ast.Node {
	for _, statement := range tsx.Statements(block) {
		if statement.Pos() >= callee.Pos() {
			break
		}
		if !ast.IsVariableStatement(statement) {
			continue
		}
		list := statement.AsVariableStatement().DeclarationList
		if list.LoadFlags()&ast.NodeFlagsConst == 0 {
			continue
		}
		for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
			if !identifierName(declaration.Name()).equals(callee.Text()) {
				continue
			}
			return defaultOperand(declaration.Initializer())
		}
	}
	return nil
}

// For `injected || fallback` and `injected ?? fallback` this is the fallback.
func defaultOperand(value *ast.Node) *ast.Node {
	if value == nil || !ast.IsBinaryExpression(value) {
		return value
	}
	fallback := value.AsBinaryExpression()
	if operator := fallback.OperatorToken.Kind; operator != ast.KindBarBarToken && operator != ast.KindQuestionQuestionToken {
		return value
	}
	return fallback.Right
}

func isPromiseAdapter(node, executor, expression *ast.Node) bool {
	if !ast.IsReturnStatement(node.Parent) || !ast.IsBlock(node.Parent.Parent) {
		return false
	}
	if !ast.IsCallExpression(expression) || !ast.IsPropertyAccessExpression(expression.Expression()) {
		return false
	}
	arguments := tsx.Arguments(expression)
	if len(arguments) != 2 || !ast.IsIdentifier(arguments[1]) {
		return false
	}
	method := expression.Expression()
	if method.Name().Text() != "then" {
		return false
	}
	owner := node.Parent.Parent.Parent
	// Returning this directly would expose the subclass's own methods, such as resolve and reject.
	if method.Expression().Kind == ast.KindThisKeyword && ast.IsArrowFunction(executor) &&
		ast.IsMethodDeclaration(owner) && !tsx.HasModifier(owner, ast.KindStaticKeyword) && ast.IsClassLike(owner.Parent) {
		base := ast.GetExtendsHeritageClauseElement(owner.Parent)
		return base != nil && ast.IsIdentifier(base.Expression()) && base.Expression().Text() == promiseName
	}
	if callsJQueryAjax(method.Expression(), node.Parent.Parent, executor) {
		return true
	}
	// A foreign thenable may need its rejection handler installed synchronously.
	if !ast.IsFunctionDeclaration(owner) || owner.Name() == nil ||
		!strings.Contains(strings.ToLower(owner.Name().Text()), "nativepromise") || len(tsx.Parameters(owner)) != 1 ||
		!ast.IsIdentifier(method.Expression()) ||
		!identifierName(tsx.Parameters(owner)[0]).equals(method.Expression().Text()) {
		return false
	}
	text := ast.GetSourceFileOfNode(owner).Text()
	for comment := range scanner.GetLeadingCommentRanges(nil, text, owner.Pos()) {
		if immediateRejection.Test(text[comment.Pos():comment.End()]) {
			return true
		}
	}
	return false
}

func isRedundantPromiseWrapper(node *ast.Node) bool {
	if !ast.IsNewExpression(node) || !ast.IsIdentifier(node.Expression()) || node.Expression().Text() != promiseName {
		return false
	}
	var executorArgument *ast.Node
	if arguments := tsx.Arguments(node); len(arguments) == 1 {
		executorArgument = arguments[0]
	}
	executor := sharedmisc.UnwrapExpression(executorArgument)
	if executor == nil || (!ast.IsArrowFunction(executor) && !ast.IsFunctionExpression(executor)) {
		return false
	}
	parameters := tsx.Parameters(executor)
	// An async executor is the reliability rule async-promise-executor.
	if isAsyncFunction(executor) || len(parameters) < 1 || len(parameters) > 2 {
		return false
	}
	resolve := identifierName(parameters[0])
	var reject optionalName
	if len(parameters) > 1 {
		reject = identifierName(parameters[1])
	}
	if !resolve.defined || (len(parameters) == 2 && !reject.defined) {
		return false
	}
	expression := executorBodyExpression(executor)
	if !forwardsToExecutor(expression, resolve.text, reject) {
		return false
	}
	return !reject.defined || !isPromiseAdapter(node, executor, expression)
}

// `declare var x` and the members of `declare global { var x }` describe globals and have no block form.
func isAmbient(node *ast.Node) bool {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		return tsx.HasModifier(ancestor, ast.KindDeclareKeyword)
	}) != nil
}

func isFunctionScopedVar(node *ast.Node) bool {
	return ast.IsVariableDeclarationList(node) && node.LoadFlags()&ast.NodeFlagsBlockScoped == 0 && !isAmbient(node)
}

func lineLengthAt(sourceFile *ast.SourceFile, line int) int {
	starts := sourceFile.ECMALineMap()
	text := sourceFile.Text()
	end := len(text)
	if line+1 < len(starts) {
		end = int(starts[line+1])
	}
	return tsx.UTF16Len(jskit.TrimEnd(text[int(starts[line]):end]))
}

// `foo.arguments`, `{ arguments: 1 }`, `{ arguments: string[] }` and `const { arguments: args } = call`
// name a property, not the object.
func isArgumentsReference(node *ast.Node) bool {
	if !ast.IsIdentifier(node) || node.Text() != argumentsName {
		return false
	}
	parent := tsx.Parent(node)
	if ast.IsBindingElement(parent) && parent.AsBindingElement().PropertyName == node {
		return false
	}
	namesParent := parent.Name() == node
	return !namesParent || ast.IsShorthandPropertyAssignment(parent)
}

// The function whose `arguments` a reference reads: arrow functions see through to the one around them.
func argumentsOwner(node *ast.Node) *ast.Node {
	owner := enclosingFunction(node)
	for owner != nil && ast.IsArrowFunction(owner) {
		owner = enclosingFunction(owner)
	}
	return owner
}

// A getter takes no parameter and a setter exactly one, so neither can declare the rest parameter the finding asks for.
func acceptsRestParameter(owner *ast.Node) bool {
	return !ast.IsGetAccessorDeclaration(owner) && !ast.IsSetAccessorDeclaration(owner)
}

// Beside named parameters, `arguments` is deliberate: `arguments.length` tells an omitted argument from
// `undefined`, and `super(...arguments)` forwards everything. A rest parameter would replace the typed
// signature, so only functions without named parameters are reported. A TypeScript `this` parameter is a type.
func declaresNamedParameter(owner *ast.Node) bool {
	for _, parameter := range tsx.Parameters(owner) {
		name := parameter.Name()
		if parameter.AsParameterDeclaration().DotDotDotToken == nil && !(ast.IsIdentifier(name) && name.Text() == "this") {
			return true
		}
	}
	return false
}

// `dataLayer.push(arguments)` is the gtag and analytics snippet idiom: gtag reads only a real arguments object.
func isQueuedArguments(node *ast.Node) bool {
	call := tsx.Parent(node)
	for call != nil && ast.IsOuterExpression(call, ast.OEKAll) && call.Expression() == node {
		node = call
		call = tsx.Parent(node)
	}
	return ast.IsCallExpression(call) &&
		len(tsx.Arguments(call)) == 1 && tsx.Arguments(call)[0] == node &&
		ast.IsPropertyAccessExpression(call.Expression()) &&
		call.Expression().Name().Text() == "push"
}

// `callback.apply(this, arguments)` hands the whole call on unread, as memoize and debounce wrappers do.
func isForwardedThroughApply(node *ast.Node, isTest func() bool) bool {
	call := tsx.Parent(node)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Name().Text() != "apply" {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) != 2 || arguments[1] != node {
		return false
	}
	if arguments[0].Kind == ast.KindThisKeyword {
		return true
	}
	// Tests may wrap an instance method and explicitly keep its receiver:
	// obj.method = function () { return original.apply(obj, arguments) }.
	if !ast.IsIdentifier(arguments[0]) || !ast.IsReturnStatement(call.Parent) || !isTest() {
		return false
	}
	block := call.Parent.Parent
	if !ast.IsBlock(block) || len(tsx.Statements(block)) != 1 || !ast.IsFunctionExpression(block.Parent) || block.Parent.Name() != nil {
		return false
	}
	assignment := block.Parent.Parent
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	target := assignment.AsBinaryExpression().Left
	return ast.IsPropertyAccessExpression(target) && ast.IsIdentifier(target.Expression()) &&
		target.Expression().Text() == arguments[0].Text()
}

type fileScope struct {
	ownScope   bool
	modernFile bool
}

func fileScopeOf(sourceFile *ast.SourceFile, file string) fileScope {
	ownScope := ast.IsExternalModule(sourceFile) || ownScopeFile.Test(file)
	return fileScope{ownScope: ownScope, modernFile: ownScope || typescriptFile.Test(file)}
}

type reportableVarScope struct {
	fileScope
	isTest      bool
	varDisabled func(line int) bool
}

// A top-level `var` in a script file is a global that other scripts may read. A top-level `var` in a test
// is hoisted on purpose, so `vi.mock` and `jest.mock` factories can assign it before the imports run.
// `// eslint-disable-next-line no-var` and a file-wide `/* eslint-disable */` over copied code are kept.
func isReportableVar(node *ast.Node, sourceFile *ast.SourceFile, scope reportableVarScope) bool {
	topLevel := enclosingFunction(node) == nil
	if (topLevel && !scope.ownScope) || (topLevel && scope.isTest) {
		return false
	}
	line, _ := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
	return !scope.varDisabled(line+1) && lineLengthAt(sourceFile, line) <= minifiedLineLength
}

// Match only direct pass-through returns in files explicitly identified as shims.
func forwardsShimArguments(node *ast.Node, source *ast.SourceFile) bool {
	spread := node.Parent
	if !ast.IsSpreadElement(spread) || !ast.IsCallExpression(spread.Parent) || len(tsx.Arguments(spread.Parent)) != 1 {
		return false
	}
	parent := spread.Parent.Parent
	if ast.IsAwaitExpression(parent) {
		parent = parent.Parent
	}
	if !ast.IsReturnStatement(parent) {
		return false
	}
	text := source.Text()
	for comment := range scanner.GetLeadingCommentRanges(nil, text, 0) {
		if compatibilityShim.Test(text[comment.Pos():comment.End()]) {
			return true
		}
	}
	return false
}

// `// eslint-disable-next-line prefer-rest-params` keeps a deliberate use, and minified lines are not edited by hand.
func isReportableArguments(node *ast.Node, sourceFile *ast.SourceFile, restParamsDisabled func(line int) bool) bool {
	if isQueuedArguments(node) || forwardsShimArguments(node, sourceFile) {
		return false
	}
	line, _ := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
	return !restParamsDisabled(line+1) && lineLengthAt(sourceFile, line) <= minifiedLineLength
}

func thenChainContext(shape chainShape, isTest bool) string {
	if isTest {
		return testChainContext
	}
	if shape == chainShapeOneStep {
		return oneStepChainContext
	}
	if shape == chainShapeSettled {
		return settledChainContext
	}
	if shape == chainShapeObserved {
		return observedChainContext
	}
	return ""
}

// A bundler may lower an exported const arrow to a var and a trailing export list.
// Require a matching TypeScript source in the scan before treating it as output.
// The result "" is undefined.
func emittedArrowContext(node *ast.Node, source *ast.SourceFile, file string, resolve model.SpecifierResolver) string {
	declarations := node.AsVariableDeclarationList().Declarations.Nodes
	statements := tsx.Statements(source.AsNode())
	if resolve == nil || !strings.HasSuffix(file, ".mjs") || len(statements) != 2 || len(declarations) != 1 {
		return ""
	}
	statement, trailing := statements[0], statements[1]
	if tsx.Parent(node) != statement || !ast.IsExportDeclaration(trailing) || trailing.AsExportDeclaration().ModuleSpecifier != nil {
		return ""
	}
	name, initializer := declarations[0].Name(), declarations[0].Initializer()
	if !ast.IsIdentifier(name) || initializer == nil || !ast.IsArrowFunction(initializer) {
		return ""
	}
	clause := trailing.AsExportDeclaration().ExportClause
	if clause == nil || !ast.IsNamedExports(clause) || len(clause.Elements()) != 1 {
		return ""
	}
	entry := clause.Elements()[0]
	if entry.AsExportSpecifier().PropertyName != nil || entry.Name().Text() != name.Text() {
		return ""
	}
	sibling := mjsSuffix.Replace(system.NormalizeSlashes(file), func(*jsre.Match) string { return ".ts" })
	specifier := "./" + sibling[strings.LastIndex(sibling, "/")+1:]
	if resolved, found := resolve(specifier, source.FileName(), nil, nil); found && resolved == sibling {
		return "This module resembles bundled output beside a TypeScript source. Review the source before editing it."
	}
	return ""
}

// Every check below requires one of these spellings. Walk escaped identifiers
// and recovered syntax unconditionally because the tree may normalize them.
func mayUseModernSyntaxRules(reading *maintanalysis.SourceReading) bool {
	return mayRespellNames(reading.Source) || reading.Mentions(maintanalysis.MarkThen|maintanalysis.MarkPromise|
		maintanalysis.MarkVar|maintanalysis.MarkArguments|maintanalysis.MarkCallbackModule)
}

// mayRespellNames says whether the tree can hold a name that the text does not spell.
func mayRespellNames(source *ast.SourceFile) bool {
	return len(source.Diagnostics()) != 0 || strings.Contains(source.Text(), "\\")
}

// CheckModernSyntaxWith is checkModernSyntax with the two things the TS reaches for through imports: fileSystem for
// the project probes of testPathKindInProject (nil classifies the path alone, which differs only for an absolute
// file name inside a workspace whose package.json marks test directories) and isolatedChecker for the checker of
// the file checked alone (nil resolves imports syntactically).
func CheckModernSyntaxWith(
	fileSystem vfs.FS,
	isolatedChecker func() *checker.Checker,
	sourceFile *ast.SourceFile,
	file string,
	resolve model.SpecifierResolver,
) []*rule.Finding {
	return CheckModernSyntaxOf(fileSystem, isolatedChecker, maintanalysis.ReadSource(sourceFile), file, resolve)
}

// CheckModernSyntaxOf is CheckModernSyntaxWith for a caller whose other checks share the reading.
func CheckModernSyntaxOf(
	fileSystem vfs.FS,
	isolatedChecker func() *checker.Checker,
	reading *maintanalysis.SourceReading,
	file string,
	resolve model.SpecifierResolver,
) []*rule.Finding {
	if !mayUseModernSyntaxRules(reading) {
		return []*rule.Finding{}
	}
	return checkModernSyntaxCandidates(fileSystem, isolatedChecker, reading, file, resolve)
}

// The nodes that hold a promise chain, a promise wrapper or a var, and those that can also name `arguments`.
var (
	modernSyntaxKinds = maintanalysis.KindsOf(ast.KindAwaitExpression, ast.KindReturnStatement, ast.KindArrowFunction,
		ast.KindNewExpression, ast.KindVariableDeclarationList)
	modernSyntaxAndNameKinds = maintanalysis.KindsOf(ast.KindAwaitExpression, ast.KindReturnStatement, ast.KindArrowFunction,
		ast.KindNewExpression, ast.KindVariableDeclarationList, ast.KindIdentifier)
	callKind = maintanalysis.KindsOf(ast.KindCallExpression)
)

func checkModernSyntaxCandidates(
	fileSystem vfs.FS,
	isolatedChecker func() *checker.Checker,
	reading *maintanalysis.SourceReading,
	file string,
	resolve model.SpecifierResolver,
) []*rule.Finding {
	sourceFile := reading.Source
	if architecture.IsExcludedSource(file, sourceFile) || buildOutputPath.Test(system.NormalizeSlashes(file)) {
		return []*rule.Finding{}
	}
	if maintanalysis.IsBundledLibrary(sourceFile) {
		return []*rule.Finding{}
	}
	scope := fileScopeOf(sourceFile, file)
	isTest := sync.OnceValue(func() bool {
		return testPathKindOfSource(fileSystem, sourceFile, file) != sharedmisc.TestPathNone
	})
	varDisabled := reading.EslintDisabledLines(noVarRules, true)
	restParamsDisabled := reading.EslintDisabledLines(preferRestParamsRules, true)
	lint := lintSettingsOf(fileSystem, sourceFile, file)
	findings := []*rule.Finding{}
	wrappers := []*ast.Node{}
	argumentsOwners := jskit.NewMap[*ast.Node, *ast.Node]()
	kinds := modernSyntaxKinds
	if reading.Mentions(maintanalysis.MarkArguments) || mayRespellNames(sourceFile) {
		kinds = modernSyntaxAndNameKinds
	}
	reading.EachNode(kinds, func(node *ast.Node) {
		if shape := thenChainShape(node); shape != chainShapeNone {
			findings = append(findings, modernSyntaxFindingAt(sourceFile, file, node, thenChainRule, thenChainContext(shape, isTest())))
		}
		if isRedundantPromiseWrapper(node) {
			wrappers = append(wrappers, node)
		}
		if !scope.modernFile {
			return
		}
		if isFunctionScopedVar(node) && isReportableVar(node, sourceFile, reportableVarScope{fileScope: scope, isTest: isTest(), varDisabled: varDisabled}) {
			findings = append(findings, modernSyntaxFindingAt(sourceFile, file, node, varRule,
				cmp.Or(emittedArrowContext(node, sourceFile, file, resolve), lint.switchedOffReason(noVarRules[0]))))
		}
		if isArgumentsReference(node) && !isForwardedThroughApply(node, isTest) && isReportableArguments(node, sourceFile, restParamsDisabled) {
			owner := argumentsOwner(node)
			if owner != nil && acceptsRestParameter(owner) && !declaresNamedParameter(owner) && !argumentsOwners.Has(owner) {
				argumentsOwners.Set(owner, node)
			}
		}
	})
	if len(wrappers) > 0 && !declaresName(sourceFile, promiseName, []string{}) {
		for _, node := range wrappers {
			findings = append(findings, modernSyntaxFindingAt(sourceFile, file, node, promiseWrapperRule, queuedCommandContext(node)))
		}
	}
	if argumentsOwners.Len() > 0 && !declaresName(sourceFile, argumentsName, []string{}) {
		for _, node := range argumentsOwners.Values() {
			advice, reason := argumentsAdvice(node)
			findings = append(findings, modernSyntaxFindingAt(sourceFile, file, node, advice,
				cmp.Or(reason, forwardedArgumentsContext(argumentsOwner(node)), lint.switchedOffReason(preferRestParamsRules[0]))))
		}
	}
	findings = append(findings, checkNodeCallbackApis(isolatedChecker, reading, file)...)
	jskit.SortStable(findings, func(left *rule.Finding, right *rule.Finding) int {
		if left.Line() != right.Line() {
			return left.Line() - right.Line()
		}
		return left.Column() - right.Column()
	})
	return findings
}

// testPathKindOfSource is testPathKindInProject(sourceFile.fileName, () => file). Without a file system the project
// probes of an absolute file name are skipped: the path is classified alone, relative to the scan as the TS does when
// no package root is found.
func testPathKindOfSource(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) sharedmisc.TestPathKind {
	if fileSystem != nil {
		return sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), func(string) string { return file })
	}
	fileName := system.NormalizeSlashes(sourceFile.FileName())
	if nodepath.Posix.IsAbsolute(fileName) || nodepath.Win32.IsAbsolute(fileName) {
		return sharedmisc.TestPathKindOf(file)
	}
	return sharedmisc.TestPathKindOf(sourceFile.FileName())
}
