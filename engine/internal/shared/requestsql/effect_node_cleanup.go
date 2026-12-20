// Port of lib/performance/request/effect-node-cleanup.ts.
package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type destroyLoopContext struct {
	containerExpr *ast.Node
	nameExpr      *ast.Node
	hook          *ast.Node
	typeChecker   *checker.Checker
}

func isEffectHook(hook *ast.Node) bool {
	parent := tsx.Parent(hook)
	if parent == nil || !ast.IsCallExpression(parent) {
		return false
	}
	callee := callsyntax.SkipOuterExpressions(parent.Expression())
	return ast.IsIdentifier(callee) && (callee.Text() == "useEffect" || callee.Text() == "useLayoutEffect")
}

// isPropertyChain: text equality only proves identity for property chains; a call such as `getLayer()` may return
// another object.
func isPropertyChain(expression *ast.Node) bool {
	if expression.Kind == ast.KindThisKeyword || ast.IsIdentifier(expression) {
		return true
	}
	return ast.IsPropertyAccessExpression(expression) && isPropertyChain(callsyntax.SkipOuterExpressions(expression.Expression()))
}

// isStableName: the cleanup selector must see the creation-time name, so the name has to be a literal or a const
// binding.
func isStableName(nameExpr *ast.Node, typeChecker *checker.Checker) bool {
	name := callsyntax.SkipOuterExpressions(nameExpr)
	if ast.IsStringLiteralLike(name) {
		return true
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	declaration := valueDeclarationOf(name, typeChecker)
	return declaration != nil && ast.IsVariableDeclaration(declaration) &&
		tsx.Parent(declaration).Flags&ast.NodeFlagsBlockScoped == ast.NodeFlagsConst
}

func sameReceiver(first *ast.Node, second *ast.Node, typeChecker *checker.Checker) bool {
	left := callsyntax.SkipOuterExpressions(first)
	right := callsyntax.SkipOuterExpressions(second)
	if ast.IsIdentifier(left) && ast.IsIdentifier(right) {
		leftSymbol := ValueSymbol(left, typeChecker)
		rightSymbol := ValueSymbol(right, typeChecker)
		return leftSymbol != nil && leftSymbol == rightSymbol
	}
	return isPropertyChain(left) && nodeText(left) == nodeText(right)
}

// nodeText is node.getText().
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

func selectorMatchesName(selector *ast.Node, nameExpr *ast.Node, typeChecker *checker.Checker) bool {
	selected := callsyntax.SkipOuterExpressions(selector)
	expected := callsyntax.SkipOuterExpressions(nameExpr)
	if ast.IsStringLiteralLike(selected) && ast.IsStringLiteralLike(expected) {
		return selected.Text() == "."+expected.Text()
	}
	if ast.IsTemplateExpression(selected) {
		template := selected.AsTemplateExpression()
		if template.Head.Text() == "." && len(template.TemplateSpans.Nodes) == 1 {
			span := template.TemplateSpans.Nodes[0].AsTemplateSpan()
			if span.Literal.Text() != "" {
				return false
			}
			return sameReceiver(span.Expression, expected, typeChecker)
		}
	}
	return false
}

func topLevelStatement(node *ast.Node, body *ast.Node) *ast.Node {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool { return tsx.Parent(ancestor) == body })
}

