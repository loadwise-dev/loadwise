package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const inlineScriptLanguageReason = "An inline script sets the document language. Verify that it runs before content appears and provides the page language."

const maxInlineScriptLength = 100_000

var earlyNonVisibleTags = map[string]bool{
	"base":     true,
	"link":     true,
	"meta":     true,
	"noscript": true,
	"script":   true,
	"style":    true,
	"template": true,
}

var rawTextTags = map[string]bool{
	"script":   true,
	"style":    true,
	"textarea": true,
	"title":    true,
}

var classicScriptTypes = map[string]bool{
	"":                         true,
	"application/ecmascript":   true,
	"application/javascript":   true,
	"application/x-ecmascript": true,
	"application/x-javascript": true,
	"text/ecmascript":          true,
	"text/javascript":          true,
	"text/javascript1.0":       true,
	"text/javascript1.1":       true,
	"text/javascript1.2":       true,
	"text/javascript1.3":       true,
	"text/javascript1.4":       true,
	"text/javascript1.5":       true,
	"text/jscript":             true,
	"text/livescript":          true,
	"text/x-ecmascript":        true,
	"text/x-javascript":        true,
}

func inlineScriptSetsDocumentLanguage(document *template.MarkupDocument, html *template.MarkupElement) bool {
	if document == nil || html == nil || !plainHtmlFile.Test(document.File) || !document.StandaloneHtml {
		return false
	}
	if len(document.Roots) != 1 || document.Roots[0] != html || html.TagName != "html" || !html.IsIntrinsic {
		return false
	}
	if template.ServerTemplateMarker.Test(document.Text) {
		return false
	}
	if !strings.Contains(document.Text, ".lang") && !strings.Contains(document.Text, "setAttribute") {
		return false
	}
	for _, scriptSource := range earlyClassicInlineScripts(document, html) {
		if scriptSetsDocumentLanguage(scriptSource) {
			return true
		}
	}
	return false
}

func earlyClassicInlineScripts(document *template.MarkupDocument, html *template.MarkupElement) []string {
	var scripts []string
	for _, child := range html.Children {
		if child.TagName != "head" || child.IsConditional {
			continue
		}
		for _, headChild := range child.Children {
			if scriptSource, ok := classicInlineScriptSource(document, headChild); ok {
				scripts = append(scripts, scriptSource)
			}
		}
	}
	for _, child := range html.Children {
		if child.TagName == "body" {
			scripts = append(scripts, earlyBodyClassicInlineScripts(document, child)...)
			break
		}
	}
	return scripts
}

func earlyBodyClassicInlineScripts(document *template.MarkupDocument, body *template.MarkupElement) []string {
	if body.IsConditional {
		return nil
	}
	contentStart, ok := afterStartTag(document.Text, body)
	if !ok {
		return nil
	}
	var scripts []string
	for _, child := range body.Children {
		childStart, startOk := markupOffset(document.Text, child.Line, child.Column)
		if !startOk || rangeHasVisibleContent(document.Text, contentStart, childStart) {
			break
		}
		if !earlyNonVisibleTags[child.TagName] {
			break
		}
		if scriptSource, ok := classicInlineScriptSource(document, child); ok {
			scripts = append(scripts, scriptSource)
		}
	}
	return scripts
}

func classicInlineScriptSource(document *template.MarkupDocument, element *template.MarkupElement) (string, bool) {
	if element.TagName != "script" || element.HasSpreadAttributes || element.IsConditional {
		return "", false
	}
	if template.HasAttribute(element, "src") || template.HasAttribute(element, "defer") || template.HasAttribute(element, "async") {
		return "", false
	}
	if !classicScriptType(element) {
		return "", false
	}
	bodyStart, startOk := afterStartTag(document.Text, element)
	if !startOk {
		return "", false
	}
	closer := findRawCloser(document.Text, bodyStart, "script")
	if closer < 0 {
		return document.Text[bodyStart:], true
	}
	return document.Text[bodyStart:closer], true
}

