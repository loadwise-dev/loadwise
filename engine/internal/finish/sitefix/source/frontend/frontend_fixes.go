package frontend

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const changeDetectionEnum = "ChangeDetectionStrategy"
const maxTypedPipeOperators = 9

var (
	abortControllerPattern = jsre.MustCompile(`\bAbortController\b`, "")
	readOnlyMethodsPattern = jsre.MustCompile(`^(?:GET|HEAD|OPTIONS)$`, "i")
	barrelIgnoreComment    = jsre.MustCompile(`@ts-|eslint|prettier-ignore|biome-ignore|webpack|vite-ignore`, "")
	defaultSubpathPackages = map[string]bool{
		"lodash":              true,
		"lodash-es":           true,
		"@mui/icons-material": true,
	}
	globalEventTargets = []string{"window", "document", "globalThis"}
)

func bindsEnumTypeOnly(source *ast.SourceFile) bool {
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		clause := stmt.AsImportDeclaration().ImportClause
		if clause != nil && clause.IsTypeOnly() && strings.Contains(fixkit.TextOf(source, clause), changeDetectionEnum) {
			return true
		}
	}
	return false
}

func changeDetectionImportEdits(source *ast.SourceFile) ([]sitefix.Edit, bool) {
	var named []*ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		decl := stmt.AsImportDeclaration()
		if !ast.IsStringLiteralLike(decl.ModuleSpecifier) {
			continue
		}
		clause := decl.ImportClause
		if decl.ModuleSpecifier.Text() != "@angular/core" || clause == nil || clause.IsTypeOnly() {
			continue
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings != nil && ast.IsNamedImports(bindings) {
			named = append(named, bindings.AsNamedImports().Elements.Nodes...)
		}
	}
	if bindsEnumTypeOnly(source) {
		return nil, false
	}
	for _, el := range named {
		spec := el.AsImportSpecifier()
		imported := spec.Name()
		if spec.PropertyName != nil {
			imported = spec.PropertyName
		}
		if imported.Text() == changeDetectionEnum {
			if spec.PropertyName != nil || spec.IsTypeOnly {
				return nil, false
			}
			return []sitefix.Edit{}, true
		}
	}
	if len(named) == 0 || fixkit.NameTaken(source, changeDetectionEnum) {
		return nil, false
	}
	last := named[len(named)-1]
	return []sitefix.Edit{{
		Start:   last.End(),
		End:     last.End(),
		NewText: ", " + changeDetectionEnum,
	}}, true
}

func angularOnPushFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	decorator := fixkit.Ancestor(input.Node, ast.IsDecorator)
	if decorator == nil {
		return nil
	}
	expr := decorator.Expression()
	if !ast.IsCallExpression(expr) {
		return nil
	}
	args := tsx.Arguments(expr)
	if len(args) == 0 || !ast.IsObjectLiteralExpression(args[0]) {
		return nil
	}
	metadata := args[0]
	// Only insert into directly declared metadata. A spread can replace the
	// template used to decide whether switching to OnPush is appropriate.
	for _, property := range metadata.Properties() {
		if key, known := coresyntaxast.StaticPropertyName(property.Name(), nil); !known || key == "changeDetection" {
			return nil
		}
	}
	importEdits, ok := changeDetectionImportEdits(source)
	if !ok {
		return nil
	}
	insertAt := fixkit.Start(source, metadata) + 1
	suffix := " "
	if len(metadata.Properties()) > 0 {
		suffix = ","
	}
	property := " changeDetection: " + changeDetectionEnum + ".OnPush" + suffix
	edits := make([]sitefix.Edit, 0, len(importEdits)+1)
	edits = append(edits, importEdits...)
	edits = append(edits, sitefix.Edit{Start: insertAt, End: insertAt, NewText: property})
	return &sitefix.Result{
		Edits: edits,
		Note:  "Enabled `ChangeDetectionStrategy.OnPush`.",
	}
}