// findCleanupCallback: the cleanup must be returned unconditionally: every other return in the effect has to exit
// before the node exists. Nil when undefined.
func findCleanupCallback(hook *ast.Node, nodeDeclaration *ast.Node) *ast.Node {
	if !ast.IsFunctionLike(hook) || hook.Body() == nil || !ast.IsBlock(hook.Body()) {
		return nil
	}
	body := hook.Body()
	var found *ast.Node
	unsafeReturn := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if unsafeReturn {
			return
		}
		if ast.IsReturnStatement(node) && tsx.FindAncestor(node, ast.IsFunctionLike) == hook {
			var expression *ast.Node
			if node.Expression() != nil {
				expression = callsyntax.SkipOuterExpressions(node.Expression())
			}
			if tsx.Parent(node) == body && expression != nil && (ast.IsArrowFunction(expression) || ast.IsFunctionExpression(expression)) {
				if found == nil {
					found = expression
				}
			} else {
				statement := topLevelStatement(node, body)
				// `(statement?.end ?? Infinity) > nodeDeclaration.pos`
				if statement == nil || statement.End() > nodeDeclaration.Pos() {
					unsafeReturn = true
					return
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(hook)
	if unsafeReturn {
		return nil
	}
	return found
}

// resolvesLocalHelper returns nil when undefined.
func resolvesLocalHelper(callee *ast.Node, hook *ast.Node, typeChecker *checker.Checker) *ast.Node {
	identifier := callsyntax.SkipOuterExpressions(callee)
	if !ast.IsIdentifier(identifier) {
		return nil
	}
	declaration := valueDeclarationOf(identifier, typeChecker)
	if declaration == nil || ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(hook) ||
		declaration.Pos() < hook.Pos() || declaration.End() > hook.End() || !ast.IsVariableDeclaration(declaration) ||
		declaration.Initializer() == nil ||
		tsx.Parent(declaration).Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return nil
	}
	initializer := callsyntax.SkipOuterExpressions(declaration.Initializer())
	if ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer) {
		return initializer
	}
	return nil
}

// isCaughtWithin: a throw inside the `try` block of a try/catch within the loop body is handled there, so it cannot
// skip the destroy.
func isCaughtWithin(throwStatement *ast.Node, loopBody *ast.Node) bool {
	for child := throwStatement; child != loopBody && tsx.Parent(child) != nil; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == child && parent.AsTryStatement().CatchClause != nil {
			return true
		}
	}
	return false
}

func hasDestroyLoop(scope *ast.Node, context destroyLoopContext, allowHelperHop bool) bool {
	return ContainsMatchingNode(scope, func(node *ast.Node) bool {
		if allowHelperHop && ast.IsCallExpression(node) && len(tsx.Arguments(node)) == 0 {
			helper := resolvesLocalHelper(node.Expression(), context.hook, context.typeChecker)
			if helper != nil && hasDestroyLoop(helper, context, false) {
				return true
			}
		}
		if !ast.IsForOfStatement(node) {
			return false
		}
		iterable := callsyntax.SkipOuterExpressions(node.Expression())
		if !ast.IsCallExpression(iterable) || len(tsx.Arguments(iterable)) != 1 {
			return false
		}
		findCallee := callsyntax.SkipOuterExpressions(iterable.Expression())
		if !ast.IsPropertyAccessExpression(findCallee) || findCallee.Name().Text() != "find" {
			return false
		}
		if !sameReceiver(findCallee.Expression(), context.containerExpr, context.typeChecker) {
			return false
		}
		if !selectorMatchesName(tsx.Arguments(iterable)[0], context.nameExpr, context.typeChecker) {
			return false
		}
		initializer := node.Initializer()
		if !ast.IsVariableDeclarationList(initializer) || len(initializer.AsVariableDeclarationList().Declarations.Nodes) != 1 {
			return false
		}
		loopVariable := initializer.AsVariableDeclarationList().Declarations.Nodes[0].Name()
		if !ast.IsIdentifier(loopVariable) {
			return false
		}
		loopVariableSymbol := ValueSymbol(loopVariable, context.typeChecker)
		if loopVariableSymbol == nil {
			return false
		}
		loopStatement := node.AsForInOrOfStatement().Statement
		// Every iteration must reach the destroy: it has to be a direct statement of a body that cannot skip ahead.
		if ContainsMatchingNode(loopStatement, func(inner *ast.Node) bool {
			return ast.IsContinueStatement(inner) || ast.IsBreakStatement(inner) || ast.IsReturnStatement(inner) ||
				(ast.IsThrowStatement(inner) && !isCaughtWithin(inner, loopStatement))
		}, true) {
			return false
		}
		bodyStatements := []*ast.Node{loopStatement}
		if ast.IsBlock(loopStatement) {
			bodyStatements = tsx.Statements(loopStatement)
		}
		for _, statement := range bodyStatements {
			if !ast.IsExpressionStatement(statement) {
				continue
			}
			destroyCall := callsyntax.SkipOuterExpressions(statement.Expression())
			if !ast.IsCallExpression(destroyCall) || len(tsx.Arguments(destroyCall)) != 0 {
				continue
			}
			destroyCallee := callsyntax.SkipOuterExpressions(destroyCall.Expression())
			if ast.IsPropertyAccessExpression(destroyCallee) && destroyCallee.Name().Text() == "destroy" &&
				ast.IsIdentifier(destroyCallee.Expression()) &&
				ValueSymbol(destroyCallee.Expression(), context.typeChecker) == loopVariableSymbol {
				return true
			}
		}
		return false
	}, true)
}

