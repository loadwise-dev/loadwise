package rel

import (
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	typeofNames     = []string{"undefined", "object", "boolean", "number", "bigint", "string", "symbol", "function"}
	maxTypoDistance = 2
	identCharRe     = jsre.MustCompile(`[\w$]`, "")
)

func isEqualityOperator(kind ast.Kind) bool {
	switch kind {
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken,
		ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
		return true
	}
	return false
}

func isNegatedEquality(kind ast.Kind) bool {
	return kind == ast.KindExclamationEqualsToken || kind == ast.KindExclamationEqualsEqualsToken
}

func isAssignmentOperator(kind ast.Kind) bool {
	return kind >= ast.KindFirstAssignment && kind <= ast.KindLastAssignment
}

func isAccess(node *ast.Node) bool {
	return node != nil && (ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node))
}

func binaryStartingAt(source *ast.SourceFile, node *ast.Node, matches func(ast.Kind) bool) *ast.Node {
	start := fixkit.Start(source, node)
	return fixkit.Ancestor(node, func(candidate *ast.Node) bool {
		return ast.IsBinaryExpression(candidate) &&
			fixkit.Start(source, candidate) == start &&
			matches(candidate.AsBinaryExpression().OperatorToken.Kind)
	})
}

func replaceOperator(source *ast.SourceFile, binary *ast.Node, operator string) sitefix.Edit {
	return fixkit.ReplaceNode(source, binary.AsBinaryExpression().OperatorToken, operator)
}

func assignmentFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	assignment := binaryStartingAt(source, input.Node, func(kind ast.Kind) bool {
		return kind == ast.KindEqualsToken
	})
	if assignment == nil {
		return nil
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{replaceOperator(source, assignment, "===")},
		Note:           "The condition no longer assigns, so later code that relied on the new value of the variable needs the assignment as its own statement.",
		RequiresReview: true,
	}
}

func isNanReference(expression *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return false
	}
	if ast.IsIdentifier(value) {
		return value.Text() == "NaN"
	}
	if !isAccess(value) {
		return false
	}
	owner := sharedmisc.UnwrapExpression(value.Expression())
	return staticMemberName(value) == "NaN" && owner != nil && ast.IsIdentifier(owner) && owner.Text() == "Number"
}

func nanComparedOperand(binary *ast.Node) *ast.Node {
	bin := binary.AsBinaryExpression()
	if !isEqualityOperator(bin.OperatorToken.Kind) {
		return nil
	}
	leftIsNan := isNanReference(bin.Left)
	rightIsNan := isNanReference(bin.Right)
	if leftIsNan == rightIsNan {
		return nil
	}
	if leftIsNan {
		return bin.Right
	}
	return bin.Left
}

func nanFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	comparison := binaryStartingAt(source, input.Node, isEqualityOperator)
	if comparison == nil {
		return nil
	}
	operand := nanComparedOperand(comparison)
	compStart := fixkit.Start(source, comparison)
	if operand == nil || fixkit.HasCommentBetween(text, compStart, comparison.End()) {
		return nil
	}
	prefix := ""
	if compStart > 0 && identCharRe.Test(text[compStart-1:compStart]) {
		prefix = " "
	}
	bang := ""
	if isNegatedEquality(comparison.AsBinaryExpression().OperatorToken.Kind) {
		bang = "!"
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(source, comparison, prefix+bang+"Number.isNaN("+fixkit.TextOf(source, operand)+")")},
		Note:           "Number.isNaN is true only for the NaN value itself, which is what the comparison was meant to test.",
		RequiresReview: true,
	}
}

func editDistance(firstText string, secondText string) int {
	first, second := utf16.Encode([]rune(firstText)), utf16.Encode([]rune(secondText))
	prev := make([]int, len(second)+1)
	for i := range prev {
		prev[i] = i
	}
	for row := 1; row <= len(first); row++ {
		curr := make([]int, len(second)+1)
		curr[0] = row
		for col := 1; col <= len(second); col++ {
			sub := prev[col-1]
			if first[row-1] != second[col-1] {
				sub++
			}
			curr[col] = min(sub, prev[col]+1, curr[col-1]+1)
		}
		prev = curr
	}
	return prev[len(second)]
}

func closestTypeofName(literal string) string {
	lowered := jskit.ToLowerCase(literal)
	var match string
	count := 0
	for _, name := range typeofNames {
		if editDistance(lowered, name) <= maxTypoDistance {
			match = name
			count++
		}
	}
	if count == 1 {
		return match
	}
	return ""
}

func typeofFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	literal := fixkit.Ancestor(input.Node, ast.IsStringLiteralLike)
	if literal == nil {
		return nil
	}
	name := closestTypeofName(literal.Text())
	if name == "" {
		return nil
	}
	litText := fixkit.TextOf(source, literal)
	quote := litText[:1]
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(source, literal, quote+name+quote)},
		Note:           "'" + literal.Text() + "' looks like a misspelling of '" + name + "'.",
		RequiresReview: true,
	}
}

func plainReceiverText(source *ast.SourceFile, expression *ast.Node) string {
	if ast.IsIdentifier(expression) || expression.Kind == ast.KindThisKeyword {
		return fixkit.TextOf(source, expression)
	}
	if !ast.IsPropertyAccessExpression(expression) {
		return ""
	}
	if plainReceiverText(source, expression.Expression()) == "" {
		return ""
	}
	return fixkit.TextOf(source, expression)
}

func loopIndexName(loop *ast.Node) string {
	init := loop.Initializer()
	if init == nil || !ast.IsVariableDeclarationList(init) {
		return ""
	}
	decls := init.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 {
		return ""
	}
	decl := decls[0]
	start := decl.Initializer()
	if !ast.IsIdentifier(decl.Name()) || start == nil {
		return ""
	}
	if ast.IsNumericLiteral(start) && start.Text() == "0" {
		return decl.Name().Text()
	}
	return ""
}

func stepsByOne(incrementor *ast.Node, index string) bool {
	if incrementor == nil {
		return false
	}
	if ast.IsPostfixUnaryExpression(incrementor) {
		pu := incrementor.AsPostfixUnaryExpression()
		return pu.Operator == ast.KindPlusPlusToken && ast.IsIdentifier(pu.Operand) && pu.Operand.Text() == index
	}
	if ast.IsPrefixUnaryExpression(incrementor) {
		pu := incrementor.AsPrefixUnaryExpression()
		return pu.Operator == ast.KindPlusPlusToken && ast.IsIdentifier(pu.Operand) && pu.Operand.Text() == index
	}
	if ast.IsBinaryExpression(incrementor) {
		bin := incrementor.AsBinaryExpression()
		return bin.OperatorToken.Kind == ast.KindPlusEqualsToken &&
			ast.IsIdentifier(bin.Left) && bin.Left.Text() == index &&
			ast.IsNumericLiteral(bin.Right) && bin.Right.Text() == "1"
	}
	return false
}

func isNamed(expression *ast.Node, name string) bool {
	return expression != nil && ast.IsIdentifier(expression) && expression.Text() == name
}

func staticMemberName(node *ast.Node) string {
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text()
	}
	if ast.IsElementAccessExpression(node) {
		arg := sharedmisc.UnwrapExpression(node.AsElementAccessExpression().ArgumentExpression)
		if arg != nil && ast.IsStringLiteralLike(arg) {
			return arg.Text()
		}
	}
	return ""
}

func lengthReceiver(expression *ast.Node) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if !isAccess(value) {
		return nil
	}
	if staticMemberName(value) == "length" {
		return sharedmisc.UnwrapExpression(value.Expression())
	}
	return nil
}

