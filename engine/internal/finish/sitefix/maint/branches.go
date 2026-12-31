package maint

import (
	"math"
	"sort"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	branchRuleID = "high-branch-complexity"
	// The checker reports functions at this complexity or above.
	branchLimit = 15
	// A helper holding a single decision adds a name without making the function easier to follow.
	minExtractedDecisions = 2
	minClearReduction     = 3
	// Larger edits stop reading as an inline fix.
	maxEditLines = 10
)

// inlineJsonDecode is `typeof x === 'string' ? JSON.parse(x) : x`; the backreferences are checked by hand.
var inlineJsonDecode = regexp.MustCompile(`^typeof` + jsSpaceClass + `+([a-zA-Z_$][\w$]*)` + jsSpaceClass + `*===` + jsSpaceClass +
	`*(['"])string(['"])` + jsSpaceClass + `*\?` + jsSpaceClass + `*JSON\.parse\(` + jsSpaceClass + `*([a-zA-Z_$][\w$]*)` +
	jsSpaceClass + `*\)` + jsSpaceClass + `*:` + jsSpaceClass + `*([a-zA-Z_$][\w$]*)$`)

// inlineJsonDecodeName is the decoded name when the text is an inline JSON decode.
func inlineJsonDecodeName(expressionText string) (string, bool) {
	match := inlineJsonDecode.FindStringSubmatch(expressionText)
	if match == nil || match[2] != match[3] || match[4] != match[1] || match[5] != match[1] {
		return "", false
	}
	return match[1], true
}

func jsonDecodeSites(block *ast.Node, helper string) (*ast.Node, []sitefix.Edit) {
	initialized := map[string]bool{}
	var edits []sitefix.Edit
	var firstStatement *ast.Node
	for _, statement := range tsx.Statements(block) {
		if statement.Kind != ast.KindVariableStatement || statement.AsVariableStatement().DeclarationList.LoadFlags()&ast.NodeFlagsConst == 0 {
			continue
		}
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) != 1 {
			continue
		}
		declaration := declarations[0]
		expression := tsx.Unreparse(declaration.Initializer())
		if !ast.IsIdentifier(declaration.Name()) || expression == nil {
			continue
		}
		if name, ok := repeatedDecode(statement, declaration, expression); ok && initialized[name] {
			if firstStatement == nil {
				firstStatement = statement
			}
			edits = append(edits, sitefix.Edit{Start: start(expression), End: expression.End(), NewText: helper + "(" + name + ")"})
		}
		initialized[declaration.Name().Text()] = true
	}
	return firstStatement, edits
}

// repeatedDecode is the name an `unknown` constant decodes inline, when its statement can be rewritten.
func repeatedDecode(statement, declaration, expression *ast.Node) (string, bool) {
	declaredType := tsx.DeclaredType(declaration)
	eligible := expression.Kind == ast.KindConditionalExpression && declaredType != nil &&
		declaredType.Kind == ast.KindUnknownKeyword && ownsLines(statement) && !hasComments(statement)
	if !eligible {
		return "", false
	}
	return inlineJsonDecodeName(text(expression))
}

// usesCustomJson: a project-specific JSON binding may accept narrower types than the standard parser.
func usesCustomJson(node *ast.Node) bool {
	if ast.IsIdentifier(node) && node.Text() == "JSON" {
		if owner := parent(node); owner != nil && owner.Name() == node {
			return true
		}
	}
	found := false
	tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		found = usesCustomJson(child)
		return found
	})
	return found
}