func classicScriptType(element *template.MarkupElement) bool {
	typeAttribute := template.AttributeNamed(element, "type")
	if typeAttribute == nil {
		return true
	}
	if typeAttribute.Value.Kind != staticValueKind {
		return false
	}
	typeText := jskit.ToLowerCase(jskit.Trim(typeAttribute.Value.Text))
	if separator := strings.IndexByte(typeText, ';'); separator >= 0 {
		typeText = jskit.Trim(typeText[:separator])
	}
	return classicScriptTypes[typeText]
}

func scriptSetsDocumentLanguage(scriptSource string) bool {
	if (!strings.Contains(scriptSource, ".lang") && !strings.Contains(scriptSource, "setAttribute")) || len(scriptSource) > maxInlineScriptLength {
		return false
	}
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/inline-language.js", Path: tspath.Path("/inline-language.js")}, scriptSource, core.ScriptKindJS)
	if parsed == nil || len(parsed.Diagnostics()) > 0 || scriptBindsDocument(parsed.AsNode()) {
		return false
	}
	return statementsSetLanguage(parsed.Statements.Nodes, nil)
}

func bindingDeclares(name *ast.Node, declared string) bool {
	if name == nil {
		return false
	}
	if ast.IsIdentifier(name) {
		return name.Text() == declared
	}
	if ast.IsObjectBindingPattern(name) || ast.IsArrayBindingPattern(name) {
		for _, element := range name.AsBindingPattern().Elements.Nodes {
			if element != nil && element.Kind != ast.KindOmittedExpression && bindingDeclares(element.Name(), declared) {
				return true
			}
		}
	}
	return false
}

func scriptBindsDocument(root *ast.Node) bool {
	bound := false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if bound || node == nil {
			return true
		}
		if (ast.IsVariableDeclaration(node) || node.Kind == ast.KindParameter || ast.IsBindingElement(node)) && bindingDeclares(node.Name(), "document") {
			bound = true
			return true
		}
		if (ast.IsFunctionDeclaration(node) || ast.IsFunctionExpression(node) || ast.IsClassDeclaration(node) || ast.IsClassExpression(node)) && node.Name() != nil && node.Name().Text() == "document" {
			bound = true
			return true
		}
		if ast.IsBinaryExpression(node) {
			bin := node.AsBinaryExpression()
			if bin.OperatorToken.Kind >= ast.KindFirstAssignment && bin.OperatorToken.Kind <= ast.KindLastAssignment && ast.IsIdentifier(bin.Left) && bin.Left.Text() == "document" {
				bound = true
				return true
			}
		}
		node.ForEachChild(visit)
		return false
	}
	visit(root)
	return bound
}

func validLanguageLiteral(node *ast.Node) bool {
	literal := tsx.SkipParentheses(node)
	if literal == nil || (!ast.IsStringLiteral(literal) && !ast.IsNoSubstitutionTemplateLiteral(literal)) {
		return false
	}
	language := jskit.Trim(literal.Text())
	return language != "" && template.WellFormedLanguageTag(language)
}

func provenLanguage(node *ast.Node, known map[string]bool) bool {
	if validLanguageLiteral(node) {
		return true
	}
	value := tsx.SkipParentheses(node)
	if value == nil {
		return false
	}
	if ast.IsBinaryExpression(value) {
		bin := value.AsBinaryExpression()
		if bin.OperatorToken.Kind == ast.KindBarBarToken || bin.OperatorToken.Kind == ast.KindQuestionQuestionToken {
			return provenLanguage(bin.Right, known)
		}
	}
	return ast.IsIdentifier(value) && known[value.Text()]
}

func isDocumentElement(node *ast.Node) bool {
	if isRootElementLookup(node) {
		return true
	}
	elementAccess := tsx.SkipParentheses(node)
	if elementAccess == nil || !ast.IsPropertyAccessExpression(elementAccess) || elementAccess.AsPropertyAccessExpression().QuestionDotToken != nil || elementAccess.Name().Text() != "documentElement" {
		return false
	}
	owner := tsx.SkipParentheses(elementAccess.Expression())
	return owner != nil && ast.IsIdentifier(owner) && owner.Text() == "document"
}

