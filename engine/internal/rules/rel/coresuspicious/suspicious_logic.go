// Port of lib/reliability/suspicious-logic.ts.
package coresuspicious

import (
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	sharedcoreresource "github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The compiler only reports comparison mistakes in JavaScript when checking is switched on for the file.
var (
	javascriptFile  = jsre.MustCompile(`\.(?:[cm]?js|jsx)$`, "i")
	typeCheckPragma = jsre.MustCompile(`(?:\/\/|\/\*)\s*@ts-check\b`, "")
)

var typeofNames = []string{"undefined", "object", "boolean", "number", "bigint", "string", "symbol", "function"}

const maxTypoDistance = 2

// hit is `Hit`.
type hit struct {
	at      *ast.Node
	ruleID  string
	message string
}

// unreachableRunResult is `UnreachableRun`.
type unreachableRunResult struct {
	exit        *ast.Node
	unreachable []*ast.Node
}

func isUncheckedJavascript(context *rule.Context, file string, options *core.CompilerOptions) bool {
	return javascriptFile.Test(file) && options.CheckJs != core.TSTrue && !typeCheckPragma.Test(context.Text)
}

// binaryLeft is `binary.left` as TypeScript has it.
func binaryLeft(binary *ast.Node) *ast.Node {
	return tsx.Unreparse(binary.AsBinaryExpression().Left)
}

// binaryRight is `binary.right` as TypeScript has it.
func binaryRight(binary *ast.Node) *ast.Node {
	return tsx.Unreparse(binary.AsBinaryExpression().Right)
}

// binaryOperator is `binary.operatorToken.kind`.
func binaryOperator(binary *ast.Node) ast.Kind {
	return binary.AsBinaryExpression().OperatorToken.Kind
}

// questionDotToken is `access.questionDotToken` of a property or element access.
func questionDotToken(access *ast.Node) *ast.Node {
	if access.Kind == ast.KindPropertyAccessExpression {
		return access.AsPropertyAccessExpression().QuestionDotToken
	}
	return access.AsElementAccessExpression().QuestionDotToken
}

// --- assignment-in-condition ---

// conditionOf is nil where TypeScript returns undefined.
func conditionOf(node *ast.Node) *ast.Node {
	switch node.Kind {
	case ast.KindIfStatement, ast.KindWhileStatement, ast.KindDoStatement:
		return expressionOf(node)
	case ast.KindForStatement:
		return tsx.Unreparse(node.AsForStatement().Condition)
	case ast.KindConditionalExpression:
		// A ternary's condition needs one pair of parentheses to hold an assignment at all (`x = y ? a : b`
		// assigns the whole ternary), so a second pair marks it as intended.
		condition := tsx.Unreparse(node.AsConditionalExpression().Condition)
		if condition.Kind == ast.KindParenthesizedExpression {
			return expressionOf(condition)
		}
	}
	return nil
}

func isLiteralValue(expression *ast.Node) bool {
	return expression.Kind == ast.KindNumericLiteral ||
		ast.IsStringLiteralLike(expression) ||
		expression.Kind == ast.KindTrueKeyword ||
		expression.Kind == ast.KindFalseKeyword ||
		expression.Kind == ast.KindNullKeyword ||
		(expression.Kind == ast.KindPrefixUnaryExpression && tsx.Unreparse(expression.AsPrefixUnaryExpression().Operand).Kind == ast.KindNumericLiteral)
}

// memberRootName is "" where TypeScript returns undefined.
func memberRootName(expression *ast.Node) string {
	current := expression
	for current.Kind == ast.KindPropertyAccessExpression || current.Kind == ast.KindElementAccessExpression {
		current = expressionOf(current)
	}
	if current.Kind == ast.KindIdentifier {
		return current.Text()
	}
	return ""
}

// `while (node = node.parent)` walks a chain, which is the idiomatic use of an assignment as a condition.
func walksFromItself(left *ast.Node, right *ast.Node) bool {
	return left.Kind == ast.KindIdentifier && memberRootName(right) == left.Text()
}

// Only a right side that could just as well have been compared is reported; a call, `await` or `new` is
// the usual "assign and test" idiom.
func looksLikeComparison(left *ast.Node, right *ast.Node, inLoop bool) bool {
	if isLiteralValue(right) || right.Kind == ast.KindIdentifier {
		return true
	}
	isMemberAccess := right.Kind == ast.KindPropertyAccessExpression || right.Kind == ast.KindElementAccessExpression
	return isMemberAccess && !inLoop && !walksFromItself(left, right)
}

func isAssignableTarget(expression *ast.Node) bool {
	return expression.Kind == ast.KindIdentifier || expression.Kind == ast.KindPropertyAccessExpression ||
		expression.Kind == ast.KindElementAccessExpression
}

// assignmentInCondition returns nil where TypeScript returns undefined.
func assignmentInCondition(node *ast.Node) *hit {
	condition := conditionOf(node)
	if condition == nil || condition.Kind != ast.KindBinaryExpression {
		return nil
	}
	if binaryOperator(condition) != ast.KindEqualsToken || !isAssignableTarget(binaryLeft(condition)) {
		return nil
	}
	inLoop := node.Kind != ast.KindIfStatement && node.Kind != ast.KindConditionalExpression
	if !looksLikeComparison(binaryLeft(condition), binaryRight(condition), inLoop) {
		return nil
	}
	return &hit{
		at:      condition,
		ruleID:  "assignment-in-condition",
		message: "This condition assigns with = instead of comparing, so it overwrites the variable and tests the assigned value. Use === to compare, or wrap the assignment in an extra pair of parentheses if it is intended.",
	}
}

// --- nan-comparison ---

func isNanReference(context *rule.Context, expression *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value.Kind == ast.KindIdentifier {
		return coresyntaxast.IsGlobalNamed(value, "NaN", context.Checker)
	}
	if value.Kind != ast.KindPropertyAccessExpression && value.Kind != ast.KindElementAccessExpression {
		return false
	}
	owner := sharedmisc.UnwrapExpression(expressionOf(value))
	name, ok := coresyntaxast.StaticMemberName(value)
	return ok && name == "NaN" && owner.Kind == ast.KindIdentifier && coresyntaxast.IsGlobalNamed(owner, "Number", context.Checker)
}

// nanSides says which sides of an equality comparison are NaN; ok is false when it is no comparison with NaN.
func nanSides(context *rule.Context, binary *ast.Node) (leftIsNan bool, rightIsNan bool, ok bool) {
	if !sharedcoreresource.IsEqualityOperator(binaryOperator(binary)) {
		return false, false, false
	}
	leftIsNan = isNanReference(context, binaryLeft(binary))
	rightIsNan = isNanReference(context, binaryRight(binary))
	return leftIsNan, rightIsNan, leftIsNan || rightIsNan
}

// nanComparedOperand is the operand compared against NaN, or nil when neither side is NaN or both are.
func nanComparedOperand(context *rule.Context, binary *ast.Node) *ast.Node {
	leftIsNan, rightIsNan, ok := nanSides(context, binary)
	if !ok || leftIsNan == rightIsNan {
		return nil
	}
	if leftIsNan {
		return binaryRight(binary)
	}
	return binaryLeft(binary)
}

func nanComparison(context *rule.Context, node *ast.Node) *hit {
	if node.Kind != ast.KindBinaryExpression {
		return nil
	}
	if _, _, ok := nanSides(context, node); !ok {
		return nil
	}
	outcome := "false"
	if sharedcoreresource.IsNegatedEquality(binaryOperator(node)) {
		outcome = "true"
	}
	return &hit{
		at:      node,
		ruleID:  "nan-comparison",
		message: "This comparison with NaN is always " + outcome + ", because NaN is not equal to anything, itself included. Use Number.isNaN(value) to test for it.",
	}
}

// --- invalid-typeof-comparison ---

// editDistance works on UTF-16 code units like the string indexing of the TypeScript.
func editDistance(first string, second string) int {
	firstUnits := utf16.Encode([]rune(first))
	secondUnits := utf16.Encode([]rune(second))
	previousRow := make([]int, len(secondUnits)+1)
	for index := range previousRow {
		previousRow[index] = index
	}
	for row := 1; row <= len(firstUnits); row++ {
		currentRow := []int{row}
		for column := 1; column <= len(secondUnits); column++ {
			cost := 1
			if firstUnits[row-1] == secondUnits[column-1] {
				cost = 0
			}
			substitution := previousRow[column-1] + cost
			currentRow = append(currentRow, min(substitution, previousRow[column]+1, currentRow[column-1]+1))
		}
		previousRow = currentRow
	}
	return previousRow[len(secondUnits)]
}

// closestTypeofName is the single valid typeof result the literal is a typo of; ties and distant strings have no clear
// answer ("" where TypeScript returns undefined).
func closestTypeofName(literal string) string {
	lowered := jskit.ToLowerCase(literal)
	var near []string
	for _, name := range typeofNames {
		if editDistance(lowered, name) <= maxTypoDistance {
			near = append(near, name)
		}
	}
	if len(near) == 1 {
		return near[0]
	}
	return ""
}

// literalComparedToTypeof returns nil where TypeScript returns undefined.
func literalComparedToTypeof(typeofSide *ast.Node, literalSide *ast.Node) *ast.Node {
	literal := sharedmisc.UnwrapExpression(literalSide)
	if sharedmisc.UnwrapExpression(typeofSide).Kind != ast.KindTypeOfExpression || !ast.IsStringLiteralLike(literal) {
		return nil
	}
	for _, name := range typeofNames {
		if name == literal.Text() {
			return nil
		}
	}
	return literal
}

// `typeof x === 'strng'` either way round, or `case 'strng':` in a `switch (typeof x)`.
func invalidTypeofLiteral(node *ast.Node) *ast.Node {
	if node.Kind == ast.KindCaseClause {
		return literalComparedToTypeof(expressionOf(tsx.Parent(tsx.Parent(node))), expressionOf(node))
	}
	if node.Kind != ast.KindBinaryExpression || !sharedcoreresource.IsEqualityOperator(binaryOperator(node)) {
		return nil
	}
	if literal := literalComparedToTypeof(binaryLeft(node), binaryRight(node)); literal != nil {
		return literal
	}
	return literalComparedToTypeof(binaryRight(node), binaryLeft(node))
}

func invalidTypeofComparison(node *ast.Node) *hit {
	literal := invalidTypeofLiteral(node)
	if literal == nil {
		return nil
	}
	return &hit{
		at:      literal,
		ruleID:  "invalid-typeof-comparison",
		message: "typeof never returns '" + literal.Text() + "', so this comparison can never match. Compare with one of " + strings.Join(typeofNames, ", ") + ".",
	}
}

// --- unreachable-code ---

// containerStatements is nil where TypeScript returns undefined.
func containerStatements(node *ast.Node) []*ast.Node {
	switch node.Kind {
	case ast.KindBlock, ast.KindModuleBlock, ast.KindCaseClause, ast.KindDefaultClause, ast.KindSourceFile:
		return tsx.Statements(node)
	}
	return nil
}

func isExit(statement *ast.Node) bool {
	switch statement.Kind {
	case ast.KindReturnStatement, ast.KindThrowStatement, ast.KindBreakStatement, ast.KindContinueStatement:
		return true
	}
	return false
}

func exitWord(statement *ast.Node) string {
	if statement.Kind == ast.KindReturnStatement {
		return "return"
	}
	if statement.Kind == ast.KindThrowStatement {
		return "throw"
	}
	if statement.Kind == ast.KindBreakStatement {
		return "break"
	}
	return "continue"
}

func isHoistedOrTypeOnly(statement *ast.Node) bool {
	if statement.Kind == ast.KindFunctionDeclaration || statement.Kind == ast.KindInterfaceDeclaration {
		return true
	}
	if statement.Kind == ast.KindTypeAliasDeclaration || statement.Kind == ast.KindEmptyStatement {
		return true
	}
	if statement.Kind != ast.KindVariableStatement {
		return false
	}
	list := statement.AsVariableStatement().DeclarationList
	isVar := list.Flags&ast.NodeFlagsBlockScoped == 0
	if !isVar {
		return false
	}
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if tsx.Unreparse(declaration.Initializer()) != nil {
			return false
		}
	}
	return true
}