// Only a comparison with the rejection's name tells us which branch runs on
// cancellation. A comment, log message or check on another error cannot.
func abortCondition(test *ast.Node, caught string) (whenTrue, known bool) {
	test = callsyntax.SkipOuterExpressions(test)
	if ast.IsPrefixUnaryExpression(test) && test.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		match, ok := abortCondition(test.AsPrefixUnaryExpression().Operand, caught)
		return !match, ok
	}
	if !ast.IsBinaryExpression(test) {
		return false, false
	}
	comparison := test.AsBinaryExpression()
	switch comparison.OperatorToken.Kind {
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken:
		whenTrue = true
	case ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
		whenTrue = false
	default:
		return false, false
	}
	name := callsyntax.SkipOuterExpressions(comparison.Left)
	value := callsyntax.SkipOuterExpressions(comparison.Right)
	if ast.IsStringLiteralLike(name) {
		name, value = value, name
	}
	if !ast.IsStringLiteralLike(value) || value.Text() != "AbortError" {
		return false, false
	}
	if key, _ := coresyntaxast.StaticMemberName(name); key != "name" {
		return false, false
	}
	receiver := callsyntax.SkipOuterExpressions(name.Expression())
	return whenTrue, ast.IsIdentifier(receiver) && receiver.Text() == caught
}

func returnsWithoutRejecting(value *ast.Node) bool {
	if value == nil {
		return true
	}
	value = callsyntax.SkipOuterExpressions(value)
	return value.Kind == ast.KindNullKeyword || value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindTrueKeyword ||
		ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || ast.IsIdentifier(value) && value.Text() == "undefined"
}

