package typeorm

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type countRewrite struct {
	marker      string
	read        string
	replacement string
}

type testedIdentifier struct {
	identifier *ast.Node
	comparison *ast.Node
}

var (
	existenceMethodByRead = map[string]string{
		"findOne":   "exists",
		"findOneBy": "existsBy",
	}
	countMethodByMessage = []countRewrite{
		{marker: "Repository.count()", read: "find", replacement: "count"},
		{marker: "Repository.countBy()", read: "findBy", replacement: "countBy"},
		{marker: "Model.count()", read: "findAll", replacement: "count"},
	}
	booleanSkipPrefixRe = jsre.MustCompile(`^(?:found|exists|is|has|already)(?:[A-Z_]|$)|Exists$`, "")
	existingThingRe     = jsre.MustCompile(`^existing([A-Z])(.*)$`, "")
	selectProjectionRe  = jsre.MustCompile(`select: (\{ .+? \}) to avoid`, "")
)

func calledMethod(call *ast.Node) *ast.Node {
	if call == nil || !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil
	}
	return call.Expression().Name()
}

func skipParentheses(node *ast.Node) *ast.Node {
	current := node
	for current != nil {
		parent := tsx.Parent(current)
		if parent == nil || !ast.IsParenthesizedExpression(parent) {
			break
		}
		current = parent
	}
	return current
}

func isNegation(node *ast.Node) bool {
	return ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
}

func isNullishComparison(kind ast.Kind) bool {
	return kind == ast.KindExclamationEqualsToken || kind == ast.KindExclamationEqualsEqualsToken
}

func isLogicalToken(kind ast.Kind) bool {
	return kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken
}

func testedIdentifierOf(expression *ast.Node, allowBare bool) *testedIdentifier {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	var comparison *ast.Node
	switch {
	case isNegation(value):
		value = ast.SkipOuterExpressions(value.AsPrefixUnaryExpression().Operand, ast.OEKAll)
		if isNegation(value) {
			value = ast.SkipOuterExpressions(value.AsPrefixUnaryExpression().Operand, ast.OEKAll)
		}
	case ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) && value.Expression().Text() == "Boolean":
		if len(value.Arguments()) != 1 || fixkit.BindingConflict(value.Expression(), "Boolean", nil) {
			return nil
		}
		value = ast.SkipOuterExpressions(value.Arguments()[0], ast.OEKAll)
	case ast.IsBinaryExpression(value) && isNullishComparison(value.AsBinaryExpression().OperatorToken.Kind):
		comparison = value
		value = ast.SkipOuterExpressions(value.AsBinaryExpression().Left, ast.OEKAll)
	case !allowBare:
		return nil
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	return &testedIdentifier{identifier: value, comparison: comparison}
}