func (r *run) repeatedJsonDecode(fn *ast.Node, file *sitefix.File) *sitefix.Result {
	const helper = "parseJsonIfString"
	source := file.Source
	if !typeScriptFile.MatchString(source.FileName()) || nameUsed(fn, helper) || nameUsed(fn.Body(), "eval") {
		return nil
	}
	for _, block := range ownNodes(fn.Body()) {
		if block.Kind != ast.KindBlock {
			continue
		}
		firstStatement, edits := jsonDecodeSites(block, helper)
		if firstStatement == nil || len(edits) < minClearReduction {
			continue
		}
		if usesCustomJson(source.AsNode()) {
			return nil
		}
		statementStart := start(firstStatement)
		text := source.Text()
		hasLeadingComment := false
		for range scanner.GetLeadingCommentRanges(nil, text, firstStatement.Pos()) {
			hasLeadingComment = true
			break
		}
		if hasLeadingComment {
			continue
		}
		indent := indentationAt(text, statementStart)
		newline := newlineOf(text)
		declaration := "const " + helper + " = (value: unknown): unknown =>" + newline + indent + "  typeof value === 'string' ? JSON.parse(value) : value;"
		result := append([]sitefix.Edit{{Start: statementStart, End: statementStart, NewText: declaration + newline + indent}}, edits...)
		if fitsHunks(source, result) {
			return &sitefix.Result{
				Edits: result,
				Note:  "Shares repeated JSON decoding within the block. Each value is parsed at its original site.",
			}
		}
	}
	return nil
}

// ownNodes are the nodes of the function body that count toward its complexity.
func ownNodes(body *ast.Node) []*ast.Node {
	var nodes []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		nodes = append(nodes, node)
		forEachChild(node, func(child *ast.Node) {
			if !ast.IsFunctionLike(child) && !ast.IsClassLike(child) {
				visit(child)
			}
		})
	}
	visit(body)
	return nodes
}

func singleJump(statement *ast.Node) bool {
	if statement.Kind == ast.KindBlock {
		statements := tsx.Statements(statement)
		return len(statements) == 1 && singleJump(statements[0])
	}
	return isJump(statement)
}

// orOperand is an operand of `||`; an `&&` operand is grouped explicitly.
func orOperand(expression *ast.Node) string {
	if ast.IsBinaryExpression(expression) {
		switch expression.AsBinaryExpression().OperatorToken.Kind {
		case ast.KindBarBarToken:
			return text(expression)
		case ast.KindAmpersandAmpersandToken:
			return "(" + text(expression) + ")"
		}
	}
	return logicalOperand(expression)
}

func ifCondition(statement *ast.Node) *ast.Node {
	return tsx.Unreparse(statement.AsIfStatement().Expression)
}

func mergedRun(run []*ast.Node) *countedEdit {
	operands := make([]string, 0, len(run))
	for _, statement := range run {
		operand, ok := singleLine(orOperand(ifCondition(statement)), ifCondition(statement))
		if !ok {
			return nil
		}
		operands = append(operands, operand)
	}
	first := run[0]
	rewritten := "if (" + joinStrings(operands, " || ") + ") " + text(first.AsIfStatement().ThenStatement)
	clauses := 0
	for _, statement := range run {
		clauses += clauseCount(ifCondition(statement))
	}
	line := indentationAt(sourceOf(first).Text(), start(first)) + rewritten
	if !readableCondition(line, clauses) {
		return nil
	}
	return &countedEdit{Edit: sitefix.Edit{Start: start(first), End: run[len(run)-1].End(), NewText: rewritten}, removed: len(run) - 1}
}

func joinStrings(parts []string, separator string) string {
	joined := ""
	for index, part := range parts {
		if index > 0 {
			joined += separator
		}
		joined += part
	}
	return joined
}

func eligibleExit(statement *ast.Node) bool {
	return statement.Kind == ast.KindIfStatement && statement.AsIfStatement().ElseStatement == nil &&
		singleJump(statement.AsIfStatement().ThenStatement) && ownsLines(statement) && !hasComments(statement)
}

