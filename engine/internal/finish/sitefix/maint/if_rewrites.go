package maint

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func isJump(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindReturnStatement, ast.KindThrowStatement, ast.KindBreakStatement, ast.KindContinueStatement:
		return true
	}
	return false
}

// maxCopiedJumpLength bounds a short jump that may be repeated earlier.
const maxCopiedJumpLength = 60

func copyableJump(statement *ast.Node, sameBlock bool) (string, bool) {
	if statement == nil || !isJump(statement) {
		return "", false
	}
	// A name or call copied across a lexical scope can observe a shadowed binding or run before a disposer.
	if !sameBlock && (statement.Kind == ast.KindReturnStatement || statement.Kind == ast.KindThrowStatement) {
		if expression := tsx.Unreparse(statement.Expression()); expression != nil && !ast.IsLiteralExpression(expression) {
			return "", false
		}
	}
	jump := text(statement)
	if jskit.Length(jump) <= maxCopiedJumpLength && !strings.Contains(jump, "\n") {
		return strings.TrimSuffix(jump, ";"), true
	}
	return "", false
}

func loopBody(node *ast.Node) *ast.Node {
	if ast.IsIterationStatement(node, false) {
		return node.Statement()
	}
	return nil
}

// tailExit is the exit that skips nothing when the statement completes; false for none.
func tailExit(statement *ast.Node, destinationBlock *ast.Node) (string, bool) {
	if destinationBlock == nil {
		destinationBlock = parent(statement)
	}
	current := statement
	for {
		owner := parent(current)
		if owner == nil {
			return "", false
		}
		if loopBody(owner) == current {
			return "continue", true
		}
		if owner.Kind == ast.KindIfStatement && tsx.Unreparse(owner.Expression()) != current {
			current = owner
			continue
		}
		if owner.Kind != ast.KindBlock {
			return "", false
		}
		siblings := tsx.Statements(owner)
		index := indexOfNode(siblings, current)
		if index != len(siblings)-1 {
			var next *ast.Node
			if index+1 < len(siblings) {
				next = siblings[index+1]
			}
			return copyableJump(next, owner == destinationBlock)
		}
		grand := parent(owner)
		if functionWithBody(grand) && grand.Body() == owner {
			return "return", true
		}
		if grand != nil && loopBody(grand) == owner {
			return "continue", true
		}
		if grand != nil && grand.Kind == ast.KindIfStatement {
			current = grand
		} else if grand != nil && grand.Kind == ast.KindBlock {
			current = owner
		} else {
			return "", false
		}
	}
}

// scopeOwner is the scope that statements join when they move out of a block directly inside block.
func scopeOwner(block *ast.Node) *ast.Node {
	owner := parent(block)
	if functionWithBody(owner) || ast.IsIterationStatement(owner, false) {
		return owner
	}
	return block
}

var (
	ifHead    = regexp.MustCompile(`^if` + jsSpaceClass + `*\(` + jsSpaceClass + `*$`)
	ifTail    = regexp.MustCompile(`^` + jsSpaceClass + `*\)` + jsSpaceClass + `*$`)
	elseGap   = regexp.MustCompile(`^` + jsSpaceClass + `*else` + jsSpaceClass + `*$`)
	elseOnly  = regexp.MustCompile(`^[ \t]*else[ \t]*$`)
	finalLine = regexp.MustCompile(`\r?\n$`)
)

// cleanHeader: `if (condition) {` with nothing but whitespace around the condition.
func cleanHeader(statement *ast.Node) bool {
	source := sourceOf(statement)
	text := source.Text()
	ifStatement := statement.AsIfStatement()
	condition := tsx.Unreparse(ifStatement.Expression)
	head := slice(text, start(statement), tsx.Start(source, condition))
	tail := slice(text, condition.End(), tsx.Start(source, ifStatement.ThenStatement))
	return ifHead.MatchString(head) && ifTail.MatchString(tail)
}

func dropFinalBreak(text string) string { return finalLine.ReplaceAllString(text, "") }