func isDocumentLanguageTarget(node *ast.Node) bool {
	langAccess := tsx.SkipParentheses(node)
	return langAccess != nil &&
		ast.IsPropertyAccessExpression(langAccess) &&
		langAccess.AsPropertyAccessExpression().QuestionDotToken == nil &&
		langAccess.Name().Text() == "lang" &&
		isDocumentElement(langAccess.Expression())
}

func isDocumentSetAttributeLang(node *ast.Node, known map[string]bool) bool {
	call := tsx.SkipParentheses(node)
	if call == nil || !ast.IsCallExpression(call) || call.AsCallExpression().QuestionDotToken != nil {
		return false
	}
	args := call.AsCallExpression().Arguments.Nodes
	if len(args) < 2 {
		return false
	}
	callee := tsx.SkipParentheses(call.AsCallExpression().Expression)
	if callee == nil || !ast.IsPropertyAccessExpression(callee) || callee.AsPropertyAccessExpression().QuestionDotToken != nil || callee.Name().Text() != "setAttribute" || !isDocumentElement(callee.Expression()) {
		return false
	}
	attrName := tsx.SkipParentheses(args[0])
	if attrName == nil || (!ast.IsStringLiteral(attrName) && !ast.IsNoSubstitutionTemplateLiteral(attrName)) {
		return false
	}
	return jskit.ToLowerCase(attrName.Text()) == "lang" && provenLanguage(args[1], known)
}

// isLocationObject reports whether an expression is `location` or `window.location`.
func isLocationObject(obj *ast.Node) bool {
	if ast.IsIdentifier(obj) && obj.Text() == "location" {
		return true
	}
	if !ast.IsPropertyAccessExpression(obj) || obj.Name().Text() != "location" {
		return false
	}
	root := tsx.SkipParentheses(obj.Expression())
	return ast.IsIdentifier(root) && root.Text() == "window"
}

func isLocationRedirect(statement *ast.Node) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	expr := tsx.SkipParentheses(statement.Expression())
	if expr == nil {
		return false
	}
	if ast.IsBinaryExpression(expr) && expr.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		left := tsx.SkipParentheses(expr.AsBinaryExpression().Left)
		if ast.IsIdentifier(left) && left.Text() == "location" {
			return true
		}
		if ast.IsPropertyAccessExpression(left) {
			obj := tsx.SkipParentheses(left.Expression())
			if left.Name().Text() == "href" && isLocationObject(obj) {
				return true
			}
			if left.Name().Text() == "location" && ast.IsIdentifier(obj) && obj.Text() == "window" {
				return true
			}
		}
	}
	if ast.IsCallExpression(expr) {
		callee := tsx.SkipParentheses(expr.AsCallExpression().Expression)
		if ast.IsPropertyAccessExpression(callee) && (callee.Name().Text() == "replace" || callee.Name().Text() == "assign") {
			if isLocationObject(tsx.SkipParentheses(callee.Expression())) {
				return true
			}
		}
	}
	return false
}

func isRedirectAndReturnBranch(statement *ast.Node) bool {
	var stmts []*ast.Node
	if ast.IsBlock(statement) {
		stmts = statement.AsBlock().Statements.Nodes
	} else {
		stmts = []*ast.Node{statement}
	}
	if len(stmts) == 0 {
		return false
	}
	if stmts[len(stmts)-1].Kind != ast.KindReturnStatement {
		return false
	}
	for _, s := range stmts[:len(stmts)-1] {
		if isLocationRedirect(s) {
			return true
		}
	}
	return false
}

func statementMayExit(statement *ast.Node) bool {
	exits := false
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if exits || node == nil {
			return true
		}
		if ast.IsFunctionLike(node) || ast.IsClassLike(node) {
			return false
		}
		if node.Kind == ast.KindReturnStatement || node.Kind == ast.KindThrowStatement {
			exits = true
			return true
		}
		node.ForEachChild(visit)
		return false
	}
	visit(statement)
	return exits
}

func singleStatement(statement *ast.Node) *ast.Node {
	if !ast.IsBlock(statement) {
		return statement
	}
	var found *ast.Node
	for _, s := range statement.AsBlock().Statements.Nodes {
		if s.Kind == ast.KindEmptyStatement {
			continue
		}
		if found != nil {
			return nil
		}
		found = s
	}
	return found
}

