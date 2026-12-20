// Port of lib/performance/frontend/layout-binary-probe.ts.
package frontendfrontend

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func isAscendingComparison(kind ast.Kind) bool {
	return kind == ast.KindLessThanToken || kind == ast.KindLessThanEqualsToken
}

func isMeasurementComparison(kind ast.Kind) bool {
	return isAscendingComparison(kind) ||
		kind == ast.KindGreaterThanToken ||
		kind == ast.KindGreaterThanEqualsToken
}

// nameOf returns "" where the TS returns undefined: an identifier's text is never empty, and every caller compares
// the result with a non-empty name or tests it for truthiness.
func nameOf(node *ast.Node) string {
	if node != nil && ast.IsIdentifier(node) {
		return node.Text()
	}
	return ""
}

func numberIs(node *ast.Node, value string) bool {
	return ast.IsNumericLiteral(node) && node.Text() == value
}

// layoutBinding is the `{ name, value }` object of bindingValue.
type layoutBinding struct {
	name  string
	value *ast.Node
}

func variable(statement *ast.Node, constant bool) *layoutBinding {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	declarationList := statement.AsVariableStatement().DeclarationList
	declarations := declarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return nil
	}
	if constant && declarationList.Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return nil
	}
	return bindingValue(declarations[0])
}

func bindingValue(binding *ast.Node) *layoutBinding {
	name := nameOf(binding.Name())
	initializer := tsx.Unreparse(binding.Initializer())
	if name != "" && initializer != nil {
		return &layoutBinding{name: name, value: ast.SkipOuterExpressions(initializer, ast.OEKAll)}
	}
	return nil
}

func isPureLiteralSetup(value *ast.Node) bool {
	return ast.IsNumericLiteral(value) ||
		ast.IsStringLiteralLike(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

func binary(node *ast.Node, kind ast.Kind) *ast.BinaryExpression {
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == kind {
		return node.AsBinaryExpression()
	}
	return nil
}

func midpointOf(expression *ast.Node, lower string, upper string, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(expression) || len(tsx.Arguments(expression)) != 1 {
		return false
	}
	method := tsx.Unreparse(expression.Expression())
	if !ast.IsPropertyAccessExpression(method) ||
		method.Name().Text() != "floor" ||
		!coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(method.Expression()), "Math", typeChecker) {
		return false
	}
	division := binary(ast.SkipOuterExpressions(tsx.Arguments(expression)[0], ast.OEKAll), ast.KindSlashToken)
	if division == nil || !numberIs(division.Right, "2") {
		return false
	}
	sum := binary(ast.SkipOuterExpressions(division.Left, ast.OEKAll), ast.KindPlusToken)
	return sum != nil &&
		((nameOf(sum.Left) == lower && nameOf(sum.Right) == upper) ||
			(nameOf(sum.Left) == upper && nameOf(sum.Right) == lower))
}

// searchInterval is the `{ text, bindings }` object of intervalStart.
type searchInterval struct {
	text     string
	bindings map[string]*ast.Node
}

func intervalStart(loop *ast.Node, lower string, upper string, typeChecker *checker.Checker) *searchInterval {
	parent := tsx.Parent(loop)
	if !ast.IsBlock(parent) {
		return nil
	}
	siblings := tsx.Statements(parent)
	previous := slices.Index(siblings, loop)
	bindings := map[string]*ast.Node{}
	has := func(name string) bool {
		_, found := bindings[name]
		return found
	}
	for index := previous - 1; index >= 0 && !(has(lower) && has(upper)); index-- {
		next := siblings[index]
		if !ast.IsVariableStatement(next) || next.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsBlockScoped == 0 {
			return nil
		}
		for _, declaration := range next.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			binding := bindingValue(declaration)
			if binding == nil || has(binding.name) {
				return nil
			}
			if binding.name != lower && binding.name != upper && !isPureLiteralSetup(binding.value) {
				return nil
			}
			bindings[binding.name] = binding.value
		}
	}
	first := bindings[lower]
	last := bindings[upper]
	if first == nil || !numberIs(first, "0") || last == nil || !ast.IsPropertyAccessExpression(last) {
		return nil
	}
	lastExpression := tsx.Unreparse(last.Expression())
	text := nameOf(lastExpression)
	if last.Name().Text() == "length" &&
		text != "" &&
		typeChecker.GetTypeAtLocation(lastExpression).Flags()&checker.TypeFlagsStringLike != 0 {
		return &searchInterval{text: text, bindings: bindings}
	}
	return nil
}

// prefixWrite returns "" where the TS returns undefined.
func prefixWrite(statement *ast.Node, text string, midpoint string) string {
	if !ast.IsExpressionStatement(statement) {
		return ""
	}
	assignment := binary(statement.Expression(), ast.KindEqualsToken)
	if assignment == nil || !ast.IsPropertyAccessExpression(assignment.Left) || assignment.Left.Name().Text() != "textContent" {
		return ""
	}
	prefix := assignment.Right
	if !ast.IsCallExpression(prefix) ||
		len(tsx.Arguments(prefix)) != 2 ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(prefix.Expression())) {
		return ""
	}
	prefixCallee := tsx.Unreparse(prefix.Expression())
	source := tsx.Unreparse(prefixCallee.Expression())
	name := prefixCallee.Name()
	prefixArguments := tsx.Arguments(prefix)
	if name.Text() == "substring" &&
		nameOf(source) == text &&
		numberIs(prefixArguments[0], "0") &&
		nameOf(prefixArguments[1]) == midpoint {
		return nameOf(tsx.Unreparse(assignment.Left.Expression()))
	}
	return ""
}

