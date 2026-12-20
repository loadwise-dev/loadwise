// Port of lib/reliability/react-state-order.ts.

package corejsonworking

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Whether evaluating `node` takes a value apart, as in `const { size } = value` or `[first] = list`.
func Destructures(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsVariableDeclaration(node) && !ast.IsIdentifier(node.Name()) {
		return true
	}
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		target := tsx.Unreparse(node.AsBinaryExpression().Left)
		if ast.IsObjectLiteralExpression(target) || ast.IsArrayLiteralExpression(target) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, Destructures)
}

// The receiver and key of a plain assignment are evaluated, but the target property's value is not read.
func isSimpleAssignmentTarget(node *ast.Node) bool {
	target := coreresource2.OutermostWrapper(node)
	assignment := tsx.Parent(target)
	return ast.IsBinaryExpression(assignment) &&
		assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		tsx.Unreparse(assignment.AsBinaryExpression().Left) == target
}

func InvokesPropertySetter(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsBinaryExpression(node) || !coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		return false
	}
	target := unwrapped(tsx.Unreparse(node.AsBinaryExpression().Left))
	if !coreresource.IsAccess(target) {
		return false
	}
	member := coreresource2.MemberSymbol(target, typeChecker)
	if member == nil {
		return false
	}
	for _, declaration := range member.Declarations {
		if ast.IsSetAccessorDeclaration(declaration) {
			return true
		}
	}
	return false
}

func MayThrowAfterEvaluation(node *ast.Node, typeChecker *checker.Checker) bool {
	return MayThrow(node) && !coreresource2.FinishesAfterSingleForEachCallback(node, typeChecker)
}

// Whether an operation reads a getter or evaluates an operand that can throw before the operation takes effect.
func SettlementMayThrowBeforeEffect(operation *ast.Node, typeChecker *checker.Checker, evaluate func(operand *ast.Node) bool) bool {
	if coreresource.IsAccess(operation) && readsGetter(operation, typeChecker) {
		return true
	}
	var reaches func(operand *ast.Node) bool
	reaches = func(operand *ast.Node) bool {
		if ast.IsFunctionLike(operand) {
			return false
		}
		if ast.IsBinaryExpression(operand) && coresyntaxast.NeverEvaluatesRight(operand, typeChecker) {
			return reaches(tsx.Unreparse(operand.AsBinaryExpression().Left))
		}
		return MayThrow(operand) ||
			InvokesPropertySetter(operand, typeChecker) ||
			(coreresource.IsAccess(operand) && !isSimpleAssignmentTarget(operand) && readsGetter(operand, typeChecker)) ||
			tsx.ForEachChildUntil(operand, reaches)
	}
	// These operands run in sequence, so an earlier effect survives even if the next operand throws.
	if ast.IsBinaryExpression(operation) {
		left := tsx.Unreparse(operation.AsBinaryExpression().Left)
		right := tsx.Unreparse(operation.AsBinaryExpression().Right)
		operator := operation.AsBinaryExpression().OperatorToken.Kind
		if coresyntaxast.NeverEvaluatesRight(operation, typeChecker) {
			return !evaluate(left)
		}
		if operator == ast.KindCommaToken {
			return !evaluate(left) || !evaluate(right)
		}
		if operator == ast.KindEqualsToken {
			return reaches(left) || !evaluate(right)
		}
	}
	return tsx.ForEachChildUntil(operation, reaches)
}

func isShortCircuit(operator ast.Kind) bool {
	return operator == ast.KindAmpersandAmpersandToken ||
		operator == ast.KindBarBarToken ||
		operator == ast.KindQuestionQuestionToken ||
		operator == ast.KindAmpersandAmpersandEqualsToken ||
		operator == ast.KindBarBarEqualsToken ||
		operator == ast.KindQuestionQuestionEqualsToken
}

// Whether the code around `node` can carry on without having run all of it, such as the right side of `&&`. The arms
// of `if` and `?:`, loop bodies, labels, `switch` and `try` follow the paths through them instead.
func MayBeSkipped(node *ast.Node) bool {
	// The only functions walked are callbacks and awaited invocations.
	if ast.IsFunctionLike(node) {
		return true
	}
	parent := tsx.Parent(node)
	if ast.IsForStatement(parent) {
		return node == parent.AsForStatement().Incrementor
	}
	if ast.IsBinaryExpression(parent) {
		return node == tsx.Unreparse(parent.AsBinaryExpression().Right) && isShortCircuit(parent.AsBinaryExpression().OperatorToken.Kind)
	}
	// Arguments of `log?.(...)` do not run when there is nothing to call.
	if !ast.IsCallExpression(parent) || parent.Flags&ast.NodeFlagsOptionalChain == 0 {
		return false
	}
	return node != expressionOf(parent)
}

// A function written in a call runs only once the callee and every argument have been evaluated.
func forEachOperand(call *ast.Node, walk func(child *ast.Node)) {
	operands := []*ast.Node{expressionOf(call)}
	for _, argument := range tsx.Arguments(call) {
		operands = append(operands, tsx.Unreparse(argument))
	}
	for _, operand := range operands {
		if !ast.IsFunctionLike(unwrapped(operand)) {
			walk(operand)
		}
	}
	for _, operand := range operands {
		if ast.IsFunctionLike(unwrapped(operand)) {
			walk(operand)
		}
	}
}