// markAssigned drops the proof of every identifier the node writes, nested functions included. It covers
// code that is not modelled exactly, where any of those writes may have run.
func markAssigned(root *ast.Node, known map[string]bool) {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		switch {
		case ast.IsBinaryExpression(node):
			bin := node.AsBinaryExpression()
			if bin.OperatorToken.Kind >= ast.KindFirstAssignment && bin.OperatorToken.Kind <= ast.KindLastAssignment {
				markTargets(bin.Left, known)
			}
		case ast.IsPrefixUnaryExpression(node):
			unary := node.AsPrefixUnaryExpression()
			if unary.Operator == ast.KindPlusPlusToken || unary.Operator == ast.KindMinusMinusToken {
				markTargets(unary.Operand, known)
			}
		case node.Kind == ast.KindPostfixUnaryExpression:
			markTargets(node.AsPostfixUnaryExpression().Operand, known)
		case node.Kind == ast.KindForInStatement || node.Kind == ast.KindForOfStatement:
			markTargets(node.AsForInOrOfStatement().Initializer, known)
		case ast.IsVariableDeclaration(node) || ast.IsBindingElement(node):
			if name := node.Name(); name != nil && ast.IsIdentifier(name) {
				known[name.Text()] = false
			}
		}
		node.ForEachChild(visit)
		return false
	}
	visit(root)
}

// markTargets handles an assignment target: a name or a destructuring pattern.
func markTargets(target *ast.Node, known map[string]bool) {
	target = tsx.SkipParentheses(target)
	switch {
	case ast.IsIdentifier(target):
		known[target.Text()] = false
	case ast.IsBinaryExpression(target):
		markTargets(target.AsBinaryExpression().Left, known)
	case target.Kind == ast.KindSpreadElement || target.Kind == ast.KindSpreadAssignment:
		markTargets(target.Expression(), known)
	case target.Kind == ast.KindShorthandPropertyAssignment:
		markTargets(target.Name(), known)
	case target.Kind == ast.KindPropertyAssignment:
		markTargets(target.Initializer(), known)
	case target.Kind == ast.KindArrayLiteralExpression:
		for _, element := range target.AsArrayLiteralExpression().Elements.Nodes {
			markTargets(element, known)
		}
	case target.Kind == ast.KindObjectLiteralExpression:
		for _, property := range target.AsObjectLiteralExpression().Properties.Nodes {
			markTargets(property, known)
		}
	}
}

// singleAssignment matches a branch that is exactly `name = value`.
func singleAssignment(statement *ast.Node) (name string, value *ast.Node, ok bool) {
	body := singleStatement(statement)
	if body == nil || !ast.IsExpressionStatement(body) {
		return "", nil, false
	}
	expr := tsx.SkipParentheses(body.Expression())
	if !ast.IsBinaryExpression(expr) || expr.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return "", nil, false
	}
	left := tsx.SkipParentheses(expr.AsBinaryExpression().Left)
	if !ast.IsIdentifier(left) || left.Text() == "document" {
		return "", nil, false
	}
	return left.Text(), expr.AsBinaryExpression().Right, true
}

func handleIfFallback(ifStmt *ast.IfStatement, known map[string]bool) bool {
	if ifStmt.ElseStatement != nil {
		markAssigned(ifStmt.AsNode(), known)
		return !statementMayExit(ifStmt.AsNode())
	}
	if isRedirectAndReturnBranch(ifStmt.ThenStatement) {
		markAssigned(ifStmt.Expression, known)
		return true
	}
	if statementMayExit(ifStmt.ThenStatement) {
		return false
	}
	name, value, ok := singleAssignment(ifStmt.ThenStatement)
	if !ok {
		markAssigned(ifStmt.AsNode(), known)
		return true
	}
	cond := tsx.SkipParentheses(ifStmt.Expression)
	markAssigned(cond, known)
	markAssigned(value, known)
	isFalsyGuard := ast.IsPrefixUnaryExpression(cond) &&
		cond.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
		ast.IsIdentifier(tsx.SkipParentheses(cond.AsPrefixUnaryExpression().Operand)) &&
		tsx.SkipParentheses(cond.AsPrefixUnaryExpression().Operand).Text() == name
	if !provenLanguage(value, known) {
		known[name] = false
	} else if isFalsyGuard {
		known[name] = true
	}
	return true
}