func isWriteTarget(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if parent == nil {
		return false
	}
	if ast.IsBinaryExpression(parent) {
		bin := parent.AsBinaryExpression()
		return isAssignmentOperator(bin.OperatorToken.Kind) && bin.Left == node
	}
	if ast.IsPrefixUnaryExpression(parent) {
		op := parent.AsPrefixUnaryExpression().Operator
		return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(parent) {
		op := parent.AsPostfixUnaryExpression().Operator
		return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
	}
	return false
}

func changesIndex(node *ast.Node, index string) bool {
	if ast.IsBinaryExpression(node) {
		bin := node.AsBinaryExpression()
		return isAssignmentOperator(bin.OperatorToken.Kind) && isNamed(bin.Left, index)
	}
	if ast.IsPrefixUnaryExpression(node) {
		op := node.AsPrefixUnaryExpression().Operand
		return isWriteTarget(op) && isNamed(op, index)
	}
	if ast.IsPostfixUnaryExpression(node) {
		op := node.AsPostfixUnaryExpression().Operand
		return isWriteTarget(op) && isNamed(op, index)
	}
	return false
}

func comparesIndexToLength(source *ast.SourceFile, node *ast.Node, index string, receiver string) bool {
	if !ast.IsBinaryExpression(node) {
		return false
	}
	bin := node.AsBinaryExpression()
	isLen := func(side *ast.Node) bool {
		r := lengthReceiver(side)
		return r != nil && fixkit.TextOf(source, r) == receiver
	}
	isIdx := func(side *ast.Node) bool {
		return isNamed(sharedmisc.UnwrapExpression(side), index)
	}
	return (isIdx(bin.Left) && isLen(bin.Right)) || (isIdx(bin.Right) && isLen(bin.Left))
}

func isElementRead(source *ast.SourceFile, node *ast.Node, receiver string, index string) bool {
	return ast.IsElementAccessExpression(node) &&
		isNamed(node.AsElementAccessExpression().ArgumentExpression, index) &&
		plainReceiverText(source, node.Expression()) == receiver &&
		!isWriteTarget(node)
}

func withoutParens(expr *ast.Node) *ast.Node {
	return tsx.SkipParentheses(expr)
}

func isNullishLiteral(expr *ast.Node) bool {
	v := withoutParens(expr)
	return v != nil && (v.Kind == ast.KindNullKeyword || isNamed(v, "undefined"))
}

func switchHasUndefinedCase(node *ast.Node) bool {
	for _, clause := range node.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes {
		if !ast.IsCaseClause(clause) {
			continue
		}
		v := withoutParens(clause.Expression())
		if v != nil && ast.IsIdentifier(v) && v.Text() == "undefined" {
			return true
		}
	}
	return false
}

func testsForAbsence(node *ast.Node, isElement func(*ast.Node) bool) bool {
	tracked := func(expr *ast.Node) bool {
		return expr != nil && isElement(withoutParens(expr))
	}
	switch {
	case ast.IsPrefixUnaryExpression(node):
		pu := node.AsPrefixUnaryExpression()
		return pu.Operator == ast.KindExclamationToken && tracked(pu.Operand)
	case ast.IsIfStatement(node) || ast.IsWhileStatement(node):
		return tracked(node.Expression())
	case ast.IsSwitchStatement(node):
		return tracked(node.Expression()) && switchHasUndefinedCase(node)
	case ast.IsConditionalExpression(node):
		return tracked(node.AsConditionalExpression().Condition)
	case isAccess(node):
		return node.QuestionDotToken() != nil && tracked(node.Expression())
	case ast.IsBinaryExpression(node):
		bin := node.AsBinaryExpression()
		kind := bin.OperatorToken.Kind
		if kind == ast.KindQuestionQuestionToken || kind == ast.KindBarBarToken || kind == ast.KindAmpersandAmpersandToken {
			return tracked(bin.Left)
		}
		if !isEqualityOperator(kind) {
			return false
		}
		typeofTracked := func(side *ast.Node) bool {
			v := withoutParens(side)
			return v != nil && ast.IsTypeOfExpression(v) && tracked(v.Expression())
		}
		return (tracked(bin.Left) && isNullishLiteral(bin.Right)) ||
			(tracked(bin.Right) && isNullishLiteral(bin.Left)) ||
			typeofTracked(bin.Left) || typeofTracked(bin.Right)
	}
	return false
}

func directlyDereferenced(read *ast.Node, body *ast.Node) bool {
	access := tsx.Parent(read)
	if !isAccess(access) || access.Expression() != read || access.QuestionDotToken() != nil {
		return false
	}
	for node := access; node != nil && node != body; node = tsx.Parent(node) {
		if ast.IsCallExpression(node) || isAccess(node) {
			if ast.IsOptionalChain(node) {
				return false
			}
		} else if !ast.IsExpressionStatement(node) && !ast.IsParenthesizedExpression(node) &&
			!ast.IsVariableStatement(node) && !ast.IsVariableDeclarationList(node) && !ast.IsVariableDeclaration(node) {
			return false
		}
	}
	return true
}

func canSkipOrChangeRead(source *ast.SourceFile, node *ast.Node, receiver string) bool {
	if ast.IsContinueStatement(node) || ast.IsReturnStatement(node) || ast.IsThrowStatement(node) {
		return true
	}
	if ast.IsBreakStatement(node) {
		parent := tsx.Parent(node)
		return node.AsBreakStatement().Label != nil || (parent == nil || (!ast.IsCaseClause(parent) && !ast.IsDefaultClause(parent)))
	}
	if isWriteTarget(node) {
		return fixkit.TextOf(source, node) == receiver || (isAccess(node) && plainReceiverText(source, node.Expression()) == receiver)
	}
	return ast.IsCallExpression(node) && isAccess(node.Expression()) && plainReceiverText(source, node.Expression().Expression()) == receiver
}

func inclusiveUpperBound(condition *ast.Node, index string) *ast.Node {
	bin := condition.AsBinaryExpression()
	left := sharedmisc.UnwrapExpression(bin.Left)
	right := sharedmisc.UnwrapExpression(bin.Right)
	if bin.OperatorToken.Kind == ast.KindLessThanEqualsToken && isNamed(left, index) {
		return right
	}
	if bin.OperatorToken.Kind == ast.KindGreaterThanEqualsToken && isNamed(right, index) {
		return left
	}
	return nil
}

func readsOnceFromFreshArray(source *ast.SourceFile, loop *ast.Node, receiver string, index string) bool {
	parent := tsx.Parent(loop)
	fs := loop.AsForStatement()
	if parent == nil || !ast.IsBlock(parent) || !ast.IsBlock(fs.Statement) {
		return false
	}
	stmts := tsx.Statements(parent)
	if len(stmts) < 2 || stmts[1] != loop || !ast.IsVariableStatement(stmts[0]) {
		return false
	}
	declList := stmts[0].AsVariableStatement().DeclarationList
	decls := declList.AsVariableDeclarationList().Declarations.Nodes
	if (declList.Flags&ast.NodeFlagsConst) == 0 || len(decls) != 1 {
		return false
	}
	decl := decls[0]
	if !ast.IsIdentifier(decl.Name()) || decl.Name().Text() != receiver || decl.Initializer() == nil {
		return false
	}
	array := decl.Initializer()
	if !ast.IsArrayLiteralExpression(array) || len(array.AsArrayLiteralExpression().Elements.Nodes) == 0 {
		return false
	}
	for _, elem := range array.AsArrayLiteralExpression().Elements.Nodes {
		if !ast.IsLiteralExpression(elem) {
			return false
		}
	}
	init := fs.Initializer
	if init == nil || !ast.IsVariableDeclarationList(init) || (init.Flags&ast.NodeFlagsLet) == 0 {
		return false
	}
	bodyStmts := tsx.Statements(fs.Statement)
	if len(bodyStmts) != 2 || !ast.IsExpressionStatement(bodyStmts[0]) || !ast.IsBreakStatement(bodyStmts[1]) ||
		bodyStmts[1].AsBreakStatement().Label != nil {
		return false
	}
	call := bodyStmts[0].Expression()
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || len(call.Arguments()) != 1 {
		return false
	}
	return isElementRead(source, call.Arguments()[0], receiver, index)
}

func loopIndexPastLengthAt(source *ast.SourceFile, loop *ast.Node) *ast.Node {
	if !ast.IsForStatement(loop) {
		return nil
	}
	fs := loop.AsForStatement()
	index := loopIndexName(loop)
	condition := sharedmisc.UnwrapExpression(fs.Condition)
	if index == "" || condition == nil || !ast.IsBinaryExpression(condition) {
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
	receiver := plainReceiverText(source, lengthOf)
	if receiver == "" || !stepsByOne(fs.Incrementor, index) {
		return nil
	}
	reads := false
	sentinel := false
	maySkipOrMutate := false
	var dereference *ast.Node
	disqualified := false
	elementNames := map[string]bool{}
	isElement := func(expr *ast.Node) bool {
		return isElementRead(source, expr, receiver, index) || (ast.IsIdentifier(expr) && elementNames[expr.Text()])
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if disqualified {
			return
		}
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Initializer() != nil {
			if isElement(withoutParens(node.Initializer())) {
				elementNames[node.Name().Text()] = true
			}
		}
		if changesIndex(node, index) || comparesIndexToLength(source, node, index, receiver) {
			disqualified = true
			return
		}
		if testsForAbsence(node, isElement) {
			sentinel = true
		}
		if canSkipOrChangeRead(source, node, receiver) {
			maySkipOrMutate = true
		}
		if isElementRead(source, node, receiver, index) {
			reads = true
			if !maySkipOrMutate && dereference == nil && directlyDereferenced(node, fs.Statement) {
				dereference = node
			}
		}
		if ast.IsFunctionLike(node) {
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(fs.Statement)
	if !reads || disqualified || readsOnceFromFreshArray(source, loop, receiver, index) {
		return nil
	}
	if sentinel {
		return dereference
	}
	return condition
}

func loopBoundFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	condition := binaryStartingAt(source, input.Node, func(kind ast.Kind) bool {
		return kind == ast.KindLessThanEqualsToken || kind == ast.KindGreaterThanEqualsToken
	})
	if condition == nil {
		return nil
	}
	loop := fixkit.Ancestor(condition, ast.IsForStatement)
	if loop == nil || loopIndexPastLengthAt(source, loop) != condition {
		return nil
	}
	strictOp := "<"
	if condition.AsBinaryExpression().OperatorToken.Kind == ast.KindGreaterThanEqualsToken {
		strictOp = ">"
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{replaceOperator(source, condition, strictOp)},
		Note:           "Valid indexes run from 0 to length - 1, so the loop stops before length.",
		RequiresReview: true,
	}
}
