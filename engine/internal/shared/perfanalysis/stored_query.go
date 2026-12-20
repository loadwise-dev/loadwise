// Port of lib/performance/analysis/stored-query.ts.
// Track local lazy query handles only through immutable bindings in the same block.
package perfanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type callbackKind string

const (
	callbackUnrelated callbackKind = "unrelated"
	callbackReturns   callbackKind = "returns"
	callbackConsumes  callbackKind = "consumes"
	callbackEscapes   callbackKind = "escapes"
)

type stepOutcome string

const (
	stepRead     stepOutcome = "read"
	stepEscaped  stepOutcome = "escaped"
	stepContinue stepOutcome = "continue"
)

type trackingContext struct {
	checker   *checker.Checker
	aliases   map[*ast.Symbol]bool
	callbacks map[*ast.Symbol]callbackKind
	// The names of the tracked symbols, so other identifiers skip the checker.
	names    map[string]bool
	consumes func(reference *ast.Node) bool
}

func addAlias(ctx *trackingContext, alias *ast.Symbol) {
	ctx.aliases[alias] = true
	ctx.names[alias.Name] = true
}

type constDeclaration struct {
	name  *ast.Node
	value *ast.Node
}

func constDeclarationInfo(declaration *ast.Node) *constDeclaration {
	if declaration.Initializer() == nil || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	return &constDeclaration{name: declaration.Name(), value: ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)}
}

func isConstStatement(node *ast.Node) bool {
	return ast.IsVariableStatement(node) && node.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst != 0
}

func invokedFunctionCall(node *ast.Node) *ast.Node {
	function := coresyntaxast.OuterParentheses(node)
	parent := tsx.Parent(function)
	if ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == function {
		return parent
	}
	return nil
}

var renderingSteps = map[string]bool{"compile": true, "toSQL": true, "toQuery": true, "toString": true}

func isGeneratorFunction(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindFunctionExpression:
		return node.AsFunctionExpression().AsteriskToken != nil
	case ast.KindFunctionDeclaration:
		return node.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindMethodDeclaration:
		return node.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

// enclosingStatement is the statement an identifier runs inside, so a read under `if`, `try` or a loop is judged by
// its own statement instead of the enclosing block statement.
func enclosingStatement(node *ast.Node) *ast.Node {
	return ast.FindAncestor(node, func(ancestor *ast.Node) bool { return ast.IsStatement(ancestor) })
}

func isShortCircuitOperator(kind ast.Kind) bool {
	switch kind {
	case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken,
		ast.KindQuestionQuestionEqualsToken, ast.KindBarBarEqualsToken, ast.KindAmpersandAmpersandEqualsToken:
		return true
	}
	return false
}

func isEagerChain(reference *ast.Node, boundary *ast.Node) bool {
	child := reference
	for node := tsx.Parent(reference); node != boundary; child, node = node, tsx.Parent(node) {
		if node == nil {
			return false
		}
		if ast.IsFunctionLike(node) {
			if invokedFunctionCall(node) == nil || isGeneratorFunction(node) {
				return false
			}
			continue
		}
		if ast.IsConditionalExpression(node) {
			return false
		}
		if ast.IsBinaryExpression(node) && isShortCircuitOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			return false
		}
	}
	if !ast.IsForOfStatement(boundary) {
		return true
	}
	forOf := boundary.AsForInOrOfStatement()
	return forOf.AwaitModifier != nil && child == tsx.Unreparse(forOf.Expression)
}

// isEagerForm: statements whose expression is evaluated as written, so a handle reached through one runs there.
func isEagerForm(statement *ast.Node) bool {
	return ast.IsExpressionStatement(statement) || ast.IsVariableStatement(statement) || ast.IsReturnStatement(statement) ||
		(ast.IsForOfStatement(statement) && statement.AsForInOrOfStatement().AwaitModifier != nil)
}

func eagerReference(reference *ast.Node, boundary *ast.Node) bool {
	inner := enclosingStatement(reference)
	if inner == nil || !isEagerForm(inner) {
		return false
	}
	return isEagerChain(reference, boundary)
}

func isLocalConfigurationCall(reference *ast.Node, statement *ast.Node) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	start := coresyntaxast.OuterParentheses(reference)
	end := start
	for ast.IsPropertyAccessExpression(tsx.Parent(end)) && tsx.Unreparse(tsx.Parent(end).Expression()) == end {
		access := tsx.Parent(end)
		if !ast.IsCallExpression(tsx.Parent(access)) || tsx.Unreparse(tsx.Parent(access).Expression()) != access {
			break
		}
		end = coresyntaxast.OuterParentheses(tsx.Parent(access))
	}
	return end != start && end == ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
}

type chainDetails struct {
	root      *ast.Node
	rendering bool
}