// HasEffectDestroyedFreshNodeCleanup recognizes effect-owned `new Node({ name })` instances added to a container and
// destroyed on cleanup. loop is nil when undefined.
func HasEffectDestroyedFreshNodeCleanup(hook *ast.Node, callee *ast.Node, loop *ast.Node, typeChecker *checker.Checker) bool {
	if !isEffectHook(hook) {
		return false
	}
	receiver := callsyntax.SkipOuterExpressions(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	receiverSymbol := ValueSymbol(receiver, typeChecker)
	var declaration *ast.Node
	if receiverSymbol != nil {
		declaration = receiverSymbol.ValueDeclaration
	}
	if declaration == nil || ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(hook) ||
		declaration.Pos() < hook.Pos() || declaration.End() > hook.End() || !ast.IsVariableDeclaration(declaration) ||
		declaration.Initializer() == nil ||
		tsx.Parent(declaration).Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	if loop != nil && ast.GetSourceFileOfNode(loop) == ast.GetSourceFileOfNode(hook) && loop.Pos() >= hook.Pos() &&
		loop.End() <= hook.End() && (declaration.Pos() < loop.Pos() || declaration.End() > loop.End()) {
		return false
	}
	initializer := callsyntax.SkipOuterExpressions(declaration.Initializer())
	if !ast.IsNewExpression(initializer) || len(tsx.Arguments(initializer)) == 0 {
		return false
	}
	firstArgument := callsyntax.SkipOuterExpressions(tsx.Arguments(initializer)[0])
	if !ast.IsObjectLiteralExpression(firstArgument) {
		return false
	}
	var nameProperty *ast.Node
	for _, property := range firstArgument.Properties() {
		if name, ok := perfanalysis.PropertyName(property); ok && name == "name" {
			nameProperty = property
			break
		}
	}
	if nameProperty == nil {
		return false
	}
	var nameExpr *ast.Node
	if ast.IsPropertyAssignment(nameProperty) {
		nameExpr = nameProperty.Initializer()
	} else if ast.IsShorthandPropertyAssignment(nameProperty) {
		nameExpr = nameProperty.Name()
	}
	if nameExpr == nil || !isStableName(nameExpr, typeChecker) {
		return false
	}
	enclosingBlock := tsx.Parent(tsx.Parent(tsx.Parent(declaration)))
	if enclosingBlock == nil || !ast.IsBlock(enclosingBlock) {
		return false
	}
	var containerExpr *ast.Node
	ContainsMatchingNode(enclosingBlock, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || len(tsx.Arguments(node)) != 1 {
			return false
		}
		addCallee := callsyntax.SkipOuterExpressions(node.Expression())
		if !ast.IsPropertyAccessExpression(addCallee) || addCallee.Name().Text() != "add" {
			return false
		}
		argument := callsyntax.SkipOuterExpressions(tsx.Arguments(node)[0])
		if !ast.IsIdentifier(argument) || ValueSymbol(argument, typeChecker) != receiverSymbol {
			return false
		}
		containerExpr = addCallee.Expression()
		return true
	}, true)
	if containerExpr == nil {
		return false
	}
	cleanupFunction := findCleanupCallback(hook, declaration)
	if cleanupFunction == nil {
		return false
	}
	return hasDestroyLoop(cleanupFunction, destroyLoopContext{containerExpr: containerExpr, nameExpr: nameExpr, hook: hook, typeChecker: typeChecker}, true)
}

func isMemberAccess(expression *ast.Node) bool {
	return ast.IsPropertyAccessExpression(expression) || ast.IsElementAccessExpression(expression)
}