// `case 1: return x; break;` is a common defensive habit that does no harm.
func isCaseClauseBreak(statement *ast.Node) bool {
	return statement.Kind == ast.KindBreakStatement &&
		statement.AsBreakStatement().Label == nil &&
		isCaseOrDefaultClause(tsx.Parent(statement))
}

// unreachableRun returns nil where TypeScript returns undefined.
func unreachableRun(statements []*ast.Node) *unreachableRunResult {
	exitIndex := -1
	for index, statement := range statements {
		if isExit(statement) {
			exitIndex = index
			break
		}
	}
	if exitIndex == -1 {
		return nil
	}
	var unreachable []*ast.Node
	for _, statement := range statements[exitIndex+1:] {
		if !isHoistedOrTypeOnly(statement) && !isCaseClauseBreak(statement) {
			unreachable = append(unreachable, statement)
		}
	}
	if len(unreachable) == 0 {
		return nil
	}
	return &unreachableRunResult{exit: statements[exitIndex], unreachable: unreachable}
}

func unreachableCode(node *ast.Node) *hit {
	statements := containerStatements(node)
	if statements == nil {
		return nil
	}
	run := unreachableRun(statements)
	if run == nil {
		return nil
	}
	return &hit{
		at:      run.unreachable[0],
		ruleID:  "unreachable-code",
		message: "This code follows a " + exitWord(run.exit) + " in the same block, so it never runs. Delete it, or move it before the " + exitWord(run.exit) + ".",
	}
}