func endsWithJump(block *ast.Node) bool {
	statements := tsx.Statements(block)
	return len(statements) > 0 && isJump(statements[len(statements)-1])
}

// alwaysExits: every path through the statement jumps past the next sibling.
func alwaysExits(statement *ast.Node) bool {
	if isJump(statement) {
		return true
	}
	switch statement.Kind {
	case ast.KindBlock:
		for _, child := range tsx.Statements(statement) {
			if alwaysExits(child) {
				return true
			}
		}
		return false
	case ast.KindTryStatement:
		try := statement.AsTryStatement()
		if try.FinallyBlock != nil && alwaysExits(try.FinallyBlock) {
			return true
		}
		return alwaysExits(try.TryBlock) && (try.CatchClause == nil || alwaysExits(try.CatchClause.AsCatchClause().Block))
	case ast.KindIfStatement:
		ifStatement := statement.AsIfStatement()
		return ifStatement.ElseStatement != nil && alwaysExits(ifStatement.ThenStatement) && alwaysExits(ifStatement.ElseStatement)
	}
	return false
}

// rewriteEnd is the end of the rewritten span; false when removing the now unreachable jump would lose a comment.
func rewriteEnd(statement *ast.Node, moved *ast.Node) (int, bool) {
	owner := parent(statement)
	var siblings []*ast.Node
	if owner.Kind == ast.KindBlock {
		siblings = tsx.Statements(owner)
	}
	var follower *ast.Node
	if index := indexOfNode(siblings, statement) + 1; index < len(siblings) {
		follower = siblings[index]
	}
	if follower == nil || !isJump(follower) || !alwaysExits(moved) {
		return statement.End(), true
	}
	if !ownsLines(follower) || !blank(slice(sourceOf(statement).Text(), statement.End(), start(follower))) {
		return 0, false
	}
	return follower.End(), true
}

func andOperands(expression *ast.Node) []*ast.Node {
	bare := withoutParentheses(expression)
	if ast.IsBinaryExpression(bare) && bare.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		return append(andOperands(bare.AsBinaryExpression().Left), andOperands(bare.AsBinaryExpression().Right)...)
	}
	return []*ast.Node{bare}
}

func hasLength(expression *ast.Node, typeChecker *checker.Checker) bool {
	receiver := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(expression))
	// An unresolved import reads as `any`, which says nothing about what `.length` holds.
	if receiver.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return false
	}
	return receiver.Flags()&checker.TypeFlagsStringLike != 0 || typeChecker.IsArrayLikeType(receiver)
}

// lengthRead is a `.length` read of a string or array, which is never negative or NaN.
func lengthRead(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if expression.Kind != ast.KindPropertyAccessExpression || expression.Name().Text() != "length" {
		return nil
	}
	if expression.AsPropertyAccessExpression().QuestionDotToken == nil && hasLength(tsx.Unreparse(expression.Expression()), typeChecker) {
		return expression
	}
	return nil
}

// nonEmptyTest is the access of `x.length`, `x.length > 0` or `x.length !== 0`.
func nonEmptyTest(operand *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsBinaryExpression(operand) {
		return lengthRead(operand, typeChecker)
	}
	binary := operand.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if (operator != ast.KindGreaterThanToken && operator != ast.KindExclamationEqualsEqualsToken) || text(binary.Right) != "0" {
		return nil
	}
	return lengthRead(binary.Left, typeChecker)
}

// stableReference is a plain name or property path, read twice without side effects.
func stableReference(expression *ast.Node) bool {
	if ast.IsIdentifier(expression) || expression.Kind == ast.KindThisKeyword {
		return true
	}
	return expression.Kind == ast.KindPropertyAccessExpression && expression.AsPropertyAccessExpression().QuestionDotToken == nil &&
		stableReference(tsx.Unreparse(expression.Expression()))
}

var comparisonFlips = map[ast.Kind]string{
	ast.KindGreaterThanToken:       "<=",
	ast.KindGreaterThanEqualsToken: "<",
	ast.KindLessThanToken:          ">=",
	ast.KindLessThanEqualsToken:    ">",
}

