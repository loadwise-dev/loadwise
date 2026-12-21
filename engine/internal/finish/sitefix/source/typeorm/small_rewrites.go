package typeorm

import (
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	commentTokenRe = jsre.MustCompile(`/[/*]`, "")

	existsWhenCountOnLeft = map[ast.Kind]string{
		ast.KindGreaterThanToken:             "0",
		ast.KindGreaterThanEqualsToken:       "1",
		ast.KindExclamationEqualsEqualsToken: "0",
		ast.KindExclamationEqualsToken:       "0",
	}
	missingWhenCountOnLeft = map[ast.Kind]string{
		ast.KindLessThanEqualsToken:     "0",
		ast.KindLessThanToken:           "1",
		ast.KindEqualsEqualsEqualsToken: "0",
		ast.KindEqualsEqualsToken:       "0",
	}
	existsWhenCountOnRight = map[ast.Kind]string{
		ast.KindLessThanToken:                "0",
		ast.KindLessThanEqualsToken:          "1",
		ast.KindExclamationEqualsEqualsToken: "0",
		ast.KindExclamationEqualsToken:       "0",
	}
	missingWhenCountOnRight = map[ast.Kind]string{
		ast.KindGreaterThanEqualsToken:  "0",
		ast.KindGreaterThanToken:        "1",
		ast.KindEqualsEqualsEqualsToken: "0",
		ast.KindEqualsEqualsToken:       "0",
	}
	delimitedParents = map[ast.Kind]bool{
		ast.KindIfStatement:             true,
		ast.KindReturnStatement:         true,
		ast.KindVariableDeclaration:     true,
		ast.KindParenthesizedExpression: true,
		ast.KindArrowFunction:           true,
		ast.KindExpressionStatement:     true,
		ast.KindCallExpression:          true,
		ast.KindArrayLiteralExpression:  true,
		ast.KindPropertyAssignment:      true,
	}
	countMethodReplacements = map[string]string{
		"findAndCount":    "find",
		"findAndCountBy":  "findBy",
		"getManyAndCount": "getMany",
	}
)

// --- json-roundtrip-clone ---

func isJsonCall(node *ast.Node, methodName string) bool {
	if node == nil || !ast.IsCallExpression(node) || ast.IsOptionalChain(node) {
		return false
	}
	callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	member, ok := coresyntaxast.StaticMemberName(callee)
	return ok && member == methodName &&
		(ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee)) &&
		ast.IsIdentifier(callee.Expression()) &&
		callee.Expression().Text() == "JSON"
}

func bindingHasName(binding *ast.Node, name string) bool {
	if binding == nil {
		return false
	}
	if ast.IsIdentifier(binding) {
		return binding.Text() == name
	}
	if ast.IsObjectBindingPattern(binding) || ast.IsArrayBindingPattern(binding) {
		for _, element := range binding.AsBindingPattern().Elements.Nodes {
			if ast.IsBindingElement(element) && bindingHasName(element.Name(), name) {
				return true
			}
		}
	}
	return false
}

func clauseHasBinding(clause *ast.Node, name string) bool {
	ic := clause.AsImportClause()
	if ic.Name() != nil && ic.Name().Text() == name {
		return true
	}
	if ic.NamedBindings == nil {
		return false
	}
	if ast.IsNamedImports(ic.NamedBindings) {
		for _, elem := range ic.NamedBindings.AsNamedImports().Elements.Nodes {
			if elem.Name().Text() == name {
				return true
			}
		}
	}
	return ast.IsNamespaceImport(ic.NamedBindings) && ic.NamedBindings.Name().Text() == name
}

func declaresName(statement *ast.Node, name string) bool {
	if ast.IsVariableStatement(statement) {
		for _, decl := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if bindingHasName(decl.Name(), name) {
				return true
			}
		}
		return false
	}
	if ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement) {
		return statement.Name() != nil && statement.Name().Text() == name
	}
	if ast.IsImportDeclaration(statement) && statement.AsImportDeclaration().ImportClause != nil {
		return clauseHasBinding(statement.AsImportDeclaration().ImportClause, name)
	}
	return false
}