// --- loop-index-past-length ---

// Plain names and property chains only: a call could return a different array each time it is evaluated. ok is false
// where TypeScript returns undefined.
func plainReceiverText(context *rule.Context, expression *ast.Node) (text string, ok bool) {
	if expression.Kind == ast.KindIdentifier || expression.Kind == ast.KindThisKeyword {
		return context.NodeText(expression), true
	}
	if expression.Kind != ast.KindPropertyAccessExpression {
		return "", false
	}
	if _, ok := plainReceiverText(context, expressionOf(expression)); !ok {
		return "", false
	}
	return context.NodeText(expression), true
}

// loopIndexName is "" where TypeScript returns undefined.
func loopIndexName(loop *ast.Node) string {
	initializer := tsx.Unreparse(loop.AsForStatement().Initializer)
	if initializer == nil || initializer.Kind != ast.KindVariableDeclarationList || len(initializer.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return ""
	}
	declaration := initializer.AsVariableDeclarationList().Declarations.Nodes[0]
	start := tsx.Unreparse(declaration.Initializer())
	if declaration.Name().Kind != ast.KindIdentifier || start == nil {
		return ""
	}
	// Only a loop that starts at 0 can run one pass past the end; a 1-based `i <= length` loop is valid.
	if start.Kind == ast.KindNumericLiteral && start.Text() == "0" {
		return declaration.Name().Text()
	}
	return ""
}