func neverNaN(expression *ast.Node, typeChecker *checker.Checker) bool {
	return expression.Kind == ast.KindNumericLiteral || lengthRead(expression, typeChecker) != nil
}

func flippedComparison(operand *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if !ast.IsBinaryExpression(operand) {
		return "", false
	}
	binary := operand.AsBinaryExpression()
	flipped, ok := comparisonFlips[binary.OperatorToken.Kind]
	if !ok {
		return "", false
	}
	if lengthRead(binary.Left, typeChecker) == nil && lengthRead(binary.Right, typeChecker) == nil {
		return "", false
	}
	if !neverNaN(binary.Left, typeChecker) || !neverNaN(binary.Right, typeChecker) {
		return "", false
	}
	return text(binary.Left) + " " + flipped + " " + text(binary.Right), true
}

func isLogicalBinary(node *ast.Node) bool {
	if !ast.IsBinaryExpression(node) {
		return false
	}
	switch node.AsBinaryExpression().OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken:
		return true
	}
	return false
}

// negatedLengthTest negates a plain `&&` chain over string or array lengths; false when nothing reads better.
func (r *run) negatedLengthTest(expression *ast.Node) (string, bool) {
	operands := andOperands(expression)
	for _, operand := range operands {
		if isLogicalBinary(operand) {
			return "", false
		}
	}
	for _, operand := range operands {
		if operand.Kind == ast.KindPrefixUnaryExpression {
			return "", false
		}
	}
	typeChecker := r.originalChecker(sourceOf(expression))
	if typeChecker == nil {
		panic("maint: no isolated program")
	}
	var negated []string
	improved := false
	for index := 0; index < len(operands); index++ {
		operand := operands[index]
		var access *ast.Node
		if index+1 < len(operands) {
			access = nonEmptyTest(operands[index+1], typeChecker)
		}
		// Optional chaining removes the truthiness guard, so check the type before it narrowed.
		if access != nil && stableReference(operand) && text(tsx.Unreparse(access.Expression())) == text(operand) && hasLength(operand, typeChecker) {
			negated = append(negated, "!"+text(operand)+"?.length")
			improved = true
			index++
			continue
		}
		if flipped, ok := flippedComparison(operand, typeChecker); ok {
			improved = true
			negated = append(negated, flipped)
		} else {
			negated = append(negated, negateCondition(operand))
		}
	}
	if !improved {
		return "", false
	}
	return strings.Join(negated, " || "), true
}

// negatedHeader is `if (<negated condition>) rest` as one readable line.
func (r *run) negatedHeader(statement *ast.Node, indentation string, rest string) (string, bool) {
	condition := tsx.Unreparse(statement.AsIfStatement().Expression)
	negated, ok := r.negatedLengthTest(condition)
	if !ok {
		negated = negateCondition(condition)
	}
	single, ok := singleLine(negated, condition)
	if !ok {
		return "", false
	}
	line := indentation + "if (" + single + ") " + rest
	if readableCondition(line, clauseCount(condition)) {
		return line, true
	}
	return "", false
}

type liftedLoop struct {
	lines string
	step  string
}

// liftLoop: an unbraced loop keeps its own iterator bindings and its break/continue targets when lifted.
func liftLoop(loop *ast.Node, indentation string) (liftedLoop, bool) {
	if !ast.IsIterationStatement(loop, false) || !ownsLines(loop) || hasMultilineLiteral(loop) {
		return liftedLoop{}, false
	}
	text := sourceOf(loop).Text()
	loopStart := start(loop)
	loopIndentation := indentationAt(text, loopStart)
	if !strings.HasPrefix(loopIndentation, indentation) || loopIndentation == indentation {
		return liftedLoop{}, false
	}
	step := loopIndentation[len(indentation):]
	lines, ok := dedentLines(slice(text, lineStart(text, loopStart), loop.End()), step)
	if !ok {
		return liftedLoop{}, false
	}
	return liftedLoop{lines: lines, step: step}, true
}