// sameExitRunEnd is the index after the run of adjacent ifs that start at index and leave the block the same way.
func sameExitRunEnd(statements []*ast.Node, index int) int {
	first := statements[index]
	end := index + 1
	if !eligibleExit(first) {
		return end
	}
	exit := text(first.AsIfStatement().ThenStatement)
	source := sourceOf(first)
	for end < len(statements) {
		next := statements[end]
		if !eligibleExit(next) || text(next.AsIfStatement().ThenStatement) != exit ||
			jskit.Trim(slice(source.Text(), statements[end-1].End(), start(next))) != "" {
			break
		}
		end++
	}
	return end
}

func ifStatements(statements []*ast.Node) []*ast.Node {
	var found []*ast.Node
	for _, statement := range statements {
		if statement.Kind == ast.KindIfStatement {
			found = append(found, statement)
		}
	}
	return found
}

// sameExitRuns: `if (a) return x;  if (b) return x;` becomes `if (a || b) return x;`.
func sameExitRuns(block *ast.Node) []countedEdit {
	var edits []countedEdit
	statements := tsx.Statements(block)
	for index := 0; index < len(statements); {
		// Every if adds at least one clause, so a longer run never makes one readable condition.
		end := min(sameExitRunEnd(statements, index), index+maxConditionClauses)
		// A run too long for one readable condition merges its longest readable prefix; the rest starts a new run.
		for ; end-index > 1; end-- {
			if edit := mergedRun(ifStatements(statements[index:end])); edit != nil {
				edits = append(edits, *edit)
				break
			}
		}
		index = max(end, index+1)
	}
	return edits
}

// booleanConditional: the operators use JavaScript truthiness even when the global Boolean is shadowed.
func booleanConditional(expression *ast.Node) *countedEdit {
	conditional := expression.AsConditionalExpression()
	condition, whenTrue, whenFalse := conditional.Condition, conditional.WhenTrue, conditional.WhenFalse
	if booleanLiteral(whenTrue) == -1 || booleanLiteral(whenFalse) == -1 || whenTrue.Kind == whenFalse.Kind {
		return nil
	}
	if hasComments(expression) {
		return nil
	}
	conditionText := text(condition)
	tight := ast.IsIdentifier(condition) || condition.Kind == ast.KindPropertyAccessExpression || condition.Kind == ast.KindCallExpression
	operator := "!"
	if whenTrue.Kind == ast.KindTrueKeyword {
		operator = "!!"
	}
	replacement := operator + conditionText
	if !tight {
		replacement = operator + "(" + conditionText + ")"
	}
	return &countedEdit{Edit: sitefix.Edit{Start: start(expression), End: expression.End(), NewText: replacement}, removed: 1}
}

func localConstBefore(statement *ast.Node, name string) bool {
	siblings, ok := statementsOf(parent(statement))
	if !ok {
		return false
	}
	// siblings.slice(0, -1) when the statement is not among them.
	index := indexOfNode(siblings, statement)
	if index < 0 {
		index = max(len(siblings)-1, 0)
	}
	for _, node := range siblings[:index] {
		if node.Kind != ast.KindVariableStatement {
			continue
		}
		list := node.AsVariableStatement().DeclarationList
		if list.LoadFlags()&ast.NodeFlagsConst == 0 {
			continue
		}
		for _, item := range list.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(item.Name()) && item.Name().Text() == name {
				return true
			}
		}
	}
	return false
}

func simpleTarget(expression *ast.Node, statement *ast.Node) bool {
	if ast.IsIdentifier(expression) {
		// A with-object can resolve the name differently on the subsequent write.
		return tsx.FindAncestor(statement, func(node *ast.Node) bool { return node.Kind == ast.KindWithStatement }) == nil
	}
	if expression.Kind != ast.KindPropertyAccessExpression || expression.AsPropertyAccessExpression().QuestionDotToken != nil {
		return false
	}
	receiver := tsx.Unreparse(expression.Expression())
	return receiver.Kind == ast.KindThisKeyword || (ast.IsIdentifier(receiver) && localConstBefore(statement, receiver.Text()))
}