func chainInfo(expression *ast.Node) *chainDetails {
	current := ast.SkipOuterExpressions(expression, ast.OEKAll)
	rendering := false
	for ast.IsCallExpression(current) {
		callee := ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
		if !ast.IsPropertyAccessExpression(callee) {
			return nil
		}
		if renderingSteps[callee.Name().Text()] {
			rendering = true
		}
		current = ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	}
	if ast.IsIdentifier(current) {
		return &chainDetails{root: current, rendering: rendering}
	}
	return nil
}

func returnedExpression(function *ast.Node) *ast.Node {
	body := function.Body()
	if body == nil || !ast.IsBlock(body) {
		if body != nil {
			return ast.SkipOuterExpressions(body, ast.OEKAll)
		}
		return nil
	}
	statements := tsx.Statements(body)
	if len(statements) != 1 {
		return nil
	}
	only := statements[0]
	if ast.IsReturnStatement(only) && only.Expression() != nil {
		return ast.SkipOuterExpressions(only.Expression(), ast.OEKAll)
	}
	return nil
}

func matchesAlias(identifier *ast.Node, ctx *trackingContext) bool {
	if !ctx.names[identifier.Text()] {
		return false
	}
	target := ctx.checker.GetSymbolAtLocation(identifier)
	return target != nil && ctx.aliases[target]
}

func classifyCallback(function *ast.Node, ctx *trackingContext) callbackKind {
	body := function.Body()
	if body == nil {
		return callbackEscapes
	}
	hasAlias := false
	var detectAlias func(node *ast.Node) bool
	detectAlias = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && matchesAlias(node, ctx) {
			hasAlias = true
			return true
		}
		return tsx.ForEachChildUntil(node, detectAlias)
	}
	detectAlias(body)
	if !hasAlias {
		return callbackUnrelated
	}
	if isGeneratorFunction(function) {
		return callbackEscapes
	}

	returned := returnedExpression(function)
	if returned != nil && ast.IsIdentifier(returned) && matchesAlias(returned, ctx) {
		var hasOtherAlias func(node *ast.Node) bool
		hasOtherAlias = func(node *ast.Node) bool {
			if node != returned && ast.IsIdentifier(node) && matchesAlias(node, ctx) {
				return true
			}
			return tsx.ForEachChildUntil(node, hasOtherAlias)
		}
		if !hasOtherAlias(body) {
			return callbackReturns
		}
	}

	consumed := false
	if !ast.IsBlock(body) {
		var escapes func(node *ast.Node) bool
		escapes = func(node *ast.Node) bool {
			if ast.IsIdentifier(node) && matchesAlias(node, ctx) {
				if !isEagerChain(node, function) || !ctx.consumes(node) {
					return true
				}
				consumed = true
			}
			return tsx.ForEachChildUntil(node, escapes)
		}
		if !escapes(body) && consumed {
			return callbackConsumes
		}
		return callbackEscapes
	}

	returns := false
	for _, statement := range tsx.Statements(body) {
		stmtConsumed := false
		stmtReturned := false
		var escapes func(node *ast.Node) bool
		escapes = func(node *ast.Node) bool {
			if ast.IsIdentifier(node) && matchesAlias(node, ctx) {
				if ast.IsReturnStatement(statement) && statement.Expression() != nil &&
					ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll) == node {
					stmtReturned = true
					return false
				}
				if !eagerReference(node, statement) || !ctx.consumes(node) {
					return true
				}
				stmtConsumed = true
			}
			return tsx.ForEachChildUntil(node, escapes)
		}
		if escapes(statement) {
			return callbackEscapes
		}
		if stmtConsumed {
			consumed = true
		}
		if stmtReturned {
			returns = true
		}
	}
	if consumed {
		return callbackConsumes
	}
	if returns {
		return callbackReturns
	}
	return callbackEscapes
}

// registerCallback: `name` is nil for an unnamed function declaration.
func registerCallback(name *ast.Node, function *ast.Node, ctx *trackingContext) {
	kind := classifyCallback(function, ctx)
	// A capture that only runs when the callback is invoked stays deferred, so later direct reads of the handle are
	// still tracked.
	if kind == callbackEscapes || kind == callbackUnrelated || name == nil {
		return
	}
	symbol := ctx.checker.GetSymbolAtLocation(name)
	if symbol == nil {
		return
	}
	ctx.callbacks[symbol] = kind
	ctx.names[symbol.Name] = true
}

func consumesReference(node *ast.Node, statement *ast.Node, consumes func(reference *ast.Node) bool) bool {
	if consumes(node) {
		return true
	}
	for current := tsx.Parent(node); current != statement; current = tsx.Parent(current) {
		if !ast.IsArrowFunction(current) && !ast.IsFunctionExpression(current) {
			continue
		}
		iife := invokedFunctionCall(current)
		if iife == nil {
			return false
		}
		if returnedExpression(current) == node && consumes(iife) {
			return true
		}
	}
	return false
}