func canLiftBlock(block *ast.Node) bool {
	statements := tsx.Statements(block)
	// Extending a using declaration's lifetime delays its cleanup past the enclosing branch.
	for _, statement := range statements {
		if statement.Kind == ast.KindVariableStatement && statement.AsVariableStatement().DeclarationList.LoadFlags()&ast.NodeFlagsUsing != 0 {
			return false
		}
	}
	return canHoist(statements, scopeOwner(parent(parent(block))), block)
}

// guardClause: `if (a) { ...rest }` at the end of a function or loop body becomes `if (!a) return; ...rest`.
func (r *run) guardClause(statement *ast.Node) *sitefix.Edit {
	exit, hasExit := tailExit(statement, nil)
	ifStatement := statement.AsIfStatement()
	then := ifStatement.ThenStatement
	if !hasExit || exit == "" || ifStatement.ElseStatement != nil || parent(statement).Kind != ast.KindBlock {
		return nil
	}
	if !ownsLines(statement) || !cleanHeader(statement) || hasMultilineLiteral(then) {
		return nil
	}
	text := sourceOf(statement).Text()
	indentation := indentationAt(text, start(statement))
	guard, ok := r.negatedHeader(statement, indentation, exit+";")
	if !ok {
		return nil
	}
	if then.Kind != ast.KindBlock {
		if loop, ok := liftLoop(then, indentation); ok {
			return &sitefix.Edit{Start: lineStart(text, start(statement)), End: statement.End(), NewText: guard + newlineOf(text) + loop.lines}
		}
		return nil
	}
	if !canLiftBlock(then) {
		return nil
	}
	body, ok := blockBody(then, indentation)
	if !ok {
		return nil
	}
	lines, ok := dedentLines(body.lines, body.step)
	if !ok {
		return nil
	}
	end, ok := rewriteEnd(statement, then)
	if !ok {
		return nil
	}
	return &sitefix.Edit{
		Start:               lineStart(text, start(statement)),
		End:                 end,
		RemovesTrailingJump: end > statement.End(),
		NewText:             guard + newlineOf(text) + dropFinalBreak(lines),
	}
}

// unwrapElseLoop: `if (a) update(); else for (...) ...` at the end of a loop becomes an early continue followed by
// the for.
func unwrapElseLoop(statement *ast.Node) *sitefix.Edit {
	ifStatement := statement.AsIfStatement()
	then, otherwise := ifStatement.ThenStatement, ifStatement.ElseStatement
	if otherwise == nil || !ast.IsIterationStatement(otherwise, false) || parent(statement).Kind != ast.KindBlock {
		return nil
	}
	if !ownsLines(statement) || !cleanHeader(statement) {
		return nil
	}
	text := sourceOf(statement).Text()
	if !elseGap.MatchString(slice(text, then.End(), start(otherwise))) {
		return nil
	}
	statementStart := start(statement)
	indentation := indentationAt(text, statementStart)
	loop, ok := liftLoop(otherwise, indentation)
	if !ok || strings.Contains(slice(text, statementStart, then.End()), "\n") {
		return nil
	}
	newline := newlineOf(text)
	branch := slice(text, statementStart, then.End())
	if !isJump(then) {
		exit, hasExit := tailExit(statement, nil)
		if then.Kind != ast.KindExpressionStatement || !hasExit || (exit != "continue" && exit != "return") {
			return nil
		}
		bodyIndentation := indentation + loop.step
		branch = jskit.TrimEnd(slice(text, statementStart, start(then))) + " {" + newline + bodyIndentation + text[start(then):then.End()] +
			newline + bodyIndentation + exit + ";" + newline + indentation + "}"
	}
	return &sitefix.Edit{Start: statementStart, End: statement.End(), NewText: branch + newline + loop.lines}
}