func isCancellationSafeBody(node *ast.Node) bool {
	var body, binding *ast.Node
	switch {
	case ast.IsArrowFunction(node), ast.IsFunctionExpression(node):
		parameters := tsx.Parameters(node)
		if len(parameters) != 1 || parameters[0].AsParameterDeclaration().DotDotDotToken != nil {
			return false
		}
		binding = parameters[0].Name()
		body = node.Body()
	case ast.IsCatchClause(node):
		if declaration := node.AsCatchClause().VariableDeclaration; declaration != nil {
			binding = declaration.Name()
		}
		body = node.AsCatchClause().Block
	default:
		return false
	}
	if body == nil || binding == nil || !ast.IsIdentifier(binding) {
		return false
	}
	if !ast.IsBlock(body) {
		return handlesAbortExpression(body, binding.Text())
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 {
		return false
	}
	first := statements[0]
	if ast.IsReturnStatement(first) && first.Expression() != nil {
		return handlesAbortExpression(first.Expression(), binding.Text())
	}
	if !ast.IsIfStatement(first) {
		return false
	}
	positive, known := abortCondition(first.Expression(), binding.Text())
	if !known {
		return false
	}
	branch := first.AsIfStatement().ThenStatement
	if !positive {
		branch = first.AsIfStatement().ElseStatement
	}
	if branch == nil || ast.IsBlock(branch) && len(tsx.Statements(branch)) == 0 {
		return len(statements) == 1
	}
	if ast.IsBlock(branch) {
		branch = tsx.Statements(branch)[0]
	}
	return ast.IsReturnStatement(branch) && returnsWithoutRejecting(branch.Expression())
}

func handlesAbortExpression(value *ast.Node, caught string) bool {
	value = callsyntax.SkipOuterExpressions(value)
	if ast.IsConditionalExpression(value) {
		choice := value.AsConditionalExpression()
		positive, known := abortCondition(choice.Condition, caught)
		if !known {
			return false
		}
		if positive {
			return returnsWithoutRejecting(choice.WhenTrue)
		}
		return returnsWithoutRejecting(choice.WhenFalse)
	}
	if ast.IsBinaryExpression(value) {
		operation := value.AsBinaryExpression()
		positive, known := abortCondition(operation.Left, caught)
		return known && (positive && operation.OperatorToken.Kind == ast.KindBarBarToken ||
			!positive && operation.OperatorToken.Kind == ast.KindAmpersandAmpersandToken)
	}
	return false
}

func isTerminalChainCall(chainCall *ast.Node) bool {
	current := chainCall
	for {
		parent := tsx.Parent(current)
		if parent != nil && ast.IsParenthesizedExpression(parent) {
			current = parent
			continue
		}
		return !(parent != nil && ast.IsPropertyAccessExpression(parent) && parent.Expression() == current)
	}
}

func isNullishArgument(arg *ast.Node) bool {
	if arg == nil {
		return false
	}
	unwrapped := callsyntax.SkipOuterExpressions(arg)
	return unwrapped.Kind == ast.KindNullKeyword || (ast.IsIdentifier(unwrapped) && unwrapped.Text() == "undefined")
}

func isAwaitCaughtByCancellationSafeCatch(awaitNode, effectCallback *ast.Node) bool {
	child := awaitNode
	for ancestorNode := tsx.Parent(awaitNode); ancestorNode != nil && ancestorNode != effectCallback; child, ancestorNode = ancestorNode, tsx.Parent(ancestorNode) {
		if ast.IsFunctionLike(ancestorNode) {
			return false
		}
		if ast.IsTryStatement(ancestorNode) {
			tryStmt := ancestorNode.AsTryStatement()
			if tryStmt.TryBlock == child && tryStmt.CatchClause != nil {
				return isCancellationSafeBody(tryStmt.CatchClause)
			}
		}
	}
	return false
}

// endsInSafeHandler: the call is the last of its chain and handles rejections in a cancellation-safe way.
func endsInSafeHandler(chainCall *ast.Node, method string) bool {
	args := tsx.Arguments(chainCall)
	if method == "catch" &&
		len(args) > 0 &&
		isCancellationSafeBody(callsyntax.SkipOuterExpressions(args[0])) &&
		isTerminalChainCall(chainCall) {
		return true
	}
	return method == "then" &&
		len(args) > 1 &&
		isNullishArgument(args[0]) &&
		isCancellationSafeBody(callsyntax.SkipOuterExpressions(args[1])) &&
		isTerminalChainCall(chainCall)
}

// chainedCall is the call of a method that access reads from object, or nil.
func chainedCall(access, object *ast.Node) *ast.Node {
	if !ast.IsPropertyAccessExpression(access) || access.Expression() != object {
		return nil
	}
	call := tsx.Parent(access)
	if call == nil || !ast.IsCallExpression(call) || call.Expression() != access {
		return nil
	}
	return call
}

func hasCancellationAwareHandler(fetchCall, effectCallback *ast.Node) bool {
	current := fetchCall
	for {
		parent := tsx.Parent(current)
		if parent == nil || parent == effectCallback {
			break
		}
		if ast.IsParenthesizedExpression(parent) {
			current = parent
			continue
		}
		if chainCall := chainedCall(parent, current); chainCall != nil {
			if endsInSafeHandler(chainCall, parent.Name().Text()) {
				return true
			}
			current = chainCall
			continue
		}
		if ast.IsAwaitExpression(parent) {
			return isAwaitCaughtByCancellationSafeCatch(parent, effectCallback)
		}
		break
	}
	return false
}

func returnEntersFinallyAfter(node, root *ast.Node, targetStart int) bool {
	child := node
	for parent := tsx.Parent(node); child != root && parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsTryStatement(parent) {
			tryStmt := parent.AsTryStatement()
			if child != tryStmt.FinallyBlock && tryStmt.FinallyBlock != nil && tryStmt.FinallyBlock.End() >= targetStart {
				return true
			}
		}
	}
	return false
}