// strictNullishCheck reports whether expr is `target === null`, `null === target`,
// `target === undefined`, or `undefined === target`, returning the literal kind matched.
func strictNullishCheck(expr *ast.Node, target string) (ast.Kind, bool) {
	if !ast.IsBinaryExpression(expr) {
		return ast.KindUnknown, false
	}
	binary := expr.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return ast.KindUnknown, false
	}
	left, right := withoutParentheses(binary.Left), withoutParentheses(binary.Right)
	if text(left) == target {
		if right.Kind == ast.KindNullKeyword {
			return ast.KindNullKeyword, true
		}
		if isUndefinedLiteral(right) {
			return ast.KindUndefinedKeyword, true
		}
	}
	if text(right) == target {
		if left.Kind == ast.KindNullKeyword {
			return ast.KindNullKeyword, true
		}
		if isUndefinedLiteral(left) {
			return ast.KindUndefinedKeyword, true
		}
	}
	return ast.KindUnknown, false
}

// logicalAssignmentMatch returns the compound assignment operator and branch count removed when
// condition tests target equivalently (`||=`, `&&=`, or `??=`).
func logicalAssignmentMatch(condition *ast.Node, target string) (string, int) {
	bare := withoutParentheses(condition)
	// if (!x) x = value;  =>  x ||= value;
	if bare.Kind == ast.KindPrefixUnaryExpression &&
		bare.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
		text(bare.AsPrefixUnaryExpression().Operand) == target {
		return "||=", 1
	}
	// if (x) x = value;  =>  x &&= value;
	if text(bare) == target {
		return "&&=", 1
	}
	if !ast.IsBinaryExpression(bare) {
		return "", 0
	}
	binary := bare.AsBinaryExpression()
	op := binary.OperatorToken.Kind
	// if (x == null) x = value; or if (null == x) x = value;  =>  x ??= value;
	if op == ast.KindEqualsEqualsToken {
		left, right := withoutParentheses(binary.Left), withoutParentheses(binary.Right)
		if (text(left) == target && right.Kind == ast.KindNullKeyword) ||
			(left.Kind == ast.KindNullKeyword && text(right) == target) {
			return "??=", 1
		}
	}
	// if (x === null || x === undefined) x = value; (or reversed)  =>  x ??= value;
	if op == ast.KindBarBarToken {
		leftKind, leftOK := strictNullishCheck(withoutParentheses(binary.Left), target)
		rightKind, rightOK := strictNullishCheck(withoutParentheses(binary.Right), target)
		if leftOK && rightOK && leftKind != rightKind {
			return "??=", 2
		}
	}
	return "", 0
}

// logicalAssignment: `if (!x) x = value;` -> `x ||= value;`, `if (x) x = value;` -> `x &&= value;`,
// `if (x == null) x = value;` / `if (x === null || x === undefined) x = value;` -> `x ??= value;`.
func logicalAssignment(statement *ast.Node) *countedEdit {
	ifStatement := statement.AsIfStatement()
	if ifStatement.ElseStatement != nil || !ownsLines(statement) || hasComments(statement) || !cleanHeader(statement) {
		return nil
	}
	body := ifStatement.ThenStatement
	if body.Kind == ast.KindBlock {
		statements := tsx.Statements(body)
		if len(statements) != 1 {
			return nil
		}
		body = statements[0]
	}
	if body.Kind != ast.KindExpressionStatement {
		return nil
	}
	assignment := tsx.Unreparse(body.Expression())
	if !ast.IsBinaryExpression(assignment) {
		return nil
	}
	binary := assignment.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken || !simpleTarget(binary.Left, statement) {
		return nil
	}
	target := text(binary.Left)
	operator, removed := logicalAssignmentMatch(ifCondition(statement), target)
	if operator == "" {
		return nil
	}
	return &countedEdit{
		Edit:    sitefix.Edit{Start: start(statement), End: statement.End(), NewText: target + " " + operator + " " + text(binary.Right) + ";"},
		removed: removed,
	}
}