func localInstanceFieldInitializers(node *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	name := unwrapped(expressionOf(node))
	if !ast.IsIdentifier(name) {
		return nil
	}
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(name))
	if declaration == nil || !ast.IsClassDeclaration(declaration) || !ast.IsBlock(tsx.Parent(declaration)) {
		return nil
	}
	heritageClauses := declaration.AsClassDeclaration().HeritageClauses
	if declaration.End() > node.Pos() || (heritageClauses != nil && len(heritageClauses.Nodes) > 0) || hasModifiers(declaration) {
		return nil
	}
	var statement *ast.Node
	for ancestor := node; ancestor != nil; ancestor = tsx.Parent(ancestor) {
		if tsx.Parent(ancestor) == tsx.Parent(declaration) {
			statement = ancestor
			break
		}
		if ast.IsFunctionLike(ancestor) {
			break
		}
	}
	if statement == nil || !isStableBinding(name, typeChecker) {
		return nil
	}
	members := declaration.Members()
	for _, member := range members {
		if ast.IsConstructorDeclaration(member) || (ast.CanHaveModifiers(member) && ast.HasDecorators(member)) {
			return nil
		}
	}
	initializers := []*ast.Node{}
	for _, member := range members {
		if ast.IsPropertyDeclaration(member) &&
			member.Initializer() != nil &&
			ast.GetCombinedModifierFlags(member)&ast.ModifierFlagsStatic == 0 {
			initializers = append(initializers, member.Initializer())
		}
	}
	return initializers
}

// A `for` increment runs after the body, although it is written before it.
func ForEachInRunningOrder(node *ast.Node, walk func(child *ast.Node), typeChecker *checker.Checker) {
	if ast.IsBinaryExpression(node) && coresyntaxast.NeverEvaluatesRight(node, typeChecker) {
		walk(tsx.Unreparse(node.AsBinaryExpression().Left))
		return
	}
	if ast.IsCallExpression(node) {
		forEachOperand(node, walk)
		return
	}
	if ast.IsPropertyDeclaration(node) && ast.GetCombinedModifierFlags(node)&ast.ModifierFlagsStatic == 0 {
		tsx.ForEachChild(node, func(child *ast.Node) {
			if child != node.Initializer() || coresyntaxast.ImmediateInvocation(tsx.Parent(node)) != nil {
				walk(child)
			}
		})
		return
	}
	if !ast.IsForStatement(node) {
		tsx.ForEachChild(node, walk)
		if ast.IsNewExpression(node) {
			for _, initializer := range localInstanceFieldInitializers(node, typeChecker) {
				walk(initializer)
			}
		}
		return
	}
	loop := node.AsForStatement()
	for _, part := range []*ast.Node{loop.Initializer, loop.Condition, loop.Statement, loop.Incrementor} {
		if part != nil {
			walk(part)
		}
	}
}

type ExclusiveBranches struct {
	Condition *ast.Node
	First     *ast.Node
	// Second is nil when undefined.
	Second *ast.Node
}

// ReactStateOrderExclusiveBranches is exclusiveBranches of react-state-order.ts; nil when undefined.
func ReactStateOrderExclusiveBranches(node *ast.Node) *ExclusiveBranches {
	if ast.IsIfStatement(node) {
		statement := node.AsIfStatement()
		return &ExclusiveBranches{Condition: expressionOf(node), First: statement.ThenStatement, Second: statement.ElseStatement}
	}
	if ast.IsConditionalExpression(node) {
		conditional := node.AsConditionalExpression()
		return &ExclusiveBranches{Condition: conditional.Condition, First: conditional.WhenTrue, Second: conditional.WhenFalse}
	}
	return nil
}

// `ready` or `!ready`, where `ready` keeps one value for as long as `root` runs.
type Guard struct {
	Symbol    *ast.Symbol
	IsNegated bool
}

// GuardOf returns nil for undefined.
func GuardOf(condition *ast.Node, root *ast.Node, typeChecker *checker.Checker) *Guard {
	expression := unwrapped(condition)
	isNegated := ast.IsPrefixUnaryExpression(expression) &&
		expression.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	operand := expression
	if isNegated {
		operand = unwrapped(tsx.Unreparse(expression.AsPrefixUnaryExpression().Operand))
	}
	if !ast.IsIdentifier(operand) || !isStableBinding(operand, typeChecker) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(operand)
	declaration := firstDeclaration(symbol)
	if symbol == nil || declaration == nil {
		return nil
	}
	// A binding made inside a loop or callback of `root` is a new one on each run of it.
	if coreresource.Within(declaration, root) {
		for ancestor := tsx.Parent(declaration); ancestor != nil; ancestor = tsx.Parent(ancestor) {
			if ancestor == root {
				break
			}
			if coresyntaxast.IsLoopStatement(ancestor) || ast.IsFunctionLike(ancestor) {
				return nil
			}
		}
	}
	return &Guard{Symbol: symbol, IsNegated: isNegated}
}

// Whether `node` is written after `statement` in the same list, so that it runs only once `statement` has completed.
func FollowsInSameList(node *ast.Node, statement *ast.Node) bool {
	list := tsx.Parent(statement)
	isList := ast.IsBlock(list) || ast.IsCaseClause(list) || ast.IsDefaultClause(list)
	return isList && statement.End() <= node.Pos() && node.End() <= list.End()
}