func stepsByOne(incrementor *ast.Node, index string) bool {
	if incrementor == nil {
		return false
	}
	if incrementor.Kind == ast.KindPostfixUnaryExpression || incrementor.Kind == ast.KindPrefixUnaryExpression {
		operator, operand := unaryOperatorAndOperand(incrementor)
		return operator == ast.KindPlusPlusToken && operand.Kind == ast.KindIdentifier && operand.Text() == index
	}
	return incrementor.Kind == ast.KindBinaryExpression &&
		binaryOperator(incrementor) == ast.KindPlusEqualsToken &&
		binaryLeft(incrementor).Kind == ast.KindIdentifier &&
		binaryLeft(incrementor).Text() == index &&
		binaryRight(incrementor).Kind == ast.KindNumericLiteral &&
		binaryRight(incrementor).Text() == "1"
}

// unaryOperatorAndOperand reads a prefix or postfix unary expression.
func unaryOperatorAndOperand(node *ast.Node) (operator ast.Kind, operand *ast.Node) {
	if node.Kind == ast.KindPrefixUnaryExpression {
		data := node.AsPrefixUnaryExpression()
		return data.Operator, tsx.Unreparse(data.Operand)
	}
	data := node.AsPostfixUnaryExpression()
	return data.Operator, tsx.Unreparse(data.Operand)
}