func invokedFunction(statement *ast.Node) *ast.Node {
	if !ast.IsExpressionStatement(statement) {
		return nil
	}
	call := tsx.SkipParentheses(statement.Expression())
	if call == nil || !ast.IsCallExpression(call) || call.AsCallExpression().QuestionDotToken != nil {
		return nil
	}
	callee := tsx.SkipParentheses(call.AsCallExpression().Expression)
	if callee == nil || (!ast.IsFunctionExpression(callee) && !ast.IsArrowFunction(callee)) {
		return nil
	}
	if ast.HasSyntacticModifier(callee, ast.ModifierFlagsAsync) {
		return nil
	}
	if ast.IsFunctionExpression(callee) && callee.AsFunctionExpression().AsteriskToken != nil {
		return nil
	}
	body := callee.Body()
	if body == nil || !ast.IsBlock(body) {
		return nil
	}
	for _, param := range tsx.Parameters(callee) {
		if param != nil && bindingDeclares(param.Name(), "document") {
			return nil
		}
	}
	return callee
}

// withoutShadowed is what an invoked function inherits: a parameter hides the outer variable of its name.
func withoutShadowed(known map[string]bool, parameters []*ast.Node) map[string]bool {
	inherited := map[string]bool{}
	for name, proven := range known {
		shadowed := slices.ContainsFunc(parameters, func(parameter *ast.Node) bool {
			return parameter != nil && bindingDeclares(parameter.Name(), name)
		})
		inherited[name] = proven && !shadowed
	}
	return inherited
}

// declareLanguageValues records which declared names hold a proven language. False means `document` is redeclared.
func declareLanguageValues(declarations []*ast.Node, known map[string]bool) bool {
	for _, decl := range declarations {
		if !ast.IsIdentifier(decl.Name()) {
			markAssigned(decl, known)
			continue
		}
		name := decl.Name().Text()
		if name == "document" {
			return false
		}
		proven := decl.Initializer() != nil && provenLanguage(decl.Initializer(), known)
		markAssigned(decl, known)
		known[name] = proven
	}
	return true
}

// followExpression applies one expression statement. decided means it settles whether the statements set the language.
func followExpression(statement *ast.Node, known map[string]bool) (sets bool, decided bool) {
	expr := tsx.SkipParentheses(statement.Expression())
	if isDocumentSetAttributeLang(expr, known) {
		return true, true
	}
	if ast.IsBinaryExpression(expr) && expr.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		left := tsx.SkipParentheses(expr.AsBinaryExpression().Left)
		if isDocumentLanguageTarget(left) {
			return provenLanguage(expr.AsBinaryExpression().Right, known), true
		}
		if ast.IsIdentifier(left) && left.Text() != "document" {
			proven := provenLanguage(expr.AsBinaryExpression().Right, known)
			markAssigned(statement, known)
			known[left.Text()] = proven
			return false, false
		}
	}
	if invoked := invokedFunction(statement); invoked != nil {
		if statementsSetLanguage(tsx.Statements(invoked.Body()), withoutShadowed(known, tsx.Parameters(invoked))) {
			return true, true
		}
	}
	markAssigned(statement, known)
	return false, false
}

func statementsSetLanguage(statements []*ast.Node, inherited map[string]bool) bool {
	known := map[string]bool{}
	for name, proven := range inherited {
		known[name] = proven
	}
	for _, statement := range statements {
		if statement.Kind == ast.KindEmptyStatement {
			continue
		}
		if statement.Kind == ast.KindFunctionDeclaration {
			markAssigned(statement, known)
			continue
		}
		if statement.Kind == ast.KindReturnStatement || statement.Kind == ast.KindThrowStatement {
			return false
		}
		if ast.IsVariableStatement(statement) {
			declList := statement.AsVariableStatement().DeclarationList
			if declList != nil && !declareLanguageValues(declList.AsVariableDeclarationList().Declarations.Nodes, known) {
				return false
			}
			continue
		}
		if ast.IsIfStatement(statement) {
			if !handleIfFallback(statement.AsIfStatement(), known) {
				return false
			}
			continue
		}
		if ast.IsExpressionStatement(statement) {
			if sets, decided := followExpression(statement, known); decided {
				return sets
			}
			continue
		}
		if statementMayExit(statement) {
			return false
		}
		markAssigned(statement, known)
	}
	return false
}