func scopeDeclaresName(scope *ast.Node, name string) bool {
	if ast.IsFunctionLike(scope) {
		for _, param := range tsx.Parameters(scope) {
			if bindingHasName(param.Name(), name) {
				return true
			}
		}
		return (ast.IsFunctionDeclaration(scope) || ast.IsFunctionExpression(scope)) &&
			scope.Name() != nil && scope.Name().Text() == name
	}
	if ast.IsCatchClause(scope) {
		vd := scope.AsCatchClause().VariableDeclaration
		return vd != nil && bindingHasName(vd.Name(), name)
	}
	if ast.IsForStatement(scope) || ast.IsForInStatement(scope) || ast.IsForOfStatement(scope) {
		var init *ast.Node
		if ast.IsForStatement(scope) {
			init = scope.AsForStatement().Initializer
		} else {
			init = scope.AsForInOrOfStatement().Initializer
		}
		if init != nil && ast.IsVariableDeclarationList(init) {
			for _, decl := range init.AsVariableDeclarationList().Declarations.Nodes {
				if bindingHasName(decl.Name(), name) {
					return true
				}
			}
		}
		return false
	}
	if ast.IsBlock(scope) || ast.IsSourceFile(scope) {
		for _, st := range tsx.Statements(scope) {
			if declaresName(st, name) {
				return true
			}
		}
		return false
	}
	if ast.IsCaseBlock(scope) {
		for _, clause := range scope.AsCaseBlock().Clauses.Nodes {
			for _, st := range tsx.Statements(clause) {
				if declaresName(st, name) {
					return true
				}
			}
		}
		return false
	}
	return false
}

func isIdentifierShadowed(node *ast.Node, name string) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if scopeDeclaresName(current, name) {
			return true
		}
	}
	return false
}

func countIdentifierUses(scope *ast.Node, name string) int {
	count := 0
	var visit func(current *ast.Node)
	visit = func(current *ast.Node) {
		if current == nil {
			return
		}
		if ast.IsIdentifier(current) && current.Text() == name {
			count++
		}
		tsx.ForEachChild(current, visit)
	}
	visit(scope)
	return count
}