// valueOf is the value a statement returns or assigns to a name.
func valueOf(node *ast.Node) *ast.Node {
	if node.Kind == ast.KindReturnStatement {
		return tsx.Unreparse(node.Expression())
	}
	if node.Kind == ast.KindExpressionStatement {
		expression := tsx.Unreparse(node.Expression())
		if ast.IsBinaryExpression(expression) && ast.IsIdentifier(expression.AsBinaryExpression().Left) &&
			ast.IsAssignmentOperator(expression.AsBinaryExpression().OperatorToken.Kind) {
			return expression.AsBinaryExpression().Right
		}
	}
	return nil
}

type literalCase struct {
	branch        *ast.Node
	literal       string
	elseStatement *ast.Node
}

type literalChainResult struct {
	cases []literalCase
	name  string
	named bool
	last  *ast.Node
}

func literalChain(statement *ast.Node) *literalChainResult {
	var cases []literalCase
	literals := map[string]bool{}
	current := statement
	name, named := "", false
	for current.Kind == ast.KindIfStatement {
		ifStatement := current.AsIfStatement()
		condition := tsx.Unreparse(ifStatement.Expression)
		if !ast.IsBinaryExpression(condition) {
			return nil
		}
		binary := condition.AsBinaryExpression()
		if binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || !ast.IsIdentifier(binary.Left) ||
			binary.Right.Kind != ast.KindStringLiteral || ifStatement.ThenStatement.Kind != ast.KindBlock || ifStatement.ElseStatement == nil {
			return nil
		}
		if !named {
			name, named = binary.Left.Text(), true
		}
		if binary.Left.Text() != name || literals[binary.Right.Text()] {
			return nil
		}
		literals[binary.Right.Text()] = true
		cases = append(cases, literalCase{branch: current, literal: binary.Right.Text(), elseStatement: ifStatement.ElseStatement})
		current = ifStatement.ElseStatement
	}
	return &literalChainResult{cases: cases, name: name, named: named, last: current}
}

// repeatsFallback: a case only repeats what the fallback block does for its own literal.
func repeatsFallback(item literalCase, fallback *ast.Node, name string) bool {
	body := item.branch.AsIfStatement().ThenStatement
	if body.Kind != ast.KindBlock {
		return false
	}
	var value *ast.Node
	if statements := tsx.Statements(body); len(statements) > 0 {
		value = valueOf(statements[0])
	}
	if value == nil || value.Kind != ast.KindStringLiteral || value.Text() != item.literal {
		return false
	}
	source := sourceOf(body)
	sourceText := source.Text()
	bodyStart := start(body)
	normalized := slice(sourceText, bodyStart, start(value)) + name + slice(sourceText, value.End(), body.End())
	if normalized != text(fallback) {
		return false
	}
	removed := slice(sourceText, start(item.branch), start(item.elseStatement))
	return !commentMarker.MatchString(removed)
}

// redundantLiteralCases drops literal cases that already take the default action.
func redundantLiteralCases(statement *ast.Node) *countedEdit {
	ifStatement := statement.AsIfStatement()
	if parent(statement).Kind != ast.KindBlock || ifStatement.ElseStatement == nil || ifStatement.ElseStatement.Kind != ast.KindIfStatement {
		return nil
	}
	chain := literalChain(statement)
	if chain == nil {
		return nil
	}
	current := chain.last
	if current.Kind != ast.KindBlock || len(tsx.Statements(current)) == 0 {
		return nil
	}
	// Globals may be accessors. A local const is stable even if evaluating a destination has effects.
	if !chain.named || !localConstBefore(statement, chain.name) {
		return nil
	}
	statements := tsx.Statements(current)
	fallbackValue := valueOf(statements[0])
	if fallbackValue == nil || !ast.IsIdentifier(fallbackValue) || fallbackValue.Text() != chain.name {
		return nil
	}
	for _, node := range statements[1:] {
		if nameUsed(node, chain.name) {
			return nil
		}
	}
	count := 0
	for _, item := range chain.cases[:len(chain.cases)-1] {
		if !repeatsFallback(item, current, chain.name) {
			break
		}
		count++
	}
	if count == 0 {
		return nil
	}
	return &countedEdit{Edit: sitefix.Edit{Start: start(statement), End: start(chain.cases[count].branch), NewText: ""}, removed: count}
}