func hasEffectExitSince(root *ast.Node, targetStart int) bool {
	exits := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil || exits || (node != root && ast.IsFunctionLike(node)) {
			return
		}
		if ast.IsReturnStatement(node) && (node.End() >= targetStart || returnEntersFinallyAfter(node, root, targetStart)) {
			exits = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return exits
}

func effectCleanup(source *ast.SourceFile, body *ast.Node, cleanup string) sitefix.Edit {
	text := source.Text()
	closePos := body.End() - 1
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	inline := jskit.Trim(text[fixkit.LineStart(text, closePos):closePos])
	indent := fixkit.IndentationAt(text, closePos)
	prefix := ""
	if inline != "" {
		prefix = eol + indent
	}
	return sitefix.Edit{
		Start:   closePos,
		End:     closePos,
		NewText: prefix + "  return () => " + cleanup + ";" + eol + indent,
	}
}

func effectBodyIndentation(body *ast.Node, source *ast.SourceFile) string {
	text := source.Text()
	stmts := tsx.Statements(body)
	if len(stmts) > 0 {
		firstStart := fixkit.Start(source, stmts[0])
		if fixkit.LineStart(text, firstStart) > fixkit.Start(source, body) {
			return fixkit.IndentationAt(text, firstStart)
		}
	}
	return fixkit.IndentationAt(text, body.End()-1) + "  "
}

func canAddFetchSignal(options *ast.Node) bool {
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, prop := range options.Properties() {
		name := prop.Name()
		if name == nil || ast.IsComputedPropertyName(name) || name.Text() == "signal" {
			return false
		}
		if name.Text() != "method" {
			continue
		}
		if !ast.IsPropertyAssignment(prop) {
			return false
		}
		init := callsyntax.SkipOuterExpressions(prop.Initializer())
		if !ast.IsStringLiteralLike(init) || !readOnlyMethodsPattern.Test(init.Text()) {
			return false
		}
	}
	return true
}

// fetch(new Request(...)) inherits both the method and the signal. Replacing
// that signal can cancel a write or sever the caller's cancellation handling.
func canAbortRequest(input *ast.Node) bool {
	if !ast.IsNewExpression(input) {
		return true
	}
	constructor := callsyntax.SkipOuterExpressions(input.Expression())
	if ast.IsIdentifier(constructor) && constructor.Text() == "URL" {
		return true
	}
	arguments := tsx.Arguments(input)
	if !ast.IsIdentifier(constructor) || constructor.Text() != "Request" || len(arguments) == 0 || len(arguments) > 2 {
		return false
	}
	url := callsyntax.SkipOuterExpressions(arguments[0])
	if !ast.IsStringLiteralLike(url) && !ast.IsTemplateExpression(url) {
		return false
	}
	return len(arguments) == 1 || canAddFetchSignal(callsyntax.SkipOuterExpressions(arguments[1]))
}

func hasModifier(node *ast.Node, kind ast.Kind) bool {
	if !ast.CanHaveModifiers(node) {
		return false
	}
	mods := node.Modifiers()
	if mods == nil {
		return false
	}
	for _, mod := range mods.Nodes {
		if mod.Kind == kind {
			return true
		}
	}
	return false
}

func reactFetchAbortFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	fetchCall := fixkit.CalleeCall(input.Node)
	if fetchCall == nil {
		return nil
	}
	args := tsx.Arguments(fetchCall)
	if len(args) == 0 || len(args) > 2 {
		return nil
	}
	for _, arg := range args {
		if ast.IsSpreadElement(arg) {
			return nil
		}
	}
	if !canAbortRequest(callsyntax.SkipOuterExpressions(args[0])) || len(args) == 2 && !canAddFetchSignal(callsyntax.SkipOuterExpressions(args[1])) {
		return nil
	}
	effectCall := fixkit.Ancestor(fetchCall, func(candidate *ast.Node) bool {
		return ast.IsCallExpression(candidate) &&
			ast.IsIdentifier(candidate.Expression()) &&
			candidate.Expression().Text() == "useEffect"
	})
	if effectCall == nil {
		return nil
	}
	effectArgs := tsx.Arguments(effectCall)
	if len(effectArgs) == 0 {
		return nil
	}
	callback := effectArgs[0]
	if (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) ||
		hasModifier(callback, ast.KindAsyncKeyword) ||
		callback.Body() == nil ||
		!ast.IsBlock(callback.Body()) {
		return nil
	}
	body := callback.Body()
	fetchInNested := fixkit.Ancestor(fetchCall, ast.IsFunctionLike) != callback
	targetStart := fixkit.Start(source, fetchCall)
	if fetchInNested {
		targetStart = 0
	}
	if hasEffectExitSince(body, targetStart) || abortControllerPattern.Test(fixkit.TextOf(source, body)) {
		return nil
	}
	controller, ok := fixkit.FreshName(source, "controller", nil)
	if !ok {
		return nil
	}
	signal := "signal: " + controller + ".signal"
	var edits []sitefix.Edit
	openBrace := fixkit.Start(source, body) + 1
	edits = append(edits, sitefix.Edit{
		Start:   openBrace,
		End:     openBrace,
		NewText: "\n" + effectBodyIndentation(body, source) + "const " + controller + " = new AbortController();",
	})
	if len(args) == 1 {
		edits = append(edits, fixkit.AddOptionsArgument(source, fetchCall, signal))
	} else {
		opts := callsyntax.SkipOuterExpressions(args[1])
		edits = append(edits, fixkit.AddProperty(source, opts, signal))
	}
	edits = append(edits, effectCleanup(source, body, controller+".abort()"))
	cancellationAware := hasCancellationAwareHandler(fetchCall, callback)
	res := &sitefix.Result{
		Edits: edits,
		Note:  "Creates an `AbortController`, passes `controller.signal` to `fetch()`, and aborts on unmount.",
	}
	if !cancellationAware {
		res.RequiresReview = true
		res.Note = "Creates an `AbortController`, passes `controller.signal` to `fetch()`, and aborts on unmount. Aborting rejects with `AbortError`; verify rejection handling so unmount does not trigger unhandled rejections."
	}
	return res
}