func hasSideEffectBefore(statement, target *ast.Node) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found || node == nil || node.Pos() >= target.Pos() {
			return
		}
		if node.End() <= target.Pos() {
			switch {
			case ast.IsCallExpression(node), ast.IsNewExpression(node), ast.IsDeleteExpression(node),
				ast.IsAwaitExpression(node), ast.IsYieldExpression(node):
				found = true
				return
			case ast.IsPrefixUnaryExpression(node):
				op := node.AsPrefixUnaryExpression().Operator
				if op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken {
					found = true
					return
				}
			case ast.IsPostfixUnaryExpression(node):
				op := node.AsPostfixUnaryExpression().Operator
				if op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken {
					found = true
					return
				}
			case ast.IsBinaryExpression(node):
				op := node.AsBinaryExpression().OperatorToken.Kind
				if op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment {
					found = true
					return
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(statement)
	return found
}

func runsUnconditionally(parse, statement *ast.Node) bool {
	child := parse
	for current := tsx.Parent(parse); current != nil && current != statement; child, current = current, tsx.Parent(current) {
		if ast.IsFunctionLike(current) {
			return false
		}
		if ast.IsConditionalExpression(current) && current.AsConditionalExpression().Condition != child {
			return false
		}
		if ast.IsOptionalChain(current) && ast.IsCallExpression(current) && current.Expression() != child {
			return false
		}
		if ast.IsOptionalChain(current) && ast.IsElementAccessExpression(current) && current.AsElementAccessExpression().ArgumentExpression == child {
			return false
		}
		if ast.IsBinaryExpression(current) && current.AsBinaryExpression().Right == child {
			op := current.AsBinaryExpression().OperatorToken.Kind
			switch op {
			case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken,
				ast.KindQuestionQuestionEqualsToken, ast.KindBarBarEqualsToken, ast.KindAmpersandAmpersandEqualsToken:
				return false
			}
		}
	}
	return true
}

func isPlainJsonLiteral(expression *ast.Node) bool {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if value == nil {
		return false
	}
	if ast.IsStringLiteralLike(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword {
		return true
	}
	if ast.IsNumericLiteral(value) {
		n, err := strconv.ParseFloat(strings.ReplaceAll(value.Text(), "_", ""), 64)
		return err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	}
	if ast.IsPrefixUnaryExpression(value) &&
		value.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
		ast.IsNumericLiteral(value.AsPrefixUnaryExpression().Operand) {
		opText := strings.ReplaceAll(value.AsPrefixUnaryExpression().Operand.Text(), "_", "")
		n, err := strconv.ParseFloat(opText, 64)
		return err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && n != 0
	}
	if ast.IsArrayLiteralExpression(value) {
		for _, elem := range value.AsArrayLiteralExpression().Elements.Nodes {
			if !isPlainJsonLiteral(elem) {
				return false
			}
		}
		return true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, prop := range value.AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(prop) {
			return false
		}
		name := prop.Name()
		if name == nil || ast.IsComputedPropertyName(name) || ast.IsPrivateIdentifier(name) {
			return false
		}
		if name.Text() == "__proto__" || name.Text() == "toJSON" || !isPlainJsonLiteral(prop.Initializer()) {
			return false
		}
	}
	return true
}

func twoStepStringify(parse, arg *ast.Node) (stmt, value *ast.Node) {
	if !ast.IsIdentifier(arg) {
		return nil, nil
	}
	parseStatement := fixkit.Ancestor(parse, ast.IsStatement)
	if parseStatement == nil {
		return nil, nil
	}
	parent := tsx.Parent(parseStatement)
	if parent == nil || (!ast.IsBlock(parent) && !ast.IsSourceFile(parent)) {
		return nil, nil
	}
	siblings := tsx.Statements(parent)
	index := -1
	for i, s := range siblings {
		if s == parseStatement {
			index = i
			break
		}
	}
	if index <= 0 {
		return nil, nil
	}
	previous := siblings[index-1]
	if !ast.IsVariableStatement(previous) {
		return nil, nil
	}
	declList := previous.AsVariableStatement().DeclarationList.AsVariableDeclarationList()
	if declList.Flags&ast.NodeFlagsConst == 0 || len(declList.Declarations.Nodes) != 1 {
		return nil, nil
	}
	declaration := declList.Declarations.Nodes[0]
	if !ast.IsIdentifier(declaration.Name()) || declaration.Name().Text() != arg.Text() || declaration.Initializer() == nil {
		return nil, nil
	}
	stringify := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if !isJsonCall(stringify, "stringify") || len(stringify.Arguments()) != 1 {
		return nil, nil
	}
	val := stringify.Arguments()[0]
	if !isPlainJsonLiteral(val) {
		return nil, nil
	}
	if countIdentifierUses(parent, arg.Text()) != 2 {
		return nil, nil
	}
	if hasSideEffectBefore(parseStatement, parse) {
		return nil, nil
	}
	if ast.IsWhileStatement(parseStatement) ||
		ast.IsDoStatement(parseStatement) ||
		ast.IsForStatement(parseStatement) ||
		ast.IsForInStatement(parseStatement) ||
		ast.IsForOfStatement(parseStatement) {
		return nil, nil
	}
	if !runsUnconditionally(parse, parseStatement) {
		return nil, nil
	}
	return previous, val
}

func jsonCloneFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	parse := fixkit.Ancestor(input.Node, func(current *ast.Node) bool {
		return isJsonCall(current, "parse")
	})
	if parse == nil || len(parse.Arguments()) != 1 {
		return nil
	}
	if isIdentifierShadowed(parse, "structuredClone") {
		return nil
	}
	arg := ast.SkipOuterExpressions(parse.Arguments()[0], ast.OEKAll)
	note := "structuredClone keeps Dates, Maps, Sets and undefined values where the JSON round trip turned Dates into strings and dropped undefined; class instances lose their prototype in both. It throws on functions and symbols, which the round trip silently dropped."
	if isJsonCall(arg, "stringify") && len(arg.Arguments()) == 1 {
		value := arg.Arguments()[0]
		if !isPlainJsonLiteral(value) {
			return nil
		}
		return &sitefix.Result{
			Edits:          []sitefix.Edit{fixkit.ReplaceNode(source, parse, "structuredClone("+fixkit.TextOf(source, value)+")")},
			Note:           note,
			RequiresReview: true,
		}
	}
	twoStepStmt, twoStepValue := twoStepStringify(parse, arg)
	if twoStepStmt == nil {
		return nil
	}
	parseStatement := fixkit.Ancestor(parse, ast.IsStatement)
	if parseStatement == nil {
		return nil
	}
	text := source.Text()
	if fixkit.HasCommentBetween(text, fixkit.Start(source, twoStepStmt), fixkit.Start(source, twoStepValue)) {
		return nil
	}
	if fixkit.HasCommentBetween(text, twoStepValue.End(), fixkit.Start(source, parseStatement)) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			{Start: fixkit.Start(source, twoStepStmt), End: fixkit.Start(source, parseStatement), NewText: ""},
			fixkit.ReplaceNode(source, parse, "structuredClone("+fixkit.TextOf(source, twoStepValue)+")"),
		},
		Note:           note,
		RequiresReview: true,
	}
}