func isNamed(expression *ast.Node, name string) bool {
	return expression.Kind == ast.KindIdentifier && expression.Text() == name
}

// The receiver of `items.length` or `items['length']`; nil where TypeScript returns undefined.
func lengthReceiver(expression *ast.Node) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if value.Kind != ast.KindPropertyAccessExpression && value.Kind != ast.KindElementAccessExpression {
		return nil
	}
	if name, ok := coresyntaxast.StaticMemberName(value); ok && name == "length" {
		return sharedmisc.UnwrapExpression(expressionOf(value))
	}
	return nil
}

func isWriteTarget(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if parent.Kind == ast.KindBinaryExpression {
		return sharedcoreresource.IsAssignmentOperator(binaryOperator(parent)) && binaryLeft(parent) == node
	}
	if parent.Kind != ast.KindPrefixUnaryExpression && parent.Kind != ast.KindPostfixUnaryExpression {
		return false
	}
	operator, _ := unaryOperatorAndOperand(parent)
	return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
}

func changesIndex(node *ast.Node, index string) bool {
	if node.Kind == ast.KindBinaryExpression {
		return sharedcoreresource.IsAssignmentOperator(binaryOperator(node)) && isNamed(binaryLeft(node), index)
	}
	if node.Kind != ast.KindPrefixUnaryExpression && node.Kind != ast.KindPostfixUnaryExpression {
		return false
	}
	_, operand := unaryOperatorAndOperand(node)
	return isWriteTarget(operand) && isNamed(operand, index)
}

// `if (i < arr.length)` inside the body means the author already guards the last pass.
func comparesIndexToLength(context *rule.Context, node *ast.Node, index string, receiver string) bool {
	if node.Kind != ast.KindBinaryExpression {
		return false
	}
	isLength := func(side *ast.Node) bool {
		lengthOf := lengthReceiver(side)
		return lengthOf != nil && context.NodeText(lengthOf) == receiver
	}
	isIndex := func(side *ast.Node) bool { return isNamed(sharedmisc.UnwrapExpression(side), index) }
	left, right := binaryLeft(node), binaryRight(node)
	return (isIndex(left) && isLength(right)) || (isIndex(right) && isLength(left))
}

func isElementRead(context *rule.Context, node *ast.Node, receiver string, index string) bool {
	if node.Kind != ast.KindElementAccessExpression || !isNamed(tsx.Unreparse(node.AsElementAccessExpression().ArgumentExpression), index) {
		return false
	}
	text, ok := plainReceiverText(context, expressionOf(node))
	return ok && text == receiver && !isWriteTarget(node)
}

func isNullishLiteral(expression *ast.Node) bool {
	value := coresyntaxast.WithoutParentheses(expression)
	return value.Kind == ast.KindNullKeyword || isNamed(value, "undefined")
}

func switchHasUndefinedCase(context *rule.Context, node *ast.Node) bool {
	for _, clause := range node.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes {
		if clause.Kind != ast.KindCaseClause {
			continue
		}
		value := coresyntaxast.WithoutParentheses(expressionOf(clause))
		if value.Kind == ast.KindIdentifier && coresyntaxast.IsGlobalNamed(value, "undefined", context.Checker) {
			return true
		}
	}
	return false
}

// Operators that test their left operand for a value: `t ?? fallback`, `t || fallback`, `t && use(t)`.
func isAbsenceTestingOperator(kind ast.Kind) bool {
	return kind == ast.KindQuestionQuestionToken || kind == ast.KindBarBarToken || kind == ast.KindAmpersandAmpersandToken
}