func containsReturn(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsReturnStatement(node) {
		return true
	}
	return tsx.ForEachChildUntil(node, containsReturn)
}

// A registration shared with another owner may still be in use after the
// component unmounts. Require a fresh function local to this effect.
func localListenerBinding(body, call, handler *ast.Node) *ast.Node {
	for _, statement := range tsx.Statements(body) {
		if ast.IsFunctionDeclaration(statement) && statement.Body() != nil && statement.Name() != nil &&
			statement.Name().Text() == handler.Text() {
			return statement.Name()
		}
		if !ast.IsVariableStatement(statement) || statement.End() > call.Pos() {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			name := declaration.Name()
			if !ast.IsIdentifier(name) || name.Text() != handler.Text() || !coresyntaxast.IsConstDeclaration(declaration) || declaration.Initializer() == nil {
				continue
			}
			value := callsyntax.SkipOuterExpressions(declaration.Initializer())
			if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
				return name
			}
		}
	}
	return nil
}

func stableListenerHandler(body, call, handler *ast.Node) bool {
	binding := localListenerBinding(body, call, handler)
	if binding == nil {
		return false
	}
	// Allow an initial call such as onResize(). Any other use, including a
	// rebind inside a nested callback, needs a manual lifetime check.
	var otherUse func(*ast.Node) bool
	otherUse = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node.Text() == handler.Text() && node != binding && node != handler {
			parent := tsx.Parent(node)
			return !ast.IsCallExpression(parent) || parent.Expression() != node
		}
		return tsx.ForEachChildUntil(node, otherUse)
	}
	return !tsx.ForEachChildUntil(body, otherUse)
}

func domListenerCleanupFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "addEventListener" {
		return nil
	}
	args := tsx.Arguments(call)
	if len(args) < 2 || len(args) > 3 {
		return nil
	}
	eventArg, handlerArg := args[0], args[1]
	target := callee.Expression()
	if !ast.IsStringLiteralLike(eventArg) ||
		!ast.IsIdentifier(handlerArg) ||
		!ast.IsIdentifier(target) ||
		!slices.Contains(globalEventTargets, target.Text()) {
		return nil
	}
	var optionsArg *ast.Node
	if len(args) >= 3 {
		optionsArg = args[2]
	}
	capture, known := frontendlifecycle.ListenerCapture(optionsArg)
	if !known {
		return nil
	}
	effectCall := fixkit.Ancestor(call, func(candidate *ast.Node) bool {
		return ast.IsCallExpression(candidate) &&
			ast.IsIdentifier(candidate.Expression()) &&
			candidate.Expression().Text() == "useEffect"
	})
	if effectCall == nil {
		return nil
	}
	effectArgs := tsx.Arguments(effectCall)
	if len(effectArgs) == 0 {
		return nil
	}
	callback := effectArgs[0]
	if (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) ||
		hasModifier(callback, ast.KindAsyncKeyword) ||
		callback.Body() == nil ||
		!ast.IsBlock(callback.Body()) {
		return nil
	}
	body := callback.Body()
	parent := tsx.Parent(call)
	if parent == nil || !ast.IsExpressionStatement(parent) || tsx.Parent(parent) != body || !stableListenerHandler(body, call, handlerArg) {
		return nil
	}
	for _, stmt := range tsx.Statements(body) {
		if containsReturn(stmt) {
			return nil
		}
	}
	receiver := fixkit.TextOf(source, target)
	captureSuffix := ""
	if capture {
		captureSuffix = ", true"
	}
	cleanup := receiver + ".removeEventListener(" + fixkit.TextOf(source, eventArg) + ", " + handlerArg.Text() + captureSuffix + ")"
	return &sitefix.Result{
		Edits: []sitefix.Edit{effectCleanup(source, body, cleanup)},
		Note:  "Adds a cleanup function that calls `removeEventListener` on unmount.",
	}
}

func takeUntilDestroyedLocalName(source *ast.SourceFile) string {
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		decl := stmt.AsImportDeclaration()
		clause := decl.ImportClause
		if clause == nil || clause.IsTypeOnly() || !ast.IsStringLiteral(decl.ModuleSpecifier) {
			continue
		}
		if decl.ModuleSpecifier.Text() != "@angular/core/rxjs-interop" {
			continue
		}
		named := clause.AsImportClause().NamedBindings
		if named == nil || !ast.IsNamedImports(named) {
			continue
		}
		for _, el := range named.AsNamedImports().Elements.Nodes {
			spec := el.AsImportSpecifier()
			if spec.IsTypeOnly {
				continue
			}
			imported := spec.Name()
			if spec.PropertyName != nil {
				imported = spec.PropertyName
			}
			if imported.Text() == "takeUntilDestroyed" {
				return spec.Name().Text()
			}
		}
	}
	return ""
}

func destroyRefLocalName(source *ast.SourceFile) string {
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		decl := stmt.AsImportDeclaration()
		clause := decl.ImportClause
		if clause == nil || !ast.IsStringLiteral(decl.ModuleSpecifier) {
			continue
		}
		if decl.ModuleSpecifier.Text() != "@angular/core" {
			continue
		}
		named := clause.AsImportClause().NamedBindings
		if named == nil || !ast.IsNamedImports(named) {
			continue
		}
		for _, el := range named.AsNamedImports().Elements.Nodes {
			spec := el.AsImportSpecifier()
			imported := spec.Name()
			if spec.PropertyName != nil {
				imported = spec.PropertyName
			}
			if imported.Text() == "DestroyRef" {
				return spec.Name().Text()
			}
		}
	}
	return ""
}

func isDestroyRefType(typeNode *ast.Node, destroyRefName string) bool {
	if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
		return false
	}
	typeName := typeNode.AsTypeReferenceNode().TypeName
	return ast.IsIdentifier(typeName) && typeName.Text() == destroyRefName
}

func isInjectDestroyRefCall(expr *ast.Node, destroyRefName string) bool {
	if expr == nil || !ast.IsCallExpression(expr) {
		return false
	}
	if !ast.IsIdentifier(expr.Expression()) || expr.Expression().Text() != "inject" {
		return false
	}
	args := tsx.Arguments(expr)
	return len(args) == 1 && ast.IsIdentifier(args[0]) && args[0].Text() == destroyRefName
}

func findDestroyRefParameterProperty(constructor *ast.Node, destroyRefName string) string {
	for _, param := range tsx.Parameters(constructor) {
		if !ast.IsParameterPropertyDeclaration(param, constructor) {
			continue
		}
		if ast.IsIdentifier(param.Name()) && isDestroyRefType(param.Type(), destroyRefName) {
			return param.Name().Text()
		}
	}
	return ""
}