// --- return-newline ---

func returnNewlineFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := source.Text()
	statement := fixkit.Ancestor(input.Node, ast.IsReturnStatement)
	if statement == nil || statement.AsReturnStatement().Expression != nil {
		return nil
	}
	block := tsx.Parent(statement)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	siblings := tsx.Statements(block)
	idx := -1
	for i, s := range siblings {
		if s == statement {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(siblings) {
		return nil
	}
	next := siblings[idx+1]
	if !ast.IsExpressionStatement(next) && !ast.IsBlock(next) {
		return nil
	}
	value := text[fixkit.Start(source, next):next.End()]
	semi := ";"
	if strings.HasSuffix(value, ";") {
		semi = ""
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: statement.End(), End: next.End(), NewText: " " + value + semi}},
		Note:           "The function used to return undefined here and now returns the value on the next line; the statements after it were unreachable before.",
		RequiresReview: true,
	}
}

// --- prisma-count-for-existence ---

func existenceVerdict(comparison, count *ast.Node) string {
	bin := comparison.AsBinaryExpression()
	countOnLeft := bin.Left == count
	threshold := bin.Left
	if countOnLeft {
		threshold = bin.Right
	}
	for ast.IsParenthesizedExpression(threshold) {
		threshold = threshold.AsParenthesizedExpression().Expression
	}
	if !ast.IsNumericLiteral(threshold) {
		return ""
	}
	op := bin.OperatorToken.Kind
	existsMap := existsWhenCountOnRight
	missingMap := missingWhenCountOnRight
	if countOnLeft {
		existsMap = existsWhenCountOnLeft
		missingMap = missingWhenCountOnLeft
	}
	if val, ok := existsMap[op]; ok && val == threshold.Text() {
		return "exists"
	}
	if val, ok := missingMap[op]; ok && val == threshold.Text() {
		return "missing"
	}
	return ""
}

func countNeedsParentheses(comparison *ast.Node) bool {
	parent := tsx.Parent(comparison)
	if parent == nil {
		return true
	}
	if ast.IsBinaryExpression(parent) {
		op := parent.AsBinaryExpression().OperatorToken.Kind
		return op != ast.KindAmpersandAmpersandToken && op != ast.KindBarBarToken && op != ast.KindQuestionQuestionToken
	}
	return !delimitedParents[parent.Kind]
}

func findFirstOptions(source *ast.SourceFile, options *ast.Node, idField string) (string, bool) {
	projection := "select: { " + idField + ": true }"
	if options == nil {
		return "{ " + projection + " }", true
	}
	if !ast.IsObjectLiteralExpression(options) {
		return "", false
	}
	if prop, unknown := coresyntaxast.EffectiveProperty(options, "select", nil, 0); prop != nil || unknown {
		return "", false
	}
	optionText := fixkit.TextOf(source, options)
	if commentTokenRe.Test(optionText) {
		return "", false
	}
	props := options.AsObjectLiteralExpression().Properties.Nodes
	if len(props) == 0 {
		return "{ " + projection + " }", true
	}
	lastProperty := props[len(props)-1]
	cut := lastProperty.End() - fixkit.Start(source, options)
	if cut < 0 || cut > len(optionText) {
		return "", false
	}
	return optionText[:cut] + ", " + projection + " }", true
}

func outermostExpression(node *ast.Node) *ast.Node {
	current := node
	for current != nil {
		parent := tsx.Parent(current)
		if parent == nil || (!ast.IsParenthesizedExpression(parent) && !ast.IsAsExpression(parent) &&
			!ast.IsSatisfiesExpression(parent) && !ast.IsNonNullExpression(parent) && !ast.IsTypeAssertion(parent)) {
			break
		}
		current = parent
	}
	return current
}