// What a loop body does with the element it just read when it expects the read to come back empty: `!t`,
// `t === undefined`, `t == null`, `typeof t === 'undefined'`, `if (t)`, `t?.x`, `t || fallback` or
// `case undefined:`. A loop written as a sentinel pass (`<=` so the last pass sees undefined and flushes) is
// intended.
func testsForAbsence(context *rule.Context, node *ast.Node, isElement func(expression *ast.Node) bool) bool {
	tracked := func(expression *ast.Node) bool { return isElement(coresyntaxast.WithoutParentheses(expression)) }
	switch node.Kind {
	case ast.KindPrefixUnaryExpression:
		operator, operand := unaryOperatorAndOperand(node)
		return operator == ast.KindExclamationToken && tracked(operand)
	case ast.KindIfStatement, ast.KindWhileStatement:
		return tracked(expressionOf(node))
	case ast.KindSwitchStatement:
		return tracked(expressionOf(node)) && switchHasUndefinedCase(context, node)
	case ast.KindConditionalExpression:
		return tracked(tsx.Unreparse(node.AsConditionalExpression().Condition))
	case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
		return questionDotToken(node) != nil && tracked(expressionOf(node))
	case ast.KindBinaryExpression:
	default:
		return false
	}
	kind := binaryOperator(node)
	if isAbsenceTestingOperator(kind) {
		return tracked(binaryLeft(node))
	}
	if !sharedcoreresource.IsEqualityOperator(kind) {
		return false
	}
	typeofName := func(side *ast.Node) bool {
		value := coresyntaxast.WithoutParentheses(side)
		return value.Kind == ast.KindTypeOfExpression && tracked(expressionOf(value))
	}
	left, right := binaryLeft(node), binaryRight(node)
	return (tracked(left) && isNullishLiteral(right)) ||
		(tracked(right) && isNullishLiteral(left)) ||
		typeofName(left) ||
		typeofName(right)
}

// A fallback on one read cannot protect a separate dereference. Only follow straight-line
// expressions here, never the guarded right side of an operator or a conditional branch.
func directlyDereferenced(read *ast.Node, body *ast.Node) bool {
	access := tsx.Parent(read)
	if !sharedcoreresource.IsAccess(access) || expressionOf(access) != read || questionDotToken(access) != nil {
		return false
	}
	for node := access; node != body; node = tsx.Parent(node) {
		if node.Kind == ast.KindCallExpression || sharedcoreresource.IsAccess(node) {
			if ast.IsOptionalChain(node) {
				return false
			}
		} else if node.Kind != ast.KindExpressionStatement &&
			node.Kind != ast.KindParenthesizedExpression &&
			node.Kind != ast.KindVariableStatement &&
			node.Kind != ast.KindVariableDeclarationList &&
			node.Kind != ast.KindVariableDeclaration {
			return false
		}
	}
	return true
}

func canSkipOrChangeRead(context *rule.Context, node *ast.Node, receiver string) bool {
	switch node.Kind {
	case ast.KindContinueStatement, ast.KindReturnStatement, ast.KindThrowStatement:
		return true
	case ast.KindBreakStatement:
		// A plain break directly in a case exits the switch, not the loop.
		return node.AsBreakStatement().Label != nil || !isCaseOrDefaultClause(tsx.Parent(node))
	}
	if isWriteTarget(node) {
		if context.NodeText(node) == receiver {
			return true
		}
		if !sharedcoreresource.IsAccess(node) {
			return false
		}
		text, ok := plainReceiverText(context, expressionOf(node))
		return ok && text == receiver
	}
	if node.Kind != ast.KindCallExpression || !sharedcoreresource.IsAccess(expressionOf(node)) {
		return false
	}
	text, ok := plainReceiverText(context, expressionOf(expressionOf(node)))
	return ok && text == receiver
}