// mergeNestedIf: `if (a) { if (b) { ... } }` becomes `if (a && b) { ... }`.
func mergeNestedIf(statement *ast.Node) *sitefix.Edit {
	ifStatement := statement.AsIfStatement()
	then := ifStatement.ThenStatement
	if ifStatement.ElseStatement != nil || then.Kind != ast.KindBlock || len(tsx.Statements(then)) != 1 {
		return nil
	}
	inner := tsx.Statements(then)[0]
	if inner.Kind != ast.KindIfStatement || inner.AsIfStatement().ElseStatement != nil {
		return nil
	}
	if !ownsLines(statement) || !ownsLines(inner) || !cleanHeader(statement) {
		return nil
	}
	if !cleanHeader(inner) || hasMultilineLiteral(inner) {
		return nil
	}
	text := sourceOf(statement).Text()
	// Comments around the inner if would be lost.
	if !blank(slice(text, start(then)+1, start(inner))) || !blank(slice(text, inner.End(), then.End()-1)) {
		return nil
	}
	indentation := indentationAt(text, start(statement))
	innerIndentation := indentationAt(text, start(inner))
	step := ""
	if len(innerIndentation) >= len(indentation) {
		step = innerIndentation[len(indentation):]
	}
	if step == "" || !strings.HasPrefix(innerIndentation, indentation) {
		return nil
	}
	outerExpression := tsx.Unreparse(ifStatement.Expression)
	innerExpression := tsx.Unreparse(inner.AsIfStatement().Expression)
	outerCondition, ok := singleLine(logicalOperand(outerExpression), outerExpression)
	if !ok {
		return nil
	}
	innerCondition, ok := singleLine(logicalOperand(innerExpression), innerExpression)
	if !ok {
		return nil
	}
	condition := outerCondition + " && " + innerCondition
	editStart := lineStart(text, start(statement))
	innerThen := inner.AsIfStatement().ThenStatement
	header := indentation + "if (" + condition + ") "
	clauses := clauseCount(outerExpression) + clauseCount(innerExpression)
	if innerThen.Kind != ast.KindBlock {
		single := text[start(innerThen):innerThen.End()]
		if strings.Contains(single, "\n") || !readableCondition(header+single, clauses) {
			return nil
		}
		return &sitefix.Edit{Start: editStart, End: statement.End(), NewText: header + single}
	}
	if !readableCondition(header+"{", clauses) {
		return nil
	}
	body, ok := blockBody(innerThen, innerIndentation)
	if !ok {
		return nil
	}
	lines, ok := dedentLines(body.lines, step)
	if !ok {
		return nil
	}
	return &sitefix.Edit{Start: editStart, End: statement.End(), NewText: indentation + "if (" + condition + ") {" + newlineOf(text) + lines + indentation + "}"}
}

// elseLine is the start of the `} else {` line of an if whose branches are both blocks; false when it holds anything
// else.
func elseLine(statement *ast.Node) (int, bool) {
	ifStatement := statement.AsIfStatement()
	then, otherwise := ifStatement.ThenStatement, ifStatement.ElseStatement
	if otherwise == nil || then.Kind != ast.KindBlock || otherwise.Kind != ast.KindBlock {
		return 0, false
	}
	text := sourceOf(statement).Text()
	closeBrace := then.End() - 1
	if !blank(slice(text, lineStart(text, closeBrace), closeBrace)) {
		return 0, false
	}
	if !elseOnly.MatchString(slice(text, then.End(), start(otherwise))) {
		return 0, false
	}
	return lineStart(text, closeBrace), true
}