// staticMemberName of effect-node-cleanup.ts (not the ast-semantics one): "" and false for undefined.
func staticMemberName(expression *ast.Node) (string, bool) {
	if ast.IsPropertyAccessExpression(expression) {
		return expression.Name().Text(), true
	}
	if ast.IsElementAccessExpression(expression) && ast.IsStringLiteralLike(expression.AsElementAccessExpression().ArgumentExpression) {
		return expression.AsElementAccessExpression().ArgumentExpression.Text(), true
	}
	return "", false
}

// sameRefTarget: `ref['value']` and `ref.value` name the same target; a same-named binding in a nested scope does not.
func sameRefTarget(write *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	left := callsyntax.SkipOuterExpressions(write)
	right := callsyntax.SkipOuterExpressions(target)
	if ast.IsIdentifier(left) && ast.IsIdentifier(right) {
		leftSymbol := ValueSymbol(left, typeChecker)
		rightSymbol := ValueSymbol(right, typeChecker)
		// An unresolved binding cannot be told apart, so it counts as the same target and keeps the
		// finding.
		if leftSymbol != nil && rightSymbol != nil {
			return leftSymbol == rightSymbol
		}
		return left.Text() == right.Text()
	}
	if left.Kind == ast.KindThisKeyword || right.Kind == ast.KindThisKeyword {
		return left.Kind == right.Kind
	}
	if !isMemberAccess(left) || !isMemberAccess(right) {
		return false
	}
	leftName, leftNamed := staticMemberName(left)
	rightName, rightNamed := staticMemberName(right)
	return leftNamed && rightNamed && leftName == rightName && sameRefTarget(left.Expression(), right.Expression(), typeChecker)
}

func isAliasAssignment(node *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		sameRefTarget(node.AsBinaryExpression().Left, target, typeChecker)
}

func isAssignment(node *ast.Node) bool {
	return ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind)
}

// assignmentTargets: the expressions an assignment writes: the left side, or each target of a destructuring pattern.
// Defaults and computed keys only read, so `({ [ref.value]: x } = obj)` does not write the ref.
func assignmentTargets(left *ast.Node) []*ast.Node {
	target := callsyntax.SkipOuterExpressions(left)
	if ast.IsBinaryExpression(target) && target.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return assignmentTargets(target.AsBinaryExpression().Left)
	}
	if ast.IsArrayLiteralExpression(target) {
		targets := []*ast.Node{}
		for _, element := range target.Elements() {
			if ast.IsOmittedExpression(element) {
				continue
			}
			if ast.IsSpreadElement(element) {
				targets = append(targets, assignmentTargets(element.Expression())...)
			} else {
				targets = append(targets, assignmentTargets(element)...)
			}
		}
		return targets
	}
	if ast.IsObjectLiteralExpression(target) {
		targets := []*ast.Node{}
		for _, property := range target.Properties() {
			if ast.IsPropertyAssignment(property) {
				targets = append(targets, assignmentTargets(property.Initializer())...)
			} else if ast.IsShorthandPropertyAssignment(property) {
				targets = append(targets, property.Name())
			} else if ast.IsSpreadAssignment(property) {
				targets = append(targets, assignmentTargets(property.Expression())...)
			}
		}
		return targets
	}
	return []*ast.Node{target}
}

func isRefWrite(node *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	if !isAssignment(node) {
		return false
	}
	for _, write := range assignmentTargets(node.AsBinaryExpression().Left) {
		if sameRefTarget(write, target, typeChecker) {
			return true
		}
	}
	return false
}

// refRoot returns nil when undefined.
func refRoot(target *ast.Node) *ast.Node {
	current := callsyntax.SkipOuterExpressions(target)
	for isMemberAccess(current) {
		current = callsyntax.SkipOuterExpressions(current.Expression())
	}
	if ast.IsIdentifier(current) {
		return current
	}
	return nil
}

// refCopyBinding: the binding that `const refAlias = ref` or `refAlias = ref` copies the ref root into. Nil when
// undefined.
func refCopyBinding(node *ast.Node, rootSymbol *ast.Symbol, typeChecker *checker.Checker) *ast.Symbol {
	var name, value *ast.Node
	if ast.IsVariableDeclaration(node) && node.Initializer() != nil {
		name, value = node.Name(), node.Initializer()
	} else if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		name, value = callsyntax.SkipOuterExpressions(node.AsBinaryExpression().Left), node.AsBinaryExpression().Right
	}
	if name == nil || !ast.IsIdentifier(name) {
		return nil
	}
	copied := callsyntax.SkipOuterExpressions(value)
	if !ast.IsIdentifier(copied) || ValueSymbol(copied, typeChecker) != rootSymbol {
		return nil
	}
	return ValueSymbol(name, typeChecker)
}