func nextGuardTest(declaration *ast.Node) *testedIdentifier {
	declList := tsx.Parent(declaration)
	if declList == nil {
		return nil
	}
	statement := tsx.Parent(declList)
	if statement == nil {
		return nil
	}
	block := tsx.Parent(statement)
	if !ast.IsIdentifier(declaration.Name()) || !ast.IsVariableStatement(statement) || block == nil || !ast.IsBlock(block) {
		return nil
	}
	stmts := tsx.Statements(block)
	idx := -1
	for i, s := range stmts {
		if s == statement {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(stmts) {
		return nil
	}
	guard := stmts[idx+1]
	var guardExpr *ast.Node
	allowBare := false
	if ast.IsIfStatement(guard) {
		guardExpr = guard.AsIfStatement().Expression
		allowBare = true
	} else if ast.IsReturnStatement(guard) {
		guardExpr = guard.AsReturnStatement().Expression
	}
	if guardExpr == nil {
		return nil
	}
	test := testedIdentifierOf(guardExpr, allowBare)
	if test == nil || test.identifier.Text() != declaration.Name().Text() {
		return nil
	}
	mentions := 0
	var count func(node *ast.Node)
	count = func(node *ast.Node) {
		if node == nil {
			return
		}
		if ast.IsIdentifier(node) && node.Text() == declaration.Name().Text() {
			mentions++
		}
		tsx.ForEachChild(node, count)
	}
	count(block)
	if mentions == 2 {
		return test
	}
	return nil
}

func usedOnlyAsCondition(awaited *ast.Node) bool {
	value := skipParentheses(awaited)
	for {
		parent := tsx.Parent(value)
		if parent == nil || !ast.IsBinaryExpression(parent) || !isLogicalToken(parent.AsBinaryExpression().OperatorToken.Kind) {
			break
		}
		value = skipParentheses(parent)
	}
	use := tsx.Parent(value)
	if use == nil {
		return false
	}
	if ast.IsVariableDeclaration(use) {
		return tsx.Unreparse(use.Initializer()) == value && nextGuardTest(use) != nil
	}
	return (isNegation(use)) ||
		(ast.IsIfStatement(use) && use.AsIfStatement().Expression == value) ||
		(ast.IsConditionalExpression(use) && use.AsConditionalExpression().Condition == value)
}

func awaitOf(call *ast.Node) *ast.Node {
	skipped := skipParentheses(call)
	awaited := tsx.Parent(skipped)
	if awaited != nil && ast.IsAwaitExpression(awaited) && awaited.AsAwaitExpression().Expression == skipped {
		return awaited
	}
	return nil
}

func booleanName(name string) string {
	if booleanSkipPrefixRe.Test(name) {
		return ""
	}
	if name == "existing" {
		return "alreadyExists"
	}
	if m := existingThingRe.Exec(name); m != nil {
		return strings.ToLower(m.Groups[1]) + m.Groups[2] + "AlreadyExists"
	}
	return name + "Exists"
}

func guardEdits(source *ast.SourceFile, declaration, declaredName *ast.Node, test *testedIdentifier) []sitefix.Edit {
	oldName := declaredName.Text()
	block := tsx.Parent(tsx.Parent(tsx.Parent(declaration)))
	candidate := booleanName(oldName)
	scope := fixkit.Ancestor(block, ast.IsFunctionLike)
	if scope == nil {
		scope = block
	}
	renamedTo := ""
	if candidate != "" && !fixkit.MentionsIdentifier(scope, candidate) {
		renamedTo = candidate
	}
	name := oldName
	if renamedTo != "" {
		name = renamedTo
	}
	var edits []sitefix.Edit
	if renamedTo != "" {
		edits = append(edits, fixkit.ReplaceNode(source, declaredName, name))
	}
	if test.comparison != nil {
		edits = append(edits, fixkit.ReplaceNode(source, test.comparison, "!!"+name))
	} else if renamedTo != "" {
		edits = append(edits, fixkit.ReplaceNode(source, test.identifier, name))
	}
	return edits
}

func isWhereOnlyOptions(call *ast.Node) bool {
	args := call.Arguments()
	if len(args) == 0 {
		return true
	}
	if len(args) != 1 || !ast.IsObjectLiteralExpression(args[0]) {
		return false
	}
	for _, prop := range args[0].AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(prop) && !ast.IsShorthandPropertyAssignment(prop) {
			return false
		}
		name := prop.Name()
		if name == nil || ast.IsComputedPropertyName(name) || name.Text() != "where" {
			return false
		}
	}
	return true
}

func existenceFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	method := calledMethod(call)
	if call == nil || method == nil {
		return nil
	}
	replacement, ok := existenceMethodByRead[method.Text()]
	message := findingString(input.Finding, "message")
	if !ok || !strings.Contains(message, "Repository."+replacement+"()") {
		return nil
	}
	if len(call.Arguments()) != 1 {
		return nil
	}
	awaited := awaitOf(call)
	if awaited == nil || awaited.AsAwaitExpression().Expression != call || !usedOnlyAsCondition(awaited) {
		return nil
	}
	edits := []sitefix.Edit{fixkit.ReplaceNode(source, method, replacement)}
	declaration := tsx.Parent(skipParentheses(awaited))
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		if tsx.DeclaredType(declaration) != nil || !ast.IsIdentifier(declaration.Name()) {
			return nil
		}
		test := nextGuardTest(declaration)
		if test == nil {
			return nil
		}
		if test.comparison != nil {
			bin := test.comparison.AsBinaryExpression()
			if bin.OperatorToken.Kind != ast.KindExclamationEqualsToken || bin.Right.Kind != ast.KindNullKeyword {
				return nil
			}
		}
		edits = append(edits, guardEdits(source, declaration, declaration.Name(), test)...)
	}
	return &sitefix.Result{
		Edits:          edits,
		RequiresReview: true,
		Note:           "Confirm that entity-load hooks and subscribers are unnecessary for this check, and that test doubles of this repository implement the existence method.",
	}
}

func projectionFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := source.Text()
	call := fixkit.CalleeCall(input.Node)
	method := calledMethod(call)
	m := selectProjectionRe.Exec(findingString(input.Finding, "message"))
	if call == nil || method == nil || method.Text() != "find" || m == nil || !isWhereOnlyOptions(call) {
		return nil
	}
	selectProp := "select: " + m.Groups[1]
	args := call.Arguments()
	if len(args) == 0 {
		at := call.Expression().End()
		if argList := call.ArgumentList(); argList != nil {
			at = argList.Pos()
		}
		return &sitefix.Result{
			Edits: []sitefix.Edit{{Start: at, End: at, NewText: "{ " + selectProp + " }"}},
		}
	}
	options := args[0]
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	props := options.AsObjectLiteralExpression().Properties
	if len(props.Nodes) == 0 {
		return &sitefix.Result{
			Edits: []sitefix.Edit{{Start: fixkit.Start(source, options), End: options.End(), NewText: "{ " + selectProp + " }"}},
		}
	}
	lastProperty := props.Nodes[len(props.Nodes)-1]
	optStart := fixkit.Start(source, options)
	lastStart := fixkit.Start(source, lastProperty)
	startsOwnLine := fixkit.SpansLines(text, optStart, lastStart)
	if !startsOwnLine {
		return &sitefix.Result{
			Edits: []sitefix.Edit{{Start: lastProperty.End(), End: lastProperty.End(), NewText: ", " + selectProp}},
		}
	}
	indentation := fixkit.IndentationAt(text, lastStart)
	trailingComma := props.HasTrailingComma()
	insertAt := props.End()
	suffix := ""
	if trailingComma {
		suffix = ","
	}
	addition := "\n" + indentation + selectProp + suffix
	if !trailingComma {
		addition = "," + addition
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: insertAt, End: insertAt, NewText: addition}},
	}
}

func countFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := source.Text()
	access := tsx.Parent(input.Node)
	if access == nil || !ast.IsPropertyAccessExpression(access) || access.Name() != input.Node || access.QuestionDotToken() != nil {
		return nil
	}
	message := findingString(input.Finding, "message")
	var counting *countRewrite
	for i := range countMethodByMessage {
		if strings.Contains(message, "`"+countMethodByMessage[i].marker+"`") {
			counting = &countMethodByMessage[i]
			break
		}
	}
	wrapped := access.Expression()
	if counting == nil || !ast.IsParenthesizedExpression(wrapped) {
		return nil
	}
	awaited := tsx.Unreparse(wrapped.Expression())
	if !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := awaited.Expression()
	if !ast.IsCallExpression(call) {
		return nil
	}
	method := calledMethod(call)
	if method == nil || method.Text() != counting.read || (counting.read != "findBy" && !isWhereOnlyOptions(call)) {
		return nil
	}
	countCall := text[fixkit.Start(source, call):fixkit.Start(source, method)] + counting.replacement + text[method.End():call.End()]
	accessParent := tsx.Parent(access)
	needsNoParens := accessParent != nil && (ast.IsVariableDeclaration(accessParent) || ast.IsReturnStatement(accessParent))
	awaitedCount := "await " + countCall
	if !needsNoParens {
		awaitedCount = "(" + awaitedCount + ")"
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: fixkit.Start(source, access), End: access.End(), NewText: awaitedCount}},
	}
}