// readPastLengthSite returns nil where TypeScript returns undefined.
func readPastLengthSite(context *rule.Context, body *ast.Node, receiver string, index string, condition *ast.Node) *ast.Node {
	reads := false
	sentinel := false
	maySkipOrMutate := false
	var dereference *ast.Node
	disqualified := false
	// Locals holding the element, as in `const t = tokens[i]`.
	elementNames := map[string]bool{}
	isElement := func(expression *ast.Node) bool {
		return isElementRead(context, expression, receiver, index) || (expression.Kind == ast.KindIdentifier && elementNames[expression.Text()])
	}
	walkSkippingFunctions(body, func(node *ast.Node) bool {
		if node.Kind == ast.KindVariableDeclaration && node.Name().Kind == ast.KindIdentifier && tsx.Unreparse(node.Initializer()) != nil {
			if isElement(coresyntaxast.WithoutParentheses(tsx.Unreparse(node.Initializer()))) {
				elementNames[node.Name().Text()] = true
			}
		}
		if changesIndex(node, index) || comparesIndexToLength(context, node, index, receiver) {
			disqualified = true
			return true
		}
		if testsForAbsence(context, node, isElement) {
			sentinel = true
		}
		if canSkipOrChangeRead(context, node, receiver) {
			maySkipOrMutate = true
		}
		if !isElementRead(context, node, receiver, index) {
			return false
		}
		reads = true
		if !maySkipOrMutate && dereference == nil && directlyDereferenced(node, body) {
			dereference = node
		}
		return false
	})
	if !reads || disqualified {
		return nil
	}
	if sentinel {
		return dereference
	}
	return condition
}

// walkSkippingFunctions is `walkNodes(root, visit, ts.isFunctionLike)`: function-like nodes are visited, not entered.
func walkSkippingFunctions(root *ast.Node, visit func(node *ast.Node) bool) {
	relmisc.WalkNodes(root, visit, ast.IsFunctionLike)
}

// The bound of `i <= bound` or `bound >= i`; nil where TypeScript returns undefined.
func inclusiveUpperBound(condition *ast.Node, index string) *ast.Node {
	kind := binaryOperator(condition)
	left := sharedmisc.UnwrapExpression(binaryLeft(condition))
	right := sharedmisc.UnwrapExpression(binaryRight(condition))
	if kind == ast.KindLessThanEqualsToken && isNamed(left, index) {
		return right
	}
	if kind == ast.KindGreaterThanEqualsToken && isNamed(right, index) {
		return left
	}
	return nil
}

// A fresh block-local array cannot escape before the first indexed read. Limit this to
// a linear body so nothing can mutate the array or skip the break before another pass.
func readsOnceFromFreshArray(context *rule.Context, loop *ast.Node, receiver string, index string) bool {
	loopBlock := tsx.Parent(loop)
	loopBody := loop.AsForStatement().Statement
	if loopBlock.Kind != ast.KindBlock || loopBody.Kind != ast.KindBlock {
		return false
	}
	siblings := tsx.Statements(loopBlock)
	declarationStatement, firstLoop := elementAt(siblings, 0), elementAt(siblings, 1)
	if firstLoop != loop || declarationStatement == nil || declarationStatement.Kind != ast.KindVariableStatement {
		return false
	}
	declarationList := declarationStatement.AsVariableStatement().DeclarationList
	declarations := declarationList.AsVariableDeclarationList().Declarations.Nodes
	if declarationList.Flags&ast.NodeFlagsConst == 0 || len(declarations) != 1 {
		return false
	}
	declaration := declarations[0]
	arrayInitializer := tsx.Unreparse(declaration.Initializer())
	if declaration.Name().Kind != ast.KindIdentifier || declaration.Name().Text() != receiver || arrayInitializer == nil {
		return false
	}
	if arrayInitializer.Kind != ast.KindArrayLiteralExpression || len(arrayInitializer.AsArrayLiteralExpression().Elements.Nodes) == 0 {
		return false
	}
	for _, element := range arrayInitializer.AsArrayLiteralExpression().Elements.Nodes {
		if !ast.IsLiteralExpression(element) {
			return false
		}
	}
	initializer := tsx.Unreparse(loop.AsForStatement().Initializer)
	if initializer == nil || initializer.Kind != ast.KindVariableDeclarationList || initializer.Flags&ast.NodeFlagsLet == 0 {
		return false
	}
	bodyStatements := tsx.Statements(loopBody)
	readStatement, exitStatement := elementAt(bodyStatements, 0), elementAt(bodyStatements, 1)
	if len(bodyStatements) != 2 || readStatement.Kind != ast.KindExpressionStatement {
		return false
	}
	if exitStatement.Kind != ast.KindBreakStatement || exitStatement.AsBreakStatement().Label != nil {
		return false
	}
	call := expressionOf(readStatement)
	if call.Kind != ast.KindCallExpression || expressionOf(call).Kind != ast.KindIdentifier || len(tsx.Arguments(call)) != 1 {
		return false
	}
	return isElementRead(context, tsx.Unreparse(tsx.Arguments(call)[0]), receiver, index)
}