var multilineOrComment = regexp.MustCompile(`[\r\n]|//|/\*`)

// sharedConditionalResult: `a ? 'ready' : (b ? 'ready' : 'pending')` tests b only when a is falsy.
func sharedConditionalResult(node *ast.Node) *countedEdit {
	conditional := node.AsConditionalExpression()
	if conditional.WhenTrue.Kind != ast.KindStringLiteral {
		return nil
	}
	fallback := withoutParentheses(conditional.WhenFalse)
	if fallback.Kind != ast.KindConditionalExpression {
		return nil
	}
	inner := fallback.AsConditionalExpression()
	if inner.WhenTrue.Kind != ast.KindStringLiteral || conditional.WhenTrue.Text() != inner.WhenTrue.Text() ||
		inner.WhenFalse.Kind != ast.KindStringLiteral || multilineOrComment.MatchString(text(node)) {
		return nil
	}
	condition := orOperand(conditional.Condition) + " || " + orOperand(inner.Condition)
	replacement := condition + " ? " + text(conditional.WhenTrue) + " : " + text(inner.WhenFalse)
	if !readableCondition(replacement, clauseCount(conditional.Condition)+clauseCount(inner.Condition)) {
		return nil
	}
	return &countedEdit{Edit: sitefix.Edit{Start: start(node), End: node.End(), NewText: replacement}, removed: 1}
}

func rewrites(fn *ast.Node) []countedEdit {
	var edits []countedEdit
	for _, node := range ownNodes(fn.Body()) {
		if node.Kind == ast.KindBlock {
			edits = append(edits, sameExitRuns(node)...)
			edits = append(edits, booleanGuardReturns(node, fn)...)
		}
		if node.Kind == ast.KindIfStatement {
			if merged := mergeNestedIf(node); merged != nil {
				edits = append(edits, countedEdit{Edit: *merged, removed: 1})
			}
			if assigned := logicalAssignment(node); assigned != nil {
				edits = append(edits, *assigned)
			}
			if redundant := redundantLiteralCases(node); redundant != nil {
				edits = append(edits, *redundant)
			}
		}
		if node.Kind == ast.KindConditionalExpression {
			converted := booleanConditional(node)
			if converted == nil {
				converted = sharedConditionalResult(node)
			}
			if converted != nil {
				edits = append(edits, *converted)
			}
		}
	}
	return edits
}

// disjoint keeps the earliest of overlapping edits.
func disjoint(edits []countedEdit, text string) []countedEdit {
	sorted := append([]countedEdit(nil), edits...)
	sort.SliceStable(sorted, func(left, right int) bool {
		if sorted[left].Start != sorted[right].Start {
			return sorted[left].Start < sorted[right].Start
		}
		return sorted[left].End > sorted[right].End
	})
	var kept []countedEdit
	for _, edit := range sorted {
		if editLines(edit.Edit, text) > maxEditLines {
			continue
		}
		if len(kept) > 0 && edit.Start < kept[len(kept)-1].End {
			continue
		}
		kept = append(kept, edit)
	}
	return kept
}

func plainEdits(edits []countedEdit) []sitefix.Edit {
	plain := make([]sitefix.Edit, len(edits))
	for index, edit := range edits {
		plain[index] = edit.Edit
	}
	return plain
}

type blockExtraction struct {
	name      string
	edits     []sitefix.Edit
	decisions int
}