// unwrapElse: `if (a) { ...; return; } else { ...rest }` becomes `if (a) { ...; return; } ...rest`.
func unwrapElse(statement *ast.Node) *sitefix.Edit {
	editStart, ok := elseLine(statement)
	if !ok || parent(statement).Kind != ast.KindBlock || !ownsLines(statement) {
		return nil
	}
	ifStatement := statement.AsIfStatement()
	then, otherwise := ifStatement.ThenStatement, ifStatement.ElseStatement
	exit, hasExit := "", true
	if !endsWithJump(then) {
		exit, hasExit = tailExit(statement, then)
	}
	if !hasExit || hasMultilineLiteral(otherwise) {
		return nil
	}
	if !canLiftBlock(otherwise) {
		return nil
	}
	text := sourceOf(statement).Text()
	newline := newlineOf(text)
	indentation := indentationAt(text, start(statement))
	body, ok := blockBody(otherwise, indentation)
	if !ok {
		return nil
	}
	lines, ok := dedentLines(body.lines, body.step)
	if !ok {
		return nil
	}
	added := ""
	end := statement.End()
	if exit != "" {
		added = indentation + body.step + exit + ";" + newline
		if end, ok = rewriteEnd(statement, otherwise); !ok {
			return nil
		}
	}
	return &sitefix.Edit{
		Start:               editStart,
		End:                 end,
		RemovesTrailingJump: end > statement.End(),
		NewText:             added + indentation + "}" + newline + dropFinalBreak(lines),
	}
}

// invertWithElse: `if (a) { ...nested } else { ...other }` becomes `if (!a) { ...other; return; } ...nested` at the
// end of a function or loop body.
func (r *run) invertWithElse(statement *ast.Node) *sitefix.Edit {
	if _, ok := elseLine(statement); !ok || parent(statement).Kind != ast.KindBlock || !ownsLines(statement) {
		return nil
	}
	ifStatement := statement.AsIfStatement()
	then, otherwise := ifStatement.ThenStatement, ifStatement.ElseStatement
	exit, hasExit := tailExit(statement, otherwise)
	if !hasExit || exit == "" || !cleanHeader(statement) || hasMultilineLiteral(then) {
		return nil
	}
	if !canLiftBlock(then) {
		return nil
	}
	text := sourceOf(statement).Text()
	newline := newlineOf(text)
	indentation := indentationAt(text, start(statement))
	thenBody, thenOK := blockBody(then, indentation)
	otherBody, otherOK := blockBody(otherwise, indentation)
	if !thenOK {
		return nil
	}
	lines, ok := dedentLines(thenBody.lines, thenBody.step)
	if !ok || !otherOK {
		return nil
	}
	added := ""
	if !endsWithJump(otherwise) {
		added = indentation + otherBody.step + exit + ";" + newline
	}
	header, headerOK := r.negatedHeader(statement, indentation, "{")
	end, endOK := statement.End(), true
	if added != "" {
		end, endOK = rewriteEnd(statement, then)
	}
	if !headerOK || !endOK {
		return nil
	}
	return &sitefix.Edit{
		Start:               lineStart(text, start(statement)),
		End:                 end,
		RemovesTrailingJump: end > statement.End(),
		NewText:             header + newline + otherBody.lines + added + indentation + "}" + newline + dropFinalBreak(lines),
	}
}

func editLines(edit sitefix.Edit, text string) int {
	return max(strings.Count(slice(text, edit.Start, edit.End), "\n")+1, strings.Count(edit.NewText, "\n")+1)
}

// nestingEdits are the rewrites of each if between deepest and its function that lift deepest one level.
func (r *run) nestingEdits(deepest *ast.Node) []sitefix.Edit {
	var edits []sitefix.Edit
	add := func(edit *sitefix.Edit) {
		if edit != nil {
			edits = append(edits, *edit)
		}
	}
	for child, node := deepest, parent(deepest); node != nil && !functionWithBody(node); child, node = node, parent(node) {
		if node.Kind != ast.KindIfStatement {
			continue
		}
		ifStatement := node.AsIfStatement()
		if child == ifStatement.ThenStatement {
			add(mergeNestedIf(node))
			add(r.guardClause(node))
			add(r.invertWithElse(node))
		} else if child == ifStatement.ElseStatement {
			add(unwrapElse(node))
			add(unwrapElseLoop(node))
		}
	}
	return edits
}

// smallest is the rewrite that reads best and is the likeliest to fit an inline fix.
func smallest(edits []sitefix.Edit, text string) *sitefix.Edit {
	var best *sitefix.Edit
	for index := range edits {
		if best == nil || editLines(edits[index], text) < editLines(*best, text) {
			best = &edits[index]
		}
	}
	return best
}