// loopIndexPastLength returns nil where TypeScript returns undefined.
func loopIndexPastLength(context *rule.Context, node *ast.Node) *hit {
	if node.Kind != ast.KindForStatement {
		return nil
	}
	index := loopIndexName(node)
	condition := sharedmisc.UnwrapExpression(node.AsForStatement().Condition)
	if index == "" || condition == nil || condition.Kind != ast.KindBinaryExpression {
		return nil
	}
	bound := inclusiveUpperBound(condition, index)
	if bound == nil {
		return nil
	}
	lengthOf := lengthReceiver(bound)
	if lengthOf == nil {
		return nil
	}
	receiver, ok := plainReceiverText(context, lengthOf)
	if !ok || receiver == "" || !stepsByOne(tsx.Unreparse(node.AsForStatement().Incrementor), index) {
		return nil
	}
	site := readPastLengthSite(context, node.AsForStatement().Statement, receiver, index, condition)
	if site == nil || readsOnceFromFreshArray(context, node, receiver, index) {
		return nil
	}
	// Keep the intentional final pass. The bound fix only applies to a finding on the condition.
	if site != condition {
		return &hit{
			at:      site,
			ruleID:  "loop-index-past-length",
			message: "This read dereferences " + receiver + "[" + index + "] when " + index + " reaches " + receiver + ".length. Guard this read before accessing a property on the final pass.",
		}
	}
	isReversed := binaryOperator(condition) == ast.KindGreaterThanEqualsToken
	boundText := index + " <= " + receiver + ".length"
	strictOperator := "<"
	if isReversed {
		boundText = receiver + ".length >= " + index
		strictOperator = ">"
	}
	return &hit{
		at:      condition,
		ruleID:  "loop-index-past-length",
		message: "This loop runs while " + boundText + ", so it can read " + receiver + "[" + index + "] past the end and get undefined. Use " + strictOperator + " to stop before length.",
	}
}

// Fixture sources hold deliberately odd code as sample input.
var fixtureFolder = jsre.MustCompile(`(?:^|\/)(?:__fixtures__|fixtures?)\/`, "i")

// CheckSuspiciousLogic is checkSuspiciousLogic; sourceFile, the compiler options and the checker come from context.
func CheckSuspiciousLogic(context *rule.Context, file string) []*rule.Finding {
	return checkSuspiciousLogic(context, file, context.Program.Options)
}

func checkSuspiciousLogic(context *rule.Context, file string, options *core.CompilerOptions) []*rule.Finding {
	if sharedcoreresource.IsIgnoredSource(context.FS(), context.File, file) {
		return []*rule.Finding{}
	}
	detectors := []func(node *ast.Node) *hit{
		assignmentInCondition,
		func(node *ast.Node) *hit { return loopIndexPastLength(context, node) },
	}
	// The compiler already reports these in checked files, so only unchecked JavaScript is left to us.
	if isUncheckedJavascript(context, file, options) {
		detectors = append(detectors, func(node *ast.Node) *hit { return nanComparison(context, node) }, invalidTypeofComparison)
	}
	if options.AllowUnreachableCode != core.TSFalse && !fixtureFolder.Test(system.NormalizeSlashes(file)) {
		detectors = append(detectors, unreachableCode)
	}
	findings := []*rule.Finding{}
	walkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		for _, detect := range detectors {
			found := detect(node)
			if found == nil {
				continue
			}
			line, character := tsx.ECMALineAndCharacter(context.File, context.Start(found.at))
			findings = append(findings, rule.NewFinding(file, line+1, character+1, found.ruleID, found.message))
		}
		return false
	})
	return findings
}