func findDestroyRefMember(call *ast.Node, destroyRefName string) string {
	cls := fixkit.Ancestor(call, ast.IsClassLike)
	if cls == nil {
		return ""
	}
	for _, member := range cls.Members() {
		if ast.IsPropertyDeclaration(member) &&
			ast.IsIdentifier(member.Name()) &&
			!hasModifier(member, ast.KindStaticKeyword) {
			prop := member.AsPropertyDeclaration()
			if isInjectDestroyRefCall(prop.Initializer, destroyRefName) ||
				(isDestroyRefType(prop.Type, destroyRefName) && prop.QuestionToken() == nil && prop.Initializer != nil) {
				return member.Name().Text()
			}
		}
		if ast.IsConstructorDeclaration(member) {
			if name := findDestroyRefParameterProperty(member, destroyRefName); name != "" {
				return name
			}
		}
	}
	return ""
}

func isStaticClassMember(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsPropertyDeclaration(current) || ast.IsMethodDeclaration(current) || ast.IsAccessor(current) {
			return hasModifier(current, ast.KindStaticKeyword)
		}
		if ast.IsClassLike(current) {
			return false
		}
	}
	return false
}

func hasLexicalClassReceiver(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionDeclaration(current) || ast.IsFunctionExpression(current) {
			return false
		}
		if ast.IsMethodDeclaration(current) ||
			ast.IsConstructorDeclaration(current) ||
			ast.IsPropertyDeclaration(current) ||
			ast.IsAccessor(current) {
			return !hasModifier(current, ast.KindStaticKeyword)
		}
		if ast.IsClassLike(current) {
			return false
		}
	}
	return false
}

func isInAngularInjectionContext(call *ast.Node) bool {
	for current := tsx.Parent(call); current != nil; current = tsx.Parent(current) {
		if ast.IsConstructorDeclaration(current) {
			return true
		}
		if ast.IsPropertyDeclaration(current) {
			return !hasModifier(current, ast.KindStaticKeyword)
		}
		if ast.IsMethodDeclaration(current) ||
			ast.IsFunctionDeclaration(current) ||
			ast.IsArrowFunction(current) ||
			ast.IsFunctionExpression(current) ||
			ast.IsGetAccessorDeclaration(current) ||
			ast.IsSetAccessorDeclaration(current) {
			return false
		}
	}
	return false
}

func angularSubscribeCleanupFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	localTakeUntilDestroyed := takeUntilDestroyedLocalName(source)
	if localTakeUntilDestroyed == "" {
		return nil
	}
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "subscribe" {
		return nil
	}
	if isStaticClassMember(call) {
		return nil
	}
	destroyRefArg := ""
	if !isInAngularInjectionContext(call) {
		if !hasLexicalClassReceiver(call) {
			return nil
		}
		destroyRefName := destroyRefLocalName(source)
		memberName := ""
		if destroyRefName != "" {
			memberName = findDestroyRefMember(call, destroyRefName)
		}
		if memberName == "" {
			return nil
		}
		destroyRefArg = "this." + memberName
	}
	operatorCall := localTakeUntilDestroyed + "(" + destroyRefArg + ")"
	note := "Pipes through `" + operatorCall + "` so the subscription completes when the component is destroyed."
	access := callee.AsPropertyAccessExpression()
	receiver := access.Expression
	if access.QuestionDotToken == nil &&
		ast.IsCallExpression(receiver) &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(receiver.Expression())) &&
		tsx.Unreparse(receiver.Expression()).Name().Text() == "pipe" {
		pipeArgs := tsx.Arguments(receiver)
		if len(pipeArgs) >= maxTypedPipeOperators {
			return &sitefix.Result{
				Edits: []sitefix.Edit{{
					Start:   receiver.End(),
					End:     receiver.End(),
					NewText: ".pipe(" + operatorCall + ")",
				}},
				Note: note,
			}
		}
		insertPos := receiver.End() - 1
		prefix := ""
		if len(pipeArgs) > 0 {
			insertPos = pipeArgs[len(pipeArgs)-1].End()
			prefix = ", "
		}
		return &sitefix.Result{
			Edits: []sitefix.Edit{{
				Start:   insertPos,
				End:     insertPos,
				NewText: prefix + operatorCall,
			}},
			Note: note,
		}
	}
	op := "."
	if access.QuestionDotToken != nil {
		op = "?."
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, receiver, fixkit.TextOf(source, receiver)+op+"pipe("+operatorCall+")")},
		Note:  note,
	}
}

func barrelHeavyImportFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil || input.Finding == nil {
		return nil
	}
	source := input.File.Source
	declNode := fixkit.Ancestor(input.Node, ast.IsImportDeclaration)
	if declNode == nil {
		return nil
	}
	decl := declNode.AsImportDeclaration()
	if !ast.IsStringLiteral(decl.ModuleSpecifier) {
		return nil
	}
	pkg := decl.ModuleSpecifier.Text()
	clause := decl.ImportClause
	if clause == nil || clause.Name() != nil || clause.IsTypeOnly() || decl.Attributes != nil {
		return nil
	}
	named := clause.AsImportClause().NamedBindings
	if named == nil || !ast.IsNamedImports(named) {
		return nil
	}
	evidence, ok := input.Finding.Get("barrelPreview").(*jsv.Object)
	if !ok || evidence == nil {
		return nil
	}
	original := fixkit.TextOf(source, declNode)
	before, ok := evidence.Get("before").(string)
	if !ok || before != original {
		return nil
	}
	subpaths, ok := evidence.Get("subpaths").(*jsv.Object)
	if !ok || subpaths == nil {
		return nil
	}
	var comments []string
	scan := scanner.NewScanner()
	scan.SetSkipTrivia(false)
	scan.SetScriptTarget(core.ScriptTargetLatest)
	scan.SetLanguageVariant(core.LanguageVariantStandard)
	scan.SetText(original)
	for token := scan.Scan(); token != ast.KindEndOfFile; token = scan.Scan() {
		if token != ast.KindSingleLineCommentTrivia && token != ast.KindMultiLineCommentTrivia {
			continue
		}
		comment := scan.TokenText()
		if barrelIgnoreComment.Test(comment) {
			return nil
		}
		comments = append(comments, comment)
	}
	quote := fixkit.TextOf(source, decl.ModuleSpecifier)[:1]
	var imports []string
	for _, el := range named.AsNamedImports().Elements.Nodes {
		spec := el.AsImportSpecifier()
		imported := spec.Name().Text()
		if spec.PropertyName != nil {
			imported = spec.PropertyName.Text()
		}
		local := fixkit.TextOf(source, spec.Name())
		namedImport := local
		if spec.PropertyName != nil {
			namedImport = fixkit.TextOf(source, spec.PropertyName) + " as " + local
		}
		if spec.IsTypeOnly {
			imports = append(imports, "import type { "+namedImport+" } from "+quote+pkg+quote+";")
			continue
		}
		destination, ok := subpaths.Get(imported).(string)
		if !ok || (destination != pkg+"/"+imported && destination != pkg+"/"+imported+".js") {
			return nil
		}
		binding := "{ " + namedImport + " }"
		if defaultSubpathPackages[pkg] {
			binding = local
		}
		imports = append(imports, "import "+binding+" from "+quote+destination+quote+";")
	}
	offset := fixkit.Start(source, declNode)
	fileText := source.Text()
	prefix := fileText[fixkit.LineStart(fileText, offset):offset]
	indent := ""
	if jskit.Trim(prefix) == "" {
		indent = prefix
	}
	all := make([]string, 0, len(comments)+len(imports))
	all = append(all, comments...)
	all = append(all, imports...)
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(source, declNode, strings.Join(all, "\n"+indent))},
		Note:           "The project resolves every subpath to the same export. Review the import change in the client build.",
		RequiresReview: true,
	}
}