func markupOffset(text string, line int, column int) (int, bool) {
	if line < 1 || column < 1 {
		return 0, false
	}
	lineStarts := template.LineStartOffsets(text)
	if line > len(lineStarts) {
		return 0, false
	}
	lineStart := lineStarts[line-1]
	lineEnd := len(text)
	if line < len(lineStarts) {
		lineEnd = lineStarts[line]
	}
	offset := lineStart + tsx.ByteOffset(text[lineStart:lineEnd], column-1)
	if offset < 0 || offset > len(text) {
		return 0, false
	}
	return offset, true
}

func afterStartTag(text string, element *template.MarkupElement) (int, bool) {
	start, ok := markupOffset(text, element.Line, element.Column)
	if !ok || start >= len(text) || text[start] != '<' {
		return 0, false
	}
	end := startTagEnd(text, start)
	if end < 0 {
		return 0, false
	}
	return end, true
}

func startTagEnd(text string, start int) int {
	inQuote := byte(0)
	for index := start + 1; index < len(text); index++ {
		character := text[index]
		if inQuote != 0 {
			if character == inQuote {
				inQuote = 0
			}
			continue
		}
		if character == '\'' || character == '"' {
			inQuote = character
			continue
		}
		if character == '>' {
			return index + 1
		}
	}
	return -1
}

func findRawCloser(text string, from int, tagName string) int {
	for index := from; index < len(text); index++ {
		if text[index] != '<' || index+2 >= len(text) || text[index+1] != '/' {
			continue
		}
		nameStart := index + 2
		nameEnd := nameStart + len(tagName)
		if nameEnd > len(text) || !strings.EqualFold(text[nameStart:nameEnd], tagName) {
			continue
		}
		if nameEnd == len(text) {
			return index
		}
		next := text[nameEnd]
		if next == '>' || next == '/' || next == ' ' || next == '\t' || next == '\n' || next == '\r' || next == '\f' {
			return index
		}
	}
	return -1
}

func readTag(text string, at int) (name string, closing bool, end int, ok bool) {
	if at >= len(text) || text[at] != '<' {
		return "", false, 0, false
	}
	index := at + 1
	if index < len(text) && text[index] == '/' {
		closing = true
		index++
	}
	nameStart := index
	for index < len(text) {
		ch := text[index]
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == ':' || ch == '-' {
			index++
		} else {
			break
		}
	}
	if index == nameStart {
		return "", false, 0, false
	}
	end = startTagEnd(text, at)
	if end < 0 {
		return "", false, 0, false
	}
	return strings.ToLower(text[nameStart:index]), closing, end, true
}

func skipRawText(text string, tagName string, from int) int {
	closer := findRawCloser(text, from, tagName)
	if closer < 0 {
		return len(text)
	}
	end := startTagEnd(text, closer)
	if end < 0 {
		return len(text)
	}
	return end
}

func rangeHasVisibleContent(text string, from int, to int) bool {
	if from < 0 || to > len(text) || from > to {
		return true
	}
	index := from
	for index < to {
		ch := text[index]
		if ch == ' ' || ch == '\n' || ch == '\t' || ch == '\r' || ch == '\f' {
			index++
			continue
		}
		if strings.HasPrefix(text[index:], "<!--") {
			end := template.HtmlCommentEnd(text, index)
			if end < 0 || end > to {
				return true
			}
			index = end
			continue
		}
		if ch != '<' {
			return true
		}
		name, closing, end, ok := readTag(text, index)
		if !ok || end > to {
			return true
		}
		if !closing && rawTextTags[name] {
			index = skipRawText(text, name, end)
			continue
		}
		if !closing && !earlyNonVisibleTags[name] {
			return true
		}
		index = end
	}
	return false
}