func checkIdentifierUse(node *ast.Node, statement *ast.Node, ctx *trackingContext) stepOutcome {
	if !ctx.names[node.Text()] {
		return stepContinue
	}
	inner := enclosingStatement(node)
	if inner == nil {
		inner = statement
	}
	target := ctx.checker.GetSymbolAtLocation(node)
	if target != nil && ctx.aliases[target] {
		if eagerReference(node, statement) && consumesReference(node, statement, ctx.consumes) {
			return stepRead
		}
		// A standalone chain is configuration unless it consumes: `handle.toArray()` executes, while
		// `handle.where(...)` only reshapes the pending query.
		if isLocalConfigurationCall(node, inner) {
			return stepContinue
		}
		return stepEscaped
	}
	var kind callbackKind
	if target != nil {
		kind = ctx.callbacks[target]
	}
	if kind == "" {
		return stepContinue
	}
	functionCall := invokedFunctionCall(node)
	if functionCall == nil || !eagerReference(node, statement) {
		return stepEscaped
	}
	if kind == callbackConsumes || ctx.consumes(functionCall) {
		return stepRead
	}
	return stepEscaped
}

func processNode(root *ast.Node, statement *ast.Node, ctx *trackingContext) stepOutcome {
	read := false
	var escapes func(node *ast.Node) bool
	escapes = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) {
			outcome := checkIdentifierUse(node, statement, ctx)
			if outcome == stepEscaped {
				return true
			}
			if outcome == stepRead {
				read = true
			}
		}
		return tsx.ForEachChildUntil(node, escapes)
	}
	if escapes(root) {
		return stepEscaped
	}
	if read {
		return stepRead
	}
	return stepContinue
}

// tryDerivedAlias returns "" for undefined.
func tryDerivedAlias(name *ast.Node, value *ast.Node, ctx *trackingContext) stepOutcome {
	chain := chainInfo(value)
	if chain == nil || !matchesAlias(chain.root, ctx) || ctx.consumes(chain.root) {
		return ""
	}
	var checkArguments func(node *ast.Node) bool
	checkArguments = func(node *ast.Node) bool {
		if node != chain.root && ast.IsIdentifier(node) && matchesAlias(node, ctx) {
			return true
		}
		return tsx.ForEachChildUntil(node, checkArguments)
	}
	if checkArguments(value) {
		return stepEscaped
	}
	if chain.rendering {
		return stepContinue
	}
	alias := ctx.checker.GetSymbolAtLocation(name)
	if alias == nil {
		return stepEscaped
	}
	addAlias(ctx, alias)
	return stepContinue
}

// tryCallbackAlias: a call to a callback that returns the handle hands the handle on, so `const later = reopen()`
// keeps tracking until `later` is read or escapes. Returns "" for undefined.
func tryCallbackAlias(name *ast.Node, value *ast.Node, ctx *trackingContext) stepOutcome {
	callee := coresyntaxast.OuterParentheses(tsx.Unreparse(value.Expression()))
	if !ast.IsIdentifier(callee) {
		return ""
	}
	symbol := ctx.checker.GetSymbolAtLocation(callee)
	if symbol == nil || ctx.callbacks[symbol] != callbackReturns {
		return ""
	}
	var checkArguments func(node *ast.Node) bool
	checkArguments = func(node *ast.Node) bool {
		if node != callee && ast.IsIdentifier(node) && matchesAlias(node, ctx) {
			return true
		}
		return tsx.ForEachChildUntil(node, checkArguments)
	}
	if checkArguments(value) {
		return stepEscaped
	}
	alias := ctx.checker.GetSymbolAtLocation(name)
	if alias == nil {
		return stepEscaped
	}
	addAlias(ctx, alias)
	return stepContinue
}

func processConstDeclarator(declarator *ast.Node, statement *ast.Node, ctx *trackingContext) stepOutcome {
	binding := constDeclarationInfo(declarator)
	if binding == nil {
		return processNode(declarator, statement, ctx)
	}

	if ast.IsIdentifier(binding.value) && matchesAlias(binding.value, ctx) {
		alias := ctx.checker.GetSymbolAtLocation(binding.name)
		if alias == nil {
			return stepEscaped
		}
		addAlias(ctx, alias)
		return stepContinue
	}

	if ast.IsCallExpression(binding.value) {
		if derived := tryDerivedAlias(binding.name, binding.value, ctx); derived != "" {
			return derived
		}
		if fromCallback := tryCallbackAlias(binding.name, binding.value, ctx); fromCallback != "" {
			return fromCallback
		}
	}

	if ast.IsArrowFunction(binding.value) || ast.IsFunctionExpression(binding.value) {
		kind := classifyCallback(binding.value, ctx)
		if kind != callbackUnrelated {
			registerCallback(binding.name, binding.value, ctx)
			return stepContinue
		}
	}

	return processNode(declarator, statement, ctx)
}

