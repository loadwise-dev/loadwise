package frontendfrontend2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// startFacts says which conditions hold whenever the effect has started the resource. The cleanup closes over the same
// values, so it takes the same branches.
type startFacts struct {
	values        map[string]bool
	namesResource func(expression *ast.Node) bool
	typeChecker   *checker.Checker
}

// factsAtStart reads the conditions around the site, and the ones that would have ended the effect before it.
func factsAtStart(site, body *ast.Node, namesResource func(expression *ast.Node) bool, typeChecker *checker.Checker) startFacts {
	facts := startFacts{values: map[string]bool{}, namesResource: namesResource, typeChecker: typeChecker}
	for child := site; child != body; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		switch {
		case ast.IsIfStatement(parent) && child != parent.Expression():
			facts.add(parent.Expression(), child == parent.AsIfStatement().ThenStatement)
		case ast.IsConditionalExpression(parent) && child != parent.AsConditionalExpression().Condition:
			facts.add(parent.AsConditionalExpression().Condition, child == parent.AsConditionalExpression().WhenTrue)
		case ast.IsBinaryExpression(parent) && child == parent.AsBinaryExpression().Right &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken:
			facts.add(parent.AsBinaryExpression().Left, true)
		case ast.IsBlock(parent):
			facts.addEarlierExits(parent, child)
		}
	}
	return facts
}

// addEarlierExits: past `if (!open) return;` the condition is known to be false.
func (facts startFacts) addEarlierExits(block, child *ast.Node) {
	for _, statement := range tsx.Statements(block) {
		if statement == child {
			return
		}
		if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
			continue
		}
		if exit := statement.AsIfStatement().ThenStatement; ast.IsReturnStatement(exit) ||
			ast.IsBlock(exit) && len(tsx.Statements(exit)) > 0 && ast.IsReturnStatement(tsx.Statements(exit)[len(tsx.Statements(exit))-1]) {
			facts.add(statement.Expression(), false)
		}
	}
}

func (facts startFacts) add(condition *ast.Node, holds bool) {
	test := skipOuterExpressions(condition)
	if operand := negated(test); operand != nil {
		facts.add(operand, !holds)
		return
	}
	if facts.keepsValue(test) {
		facts.values[nodeText(test)] = holds
	}
	if left, right, both := operands(test); left != nil && both == holds {
		facts.add(left, holds)
		facts.add(right, holds)
	}
}

// keepsValue: the condition still has its value when the cleanup runs. A call can answer differently by then, a variable
// can be set again, and a ref, a player or another shared object changes while the component stays mounted.
func (facts startFacts) keepsValue(test *ast.Node) bool {
	if ast.IsCallExpression(test) || ast.IsPropertyAccessExpression(test) && test.Name().Text() == "current" {
		return false
	}
	if ast.IsIdentifier(test) && !sharedmisc.IsPropertyNamePosition(test) {
		return facts.isFixed(test)
	}
	return !tsx.ForEachChildUntil(test, func(child *ast.Node) bool { return !facts.keepsValue(child) })
}

// isFixed: a constant, or a parameter such as the props, whose members stay as they were in this render as well.
func (facts startFacts) isFixed(name *ast.Node) bool {
	symbol := sharedmisc.SymbolOf(name, facts.typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if tsx.FindAncestor(declaration, ast.IsParameterDeclaration) != nil {
		return true
	}
	holder := tsx.FindAncestor(declaration, ast.IsVariableDeclaration)
	readsMember := ast.IsPropertyAccessExpression(tsx.Parent(name)) || ast.IsElementAccessExpression(tsx.Parent(name))
	return holder != nil && coresyntaxast.IsImmutableVariable(holder) && !readsMember
}

// onEveryBranch combines what the two branches of a condition do: only the branch taken counts when it is known.
func (facts startFacts) onEveryBranch(condition *ast.Node, whenTrue, whenFalse bool) bool {
	holds, known := facts.valueOf(condition)
	switch {
	case !known:
		return whenTrue && whenFalse
	case holds:
		return whenTrue
	}
	return whenFalse
}

// valueOf is the value the condition has once the resource exists.
func (facts startFacts) valueOf(condition *ast.Node) (holds, known bool) {
	test := skipOuterExpressions(condition)
	if operand := negated(test); operand != nil {
		holds, known = facts.valueOf(operand)
		return !holds, known
	}
	if value, isFact := facts.values[nodeText(test)]; isFact {
		return value, true
	}
	if left, right, both := operands(test); left != nil {
		return facts.valueOfOperands(left, right, both)
	}
	if ast.IsBinaryExpression(test) {
		return facts.valueOfAbsenceTest(test.AsBinaryExpression())
	}
	return true, facts.isPresent(test)
}

func (facts startFacts) valueOfOperands(left, right *ast.Node, both bool) (holds, known bool) {
	leftHolds, leftKnown := facts.valueOf(left)
	rightHolds, rightKnown := facts.valueOf(right)
	// One false operand settles `&&`, and one true operand settles `||`.
	if leftKnown && leftHolds != both || rightKnown && rightHolds != both {
		return !both, true
	}
	return both, leftKnown && rightKnown
}

// valueOfAbsenceTest reads `timer !== undefined`, `timer == null` and `typeof timer === "undefined"`.
func (facts startFacts) valueOfAbsenceTest(test *ast.BinaryExpression) (holds, known bool) {
	kind := test.OperatorToken.Kind
	testsPresence := kind == ast.KindExclamationEqualsToken || kind == ast.KindExclamationEqualsEqualsToken
	testsAbsence := kind == ast.KindEqualsEqualsToken || kind == ast.KindEqualsEqualsEqualsToken
	if !testsPresence && !testsAbsence {
		return false, false
	}
	tested, absent := skipOuterExpressions(test.Left), skipOuterExpressions(test.Right)
	if ast.IsTypeOfExpression(tested) {
		return testsPresence, ast.IsStringLiteralLike(absent) && absent.Text() == "undefined" && facts.isPresent(skipOuterExpressions(tested.Expression()))
	}
	isAbsentValue := absent.Kind == ast.KindNullKeyword || ast.IsIdentifier(absent) && absent.Text() == "undefined"
	return testsPresence, isAbsentValue && facts.isPresent(tested)
}

// isPresent: the resource itself, or the page that an effect always runs in.
func (facts startFacts) isPresent(value *ast.Node) bool {
	return ast.IsIdentifier(value) && (value.Text() == "window" || value.Text() == "document") || facts.namesResource(value)
}

func negated(test *ast.Node) *ast.Node {
	if ast.IsPrefixUnaryExpression(test) && test.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return test.AsPrefixUnaryExpression().Operand
	}
	return nil
}

// operands of `left && right`, where both must hold, or of `left || right`; nil for anything else.
func operands(test *ast.Node) (left, right *ast.Node, both bool) {
	if !ast.IsBinaryExpression(test) {
		return nil, nil, false
	}
	operation := test.AsBinaryExpression()
	switch operation.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return operation.Left, operation.Right, true
	case ast.KindBarBarToken:
		return operation.Left, operation.Right, false
	}
	return nil, nil, false
}