// writesThroughCopy: a copy of the ref only matters when it is written through, as in `refAlias.value &&= other` or a
// destructuring target rooted at it. Reassigning the copy itself leaves the original ref unchanged.
func writesThroughCopy(node *ast.Node, copies map[*ast.Symbol]bool, typeChecker *checker.Checker) bool {
	if !isAssignment(node) {
		return false
	}
	for _, write := range assignmentTargets(node.AsBinaryExpression().Left) {
		if !isMemberAccess(write) {
			continue
		}
		root := refRoot(write)
		if root == nil {
			continue
		}
		if symbol := ValueSymbol(root, typeChecker); symbol != nil && copies[symbol] {
			return true
		}
	}
	return false
}

// storesAliasBefore: the alias only covers the registration when an earlier statement in the same block always stores
// it.
func storesAliasBefore(registration *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	statement := tsx.Parent(registration)
	if !ast.IsExpressionStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return false
	}
	statements := tsx.Statements(tsx.Parent(statement))
	for _, candidate := range statements[:indexOfNode(statements, statement)] {
		if ast.IsExpressionStatement(candidate) && isAliasAssignment(candidate.Expression(), target, typeChecker) {
			return true
		}
	}
	return false
}

// IsStoredReceiverAlias recognizes `ref.value = el` stored before registration inside a lifecycle hook when every
// assignment in the enclosing composable targets the same emitter.
func IsStoredReceiverAlias(cleanupReceiver *ast.Node, regReceiver *ast.Node, registration *ast.Node, hook *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(regReceiver) {
		return false
	}
	regSymbol := ValueSymbol(regReceiver, typeChecker)
	var regDeclaration *ast.Node
	if regSymbol != nil {
		regDeclaration = regSymbol.ValueDeclaration
	}
	if regDeclaration == nil || ast.GetSourceFileOfNode(regDeclaration) != ast.GetSourceFileOfNode(hook) ||
		regDeclaration.Pos() < hook.Pos() || regDeclaration.End() > hook.End() || !ast.IsVariableDeclaration(regDeclaration) ||
		tsx.Parent(regDeclaration).Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	if !storesAliasBefore(registration, cleanupReceiver, typeChecker) {
		return false
	}
	scope := tsx.FindAncestor(tsx.Parent(hook), ast.IsFunctionLike)
	if scope == nil {
		scope = hook
	}
	root := refRoot(cleanupReceiver)
	var rootSymbol *ast.Symbol
	if root != nil {
		rootSymbol = ValueSymbol(root, typeChecker)
	}
	copies := map[*ast.Symbol]bool{}
	var collectCopies func(node *ast.Node)
	collectCopies = func(node *ast.Node) {
		if rootSymbol != nil {
			if copy := refCopyBinding(node, rootSymbol, typeChecker); copy != nil {
				copies[copy] = true
			}
		}
		tsx.ForEachChild(node, collectCopies)
	}
	collectCopies(scope)
	allMatch := true
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if !allMatch {
			return
		}
		// The assignment that makes the copy is not a write through it.
		if rootSymbol != nil && len(copies) > 0 && refCopyBinding(node, rootSymbol, typeChecker) == nil &&
			writesThroughCopy(node, copies, typeChecker) {
			allMatch = false
			return
		}
		if isRefWrite(node, cleanupReceiver, typeChecker) {
			binary := node.AsBinaryExpression()
			right := callsyntax.SkipOuterExpressions(binary.Right)
			// Compound writes such as `&&=` can swap the element, so only a plain `=` of the same emitter matches.
			if binary.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsIdentifier(right) ||
				ValueSymbol(right, typeChecker) != regSymbol {
				allMatch = false
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	// Assignments elsewhere in the composable could swap the ref before the unmount cleanup reads it.
	visit(scope)
	return allMatch
}