// movedBound returns "" where the TS returns undefined.
func movedBound(branch *ast.Node, midpoint string, outputs map[string]bool) string {
	statements := []*ast.Node{branch}
	if ast.IsBlock(branch) {
		statements = tsx.Statements(branch)
	}
	if len(statements) == 0 || len(statements) > 2 {
		return ""
	}
	last := statements[len(statements)-1]
	if !ast.IsExpressionStatement(last) {
		return ""
	}
	assignment := binary(last.Expression(), ast.KindEqualsToken)
	if assignment == nil {
		return ""
	}
	if len(statements) == 2 {
		before := statements[0]
		var store *ast.BinaryExpression
		if ast.IsExpressionStatement(before) {
			store = binary(before.Expression(), ast.KindEqualsToken)
		}
		output := ""
		if store != nil {
			output = nameOf(store.Left)
		}
		if store == nil || output == "" || !outputs[output] || nameOf(store.Right) != midpoint {
			return ""
		}
	}
	target := nameOf(assignment.Left)
	if target == "" {
		return ""
	}
	if nameOf(assignment.Right) == midpoint {
		return "=" + target
	}
	if !ast.IsBinaryExpression(assignment.Right) {
		return ""
	}
	operation := assignment.Right.AsBinaryExpression()
	if nameOf(operation.Left) != midpoint || !numberIs(operation.Right, "1") {
		return ""
	}
	if operation.OperatorToken.Kind == ast.KindPlusToken {
		return "+" + target
	}
	if operation.OperatorToken.Kind == ast.KindMinusToken {
		return "-" + target
	}
	return ""
}

// measuredReceiver returns "" where the TS returns undefined.
func measuredReceiver(value *ast.Node, layoutRead *ast.Node) string {
	if !ast.IsPropertyAccessExpression(value) {
		return ""
	}
	if value == layoutRead {
		return nameOf(tsx.Unreparse(value.Expression()))
	}
	if (value.Name().Text() != "width" && value.Name().Text() != "height") || tsx.Unreparse(value.Expression()) != layoutRead {
		return ""
	}
	if ast.IsCallExpression(layoutRead) && ast.IsPropertyAccessExpression(tsx.Unreparse(layoutRead.Expression())) {
		return nameOf(tsx.Unreparse(tsx.Unreparse(layoutRead.Expression()).Expression()))
	}
	return ""
}

// The next prefix cannot be chosen until the current prefix is measured, and the interval halves.
func isMeasuredTextBinaryProbe(loop *ast.Node, layoutRead *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsWhileStatement(loop) || !ast.IsBlock(loop.Statement()) || len(tsx.Statements(loop.Statement())) != 4 {
		return false
	}
	condition := ast.SkipOuterExpressions(loop.Expression(), ast.OEKAll)
	if !ast.IsBinaryExpression(condition) || !isAscendingComparison(condition.AsBinaryExpression().OperatorToken.Kind) {
		return false
	}
	conditionOperator := condition.AsBinaryExpression()
	lower := nameOf(conditionOperator.Left)
	upper := nameOf(conditionOperator.Right)
	if lower == "" || upper == "" || lower == upper {
		return false
	}
	body := tsx.Statements(loop.Statement())
	pivot, write, read, decision := body[0], body[1], body[2], body[3]
	start := intervalStart(loop, lower, upper, typeChecker)
	midpoint := variable(pivot, true)
	if start == nil ||
		midpoint == nil ||
		slices.Contains([]string{lower, upper}, midpoint.name) ||
		!midpointOf(midpoint.value, lower, upper, typeChecker) {
		return false
	}
	receiver := prefixWrite(write, start.text, midpoint.name)
	measured := variable(read, true)
	if receiver == "" || measured == nil || measuredReceiver(measured.value, layoutRead) != receiver {
		return false
	}
	if !ast.IsIfStatement(decision) || decision.AsIfStatement().ElseStatement == nil || !ast.IsBinaryExpression(decision.Expression()) {
		return false
	}
	comparison := decision.Expression().AsBinaryExpression()
	if !isMeasurementComparison(comparison.OperatorToken.Kind) {
		return false
	}
	target := comparison.Left
	if nameOf(comparison.Left) == measured.name {
		target = comparison.Right
	}
	if nameOf(comparison.Left) != measured.name && nameOf(comparison.Right) != measured.name {
		return false
	}
	if (!ast.IsIdentifier(target) && !ast.IsNumericLiteral(target)) || nameOf(target) == measured.name {
		return false
	}
	outputs := map[string]bool{}
	for name := range start.bindings {
		if name != lower && name != upper {
			outputs[name] = true
		}
	}
	updates := []string{
		movedBound(decision.AsIfStatement().ThenStatement, midpoint.name, outputs),
		movedBound(decision.AsIfStatement().ElseStatement, midpoint.name, outputs),
	}
	// hi = mid shrinks a half-open interval, but a closed interval can stall when lo === hi.
	upperShrinks := slices.Contains(updates, "-"+upper) ||
		(conditionOperator.OperatorToken.Kind == ast.KindLessThanToken && slices.Contains(updates, "="+upper))
	return slices.Contains(updates, "+"+lower) && upperShrinks
}