func processConstList(declarations []*ast.Node, statement *ast.Node, ctx *trackingContext) stepOutcome {
	for _, declarator := range declarations {
		outcome := processConstDeclarator(declarator, statement, ctx)
		if outcome != stepContinue {
			return outcome
		}
	}
	return stepContinue
}

func forAwaitCursor(reference *ast.Node) bool {
	outer := coresyntaxast.OuterParentheses(reference)
	parent := tsx.Parent(outer)
	return ast.IsForOfStatement(parent) && parent.AsForInOrOfStatement().AwaitModifier != nil &&
		tsx.Unreparse(parent.AsForInOrOfStatement().Expression) == outer
}

func isTerminalStatement(statement *ast.Node) bool {
	return ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) || ast.IsBreakStatement(statement) ||
		ast.IsContinueStatement(statement)
}

// StoredQueryRuns: `consumes` tells whether a reference consumes the stored query.
func StoredQueryRuns(call *ast.Node, typeChecker *checker.Checker, consumes func(reference *ast.Node) bool) bool {
	outer := coresyntaxast.OuterParentheses(call)
	declaration := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != outer {
		return false
	}
	declarationList := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(declarationList) || declarationList.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	statement := tsx.Parent(declarationList)
	info := constDeclarationInfo(declaration)
	if info == nil || info.value != call || !ast.IsVariableStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(info.name)
	if symbol == nil {
		return false
	}

	ctx := &trackingContext{
		checker:   typeChecker,
		aliases:   map[*ast.Symbol]bool{},
		callbacks: map[*ast.Symbol]callbackKind{},
		names:     map[string]bool{},
		consumes:  consumes,
	}
	addAlias(ctx, symbol)
	declarations := declarationList.AsVariableDeclarationList().Declarations.Nodes
	sameStatementIndex := indexOfNode(declarations, declaration)
	siblingOutcome := processConstList(declarations[sameStatementIndex+1:], statement, ctx)
	if siblingOutcome != stepContinue {
		return siblingOutcome == stepRead
	}

	statements := tsx.Statements(tsx.Parent(statement))
	// Function declarations hoist, so a helper declared below its call still counts as a callback.
	for _, node := range statements {
		if ast.IsFunctionDeclaration(node) {
			registerCallback(node.Name(), node, ctx)
		}
	}
	for _, next := range statements[indexOfNode(statements, statement)+1:] {
		if ast.IsFunctionDeclaration(next) {
			continue
		}
		var outcome stepOutcome
		if isConstStatement(next) {
			outcome = processConstList(next.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, next, ctx)
		} else {
			outcome = processNode(next, next, ctx)
		}
		if outcome != stepContinue {
			return outcome == stepRead
		}
		if isTerminalStatement(next) {
			return false
		}
	}
	return false
}

// indexOfNode is `nodes.indexOf(node)`.
func indexOfNode(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}

type cursorChainResult struct {
	end  *ast.Node
	read bool
}

func cursorChain(node *ast.Node, methods map[string]bool) cursorChainResult {
	end := node
	for ast.IsPropertyAccessExpression(tsx.Parent(end)) && tsx.Unreparse(tsx.Parent(end).Expression()) == end {
		access := tsx.Parent(end)
		if !ast.IsCallExpression(tsx.Parent(access)) || tsx.Unreparse(tsx.Parent(access).Expression()) != access {
			break
		}
		end = tsx.Parent(access)
		if methods[access.Name().Text()] {
			return cursorChainResult{end: end, read: true}
		}
	}
	return cursorChainResult{end: end, read: false}
}

// StoredMongoCursorRuns is `storedMongoCursorRuns(call, checker, methods)`.
func StoredMongoCursorRuns(call *ast.Node, typeChecker *checker.Checker, methods map[string]bool) bool {
	return forAwaitCursor(call) ||
		StoredQueryRuns(call, typeChecker, func(reference *ast.Node) bool {
			return cursorChain(reference, methods).read || forAwaitCursor(reference)
		})
}

// MongoCursorRuns is `mongoCursorRuns(call, checker, methods)`.
func MongoCursorRuns(call *ast.Node, typeChecker *checker.Checker, methods map[string]bool) bool {
	chain := cursorChain(call, methods)
	return chain.read || (ast.IsCallExpression(chain.end) && StoredMongoCursorRuns(chain.end, typeChecker, methods))
}