func awaitedResult(call *ast.Node) *ast.Node {
	expression := outermostExpression(call)
	awaited := tsx.Parent(expression)
	if awaited != nil && ast.IsAwaitExpression(awaited) && awaited.AsAwaitExpression().Expression == expression {
		return awaited
	}
	return nil
}

func countExistenceFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil || !ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Name().Text() != "count" {
		return nil
	}
	delegate := call.Expression().Expression()
	if !ast.IsPropertyAccessExpression(delegate) || len(call.Arguments()) > 1 {
		return nil
	}
	awaited := awaitedResult(call)
	if awaited == nil {
		return nil
	}
	count := outermostExpression(awaited)
	comparison := tsx.Parent(count)
	if comparison == nil || !ast.IsBinaryExpression(comparison) {
		return nil
	}
	verdict := existenceVerdict(comparison, count)
	idField := findingString(input.Finding, "idField")
	if verdict == "" || idField == "" {
		return nil
	}
	var firstArg *ast.Node
	if len(call.Arguments()) > 0 {
		firstArg = call.Arguments()[0]
	}
	options, ok := findFirstOptions(source, firstArg, idField)
	if !ok {
		return nil
	}
	op := "==="
	if verdict == "exists" {
		op = "!=="
	}
	lookup := "(await " + fixkit.TextOf(source, delegate) + ".findFirst(" + options + ")) " + op + " null"
	if countNeedsParentheses(comparison) {
		lookup = "(" + lookup + ")"
	}
	return &sitefix.Result{Edits: []sitefix.Edit{fixkit.ReplaceNode(source, comparison, lookup)}}
}

// --- typeorm-unused-count ---

func unusedCountFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil || !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil
	}
	replacement, ok := countMethodReplacements[call.Expression().Name().Text()]
	awaited := awaitedResult(call)
	if !ok || awaited == nil {
		return nil
	}
	binding := tsx.Parent(outermostExpression(awaited))
	if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Type() != nil {
		return nil
	}
	if !ast.IsArrayBindingPattern(binding.Name()) {
		return nil
	}
	elems := binding.Name().AsBindingPattern().Elements.Nodes
	if len(elems) == 0 {
		return nil
	}
	rows := elems[0]
	if rows == nil || !ast.IsBindingElement(rows) || !ast.IsIdentifier(rows.Name()) ||
		rows.AsBindingElement().Initializer != nil || rows.AsBindingElement().DotDotDotToken != nil {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			fixkit.ReplaceNode(source, binding.Name(), fixkit.TextOf(source, rows.Name())),
			fixkit.ReplaceNode(source, call.Expression().Name(), replacement),
		},
	}
}

// --- return-in-finally ---

func returnInFinallyFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	statement := fixkit.Ancestor(input.Node, ast.IsReturnStatement)
	if statement == nil || statement.AsReturnStatement().Expression != nil {
		return nil
	}
	finallyBlock := tsx.Parent(statement)
	if finallyBlock == nil || !ast.IsBlock(finallyBlock) {
		return nil
	}
	tryStatement := tsx.Parent(finallyBlock)
	if tryStatement == nil || !ast.IsTryStatement(tryStatement) {
		return nil
	}
	finStmts := tsx.Statements(finallyBlock)
	if tryStatement.AsTryStatement().FinallyBlock != finallyBlock || len(finStmts) == 0 || finStmts[len(finStmts)-1] != statement {
		return nil
	}
	functionBody := tsx.Parent(tryStatement)
	if functionBody == nil || !ast.IsBlock(functionBody) {
		return nil
	}
	fn := tsx.Parent(functionBody)
	bodyStmts := tsx.Statements(functionBody)
	if fn == nil || !ast.IsFunctionLike(fn) || len(bodyStmts) == 0 || bodyStmts[len(bodyStmts)-1] != tryStatement {
		return nil
	}
	text := source.Text()
	stmtStart := fixkit.Start(source, statement)
	if fixkit.HasCommentBetween(text, stmtStart, statement.End()) {
		return nil
	}
	fullStart := statement.Pos()
	start := fullStart
	if fullStart >= 0 && stmtStart >= fullStart && jskit.Trim(text[fullStart:stmtStart]) != "" {
		start = stmtStart
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: start, End: statement.End(), NewText: ""}},
		Note:  "Errors thrown in try or catch now reach the caller, and a return value from try is no longer discarded.",
	}
}