// blockExtraction is the busiest statement that moves into a named function within site-fix's hunk limit.
func (r *run) blockExtraction(fn *ast.Node, file *sitefix.File, edits []sitefix.Edit, simplified float64) *blockExtraction {
	type candidate struct {
		statement *ast.Node
		decisions int
	}
	var candidates []candidate
	for _, statement := range ownStatements(fn) {
		if !fitsHelperDeclaration(statement) {
			continue
		}
		// Decisions are tried in descending order. If a candidate would not lower the
		// score enough, no later candidate can qualify either.
		decisions := decisionCount(statement)
		if decisions >= minExtractedDecisions && (decisions >= minClearReduction || simplified-float64(decisions) < branchLimit) {
			candidates = append(candidates, candidate{statement, decisions})
		}
	}
	sort.SliceStable(candidates, func(left, right int) bool { return candidates[left].decisions > candidates[right].decisions })
	for _, item := range candidates {
		extraction := r.extractionEdit(item.statement, fn, file)
		if extraction != nil && fitsHunks(file.Source, append(append([]sitefix.Edit(nil), edits...), extraction.edits...)) {
			return &blockExtraction{name: extraction.name, edits: extraction.edits, decisions: item.decisions}
		}
	}
	return nil
}

var branchComplexityMessage = regexp.MustCompile(`branch complexity of (\d+)`)

func formatNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

func (r *run) branchComplexity(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	fn := flaggedFunction(input.Node)
	if fn == nil || !hasBlockBody(fn) {
		return nil
	}
	file := input.File
	complexity := math.NaN()
	if match := branchComplexityMessage.FindStringSubmatch(input.Finding.Str("message")); match != nil {
		complexity, _ = strconv.ParseFloat(match[1], 64)
	}
	finite := !math.IsNaN(complexity) && !math.IsInf(complexity, 0)
	edits := disjoint(rewrites(fn), file.Source.Text())
	removed := 0
	for _, edit := range edits {
		removed += edit.removed
	}
	simplified := complexity - float64(removed)
	plain := plainEdits(edits)
	var extraction *blockExtraction
	if finite && simplified >= branchLimit {
		extraction = r.blockExtraction(fn, file, plain, simplified)
		if extraction != nil {
			expected := simplified - float64(extraction.decisions)
			// A function that stays over the limit is worth it only when it moves a clear share of decisions, and the
			// checker itself must agree with the count.
			target := 0.0
			if expected >= branchLimit {
				target = expected
			}
			if float64(r.measuredEdits(file, fn, branchRuleID, append(append([]sitefix.Edit(nil), plain...), extraction.edits...)).after) != target {
				extraction = nil
			}
		}
	}
	all := append([]sitefix.Edit(nil), plain...)
	if extraction != nil {
		all = append(all, extraction.edits...)
	}
	if len(all) == 0 {
		decode := r.repeatedJsonDecode(fn, file)
		if decode == nil {
			return nil
		}
		decode.OmitWhyComment = r.measuredEdits(file, fn, branchRuleID, decode.Edits).after > 0
		return decode
	}
	after := simplified
	if extraction != nil {
		after -= float64(extraction.decisions)
	}
	// The checker discounts early guards when deciding whether the raw score still warrants a finding.
	// A retained extraction already passed the same measurement with this exact edit list.
	findingRemains := after >= branchLimit && (extraction != nil || r.measuredEdits(file, fn, branchRuleID, all).after > 0)
	note := ""
	if finite {
		note = "Lowers the branch complexity from " + formatNumber(complexity) + " to " + formatNumber(after) + "."
		if extraction != nil {
			note += " Moves a self-contained block into " + extraction.name + ", called in its place."
		}
		if findingRemains {
			note += " Extract the remaining decisions into named functions by hand."
		}
	}
	return &sitefix.Result{Edits: all, Note: note, OmitWhyComment: findingRemains, RequiresReview: extraction != nil}
}
