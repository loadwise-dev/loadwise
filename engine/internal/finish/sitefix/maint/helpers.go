package maint

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Syntax helpers of the maintainability fixes. Offsets are byte offsets into the source text; only lengths a reader
// sees (line widths) are counted in UTF-16 units.

// innermostNodeAt is fix-hunks innermostNodeAt over the tree TypeScript has (without typescript-go's JSDoc nodes).
func innermostNodeAt(source *ast.SourceFile, offset int) *ast.Node {
	var found *ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if tsx.Start(source, node) <= offset && offset < node.End() {
			found = node
			tsx.ForEachChild(node, visit)
		}
	}
	visit(source.AsNode())
	return found
}

func sourceOf(node *ast.Node) *ast.SourceFile { return ast.GetSourceFileOfNode(node) }

// start is node.getStart(sourceFile).
func start(node *ast.Node) int { return tsx.Start(sourceOf(node), node) }

// text is node.getText(sourceFile).
func text(node *ast.Node) string { return sourceOf(node).Text()[start(node):node.End()] }

func parent(node *ast.Node) *ast.Node { return tsx.Parent(node) }

func forEachChild(node *ast.Node, visit func(child *ast.Node)) { tsx.ForEachChild(node, visit) }

// someChild is ts.forEachChild(node, visit) for a predicate: whether any child's visit returns true.
func someChild(node *ast.Node, visit func(child *ast.Node) bool) bool {
	return tsx.ForEachChildUntil(node, visit)
}

// functionWithBody: a function-like declaration whose body is present.
func functionWithBody(node *ast.Node) bool {
	return node != nil && ast.IsFunctionLikeDeclaration(node) && node.Body() != nil
}

func hasBlockBody(fn *ast.Node) bool { return fn.Body().Kind == ast.KindBlock }

func modifierNodes(node *ast.Node) []*ast.Node {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return nil
	}
	return tsx.WithoutReparsed(modifiers.Nodes)
}

// flaggedFunction is the function a finding names: findings point at its name, or at the variable or property that
// holds it.
func flaggedFunction(node *ast.Node) *ast.Node {
	if functionWithBody(node) {
		return node
	}
	owner := parent(node)
	if functionWithBody(owner) && owner.Name() == node {
		return owner
	}
	// An anonymous `async (...) => {}` is reported at its first token, the async modifier.
	if functionWithBody(owner) {
		if modifiers := modifierNodes(owner); len(modifiers) > 0 && modifiers[0] == node {
			return owner
		}
	}
	if owner != nil && (ast.IsVariableDeclaration(owner) || ast.IsPropertyAssignment(owner) || ast.IsPropertyDeclaration(owner)) &&
		owner.Name() == node {
		if initializer := tsx.Unreparse(owner.Initializer()); functionWithBody(initializer) {
			return initializer
		}
	}
	return nil
}

// lastIndexOfNewline is text.lastIndexOf('\n', from), with JavaScript's clamping of from.
func lastIndexOfNewline(text string, from int) int {
	if from < 0 {
		from = 0
	}
	if from >= len(text) {
		from = len(text) - 1
	}
	if from < 0 {
		return -1
	}
	return strings.LastIndexByte(text[:from+1], '\n')
}

// indexOfNewline is text.indexOf('\n', from).
func indexOfNewline(text string, from int) int {
	if from < 0 {
		from = 0
	}
	if from > len(text) {
		return -1
	}
	index := strings.IndexByte(text[from:], '\n')
	if index < 0 {
		return -1
	}
	return from + index
}

func lineStart(text string, offset int) int { return lastIndexOfNewline(text, offset-1) + 1 }

// lineEnd is the offset of the line break (or the end of the text) after offset.
func lineEnd(text string, offset int) int {
	index := indexOfNewline(text, offset)
	if index == -1 {
		return len(text)
	}
	if index > 0 && text[index-1] == '\r' {
		return index - 1
	}
	return index
}

// nextLineStart is the offset of the first character on the line after the one holding offset.
func nextLineStart(text string, offset int) int {
	index := indexOfNewline(text, offset)
	if index == -1 {
		return len(text)
	}
	return index + 1
}

// leadingIndentation is /^[ \t]*/.exec(text)[0].
func leadingIndentation(text string) string {
	end := 0
	for end < len(text) && (text[end] == ' ' || text[end] == '\t') {
		end++
	}
	return text[:end]
}

func indentationAt(text string, offset int) string {
	return leadingIndentation(text[min(lineStart(text, offset), len(text)):])
}

func newlineOf(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func blank(text string) bool { return jskit.Trim(text) == "" }

// slice is text.slice(start, end) with byte offsets, clamped as JavaScript clamps.
func slice(text string, from int, to int) string {
	from = min(max(from, 0), len(text))
	to = min(max(to, 0), len(text))
	if from >= to {
		return ""
	}
	return text[from:to]
}

// nameUsed: name appears anywhere under node as an identifier or private name.
func nameUsed(node *ast.Node, name string) bool {
	var visit func(current *ast.Node) bool
	visit = func(current *ast.Node) bool {
		if (ast.IsIdentifier(current) || ast.IsPrivateIdentifier(current)) && current.Text() == name {
			return true
		}
		return someChild(current, visit)
	}
	return visit(node)
}

// ownsLines: node is alone on its lines.
func ownsLines(node *ast.Node) bool {
	text := sourceOf(node).Text()
	nodeStart := start(node)
	return blank(slice(text, lineStart(text, nodeStart), nodeStart)) && blank(slice(text, node.End(), lineEnd(text, node.End())))
}

// hasComments: a comment inside node that TypeScript's getLeadingCommentRanges reports for one of the node's
// children or tokens (see collectsComment): rewrites that rebuild the node's text from its parts would drop it.
func hasComments(node *ast.Node) bool {
	text := sourceOf(node).Text()
	nodeStart := start(node)
	// The gaps between child nodes hold only punctuation and keyword tokens with their trivia, so every comment start
	// there is real; a leaf's own text (a literal) is never scanned.
	var visit func(current *ast.Node) bool
	visit = func(current *ast.Node) bool {
		cursor := current.Pos()
		found := false
		scanGap := func(end int) {
			for !found && cursor < end {
				if cursor > nodeStart && collectsComment(text, cursor) {
					found = true
					return
				}
				cursor = skipTriviaAndToken(text, cursor, end)
			}
		}
		leaf := true
		someChild(current, func(child *ast.Node) bool {
			leaf = false
			scanGap(child.Pos())
			if found {
				return true
			}
			if visit(child) {
				found = true
				return true
			}
			cursor = child.End()
			return false
		})
		if found {
			return true
		}
		if leaf {
			if current.Pos() > nodeStart && collectsComment(text, current.Pos()) {
				return true
			}
			// An empty block, object or array and a bare `return` have no child nodes, but do have tokens of their own.
			if current.Kind <= ast.KindLastToken {
				return false
			}
		}
		scanGap(current.End())
		return found
	}
	return visit(node)
}

// collectsComment is getLeadingCommentRanges(text, pos).length > 0 for pos > 0: comments before the first line break
// belong to the previous token, so only a comment after a line break counts.
func collectsComment(text string, pos int) bool {
	for range scanner.GetLeadingCommentRanges(nil, text, pos) {
		return true
	}
	return false
}

func nextToken(text string, offset int) (ast.Kind, int) {
	scan := scanner.NewScanner()
	scan.SetText(text[offset:])
	scan.SetSkipTrivia(true)
	kind := scan.Scan()
	return kind, offset + scan.TokenStart()
}

// skipTriviaAndToken moves past the trivia at offset and the token after it, inside a gap that holds no node.
func skipTriviaAndToken(text string, offset int, end int) int {
	offset = scanner.SkipTrivia(text, offset)
	if offset >= end {
		return end
	}
	// A token runs to the next trivia; adjacent punctuation tokens with no trivia between them have no leading
	// comments, so they may be skipped together.
	for offset < end {
		character, size := utf8.DecodeRuneInString(text[offset:])
		if jskit.IsWhitespace(character) || (character == '/' && offset+1 < len(text) && (text[offset+1] == '/' || text[offset+1] == '*')) {
			break
		}
		offset += size
	}
	return offset
}

// hasMultilineLiteral: template text and multiline strings keep their indentation as part of their value.
func hasMultilineLiteral(node *ast.Node) bool {
	var visit func(current *ast.Node) bool
	visit = func(current *ast.Node) bool {
		switch current.Kind {
		case ast.KindTemplateHead, ast.KindTemplateMiddle, ast.KindTemplateTail, ast.KindNoSubstitutionTemplateLiteral,
			ast.KindStringLiteral, ast.KindJsxText:
			if strings.Contains(text(current), "\n") {
				return true
			}
		}
		return someChild(current, visit)
	}
	return visit(node)
}

// dedentLines removes one indentation step from each line; false when a non-blank line is not indented that far.
func dedentLines(lines string, step string) (string, bool) {
	parts := strings.Split(lines, "\n")
	for index, line := range parts {
		switch {
		case blank(line):
			parts[index] = strings.TrimLeft(line, " \t")
		case strings.HasPrefix(line, step):
			parts[index] = line[len(step):]
		default:
			return "", false
		}
	}
	return strings.Join(parts, "\n"), true
}

// blockBodyLines is the text of a block body with what is needed to move it.
type blockBodyLines struct {
	lines          string
	step           string
	closeLineStart int
}

// blockBody: the block's statements as whole lines, with the indentation step beyond outerIndentation. False unless
// the braces sit alone at the ends of their lines.
func blockBody(block *ast.Node, outerIndentation string) (blockBodyLines, bool) {
	text := sourceOf(block).Text()
	open := start(block)
	closeBrace := block.End() - 1
	statements := tsx.Statements(block)
	if len(statements) == 0 || !blank(slice(text, open+1, lineEnd(text, open))) {
		return blockBodyLines{}, false
	}
	if !blank(slice(text, lineStart(text, closeBrace), closeBrace)) {
		return blockBodyLines{}, false
	}
	indentation := indentationAt(text, start(statements[0]))
	if !strings.HasPrefix(indentation, outerIndentation) || indentation == outerIndentation {
		return blockBodyLines{}, false
	}
	return blockBodyLines{
		lines:          slice(text, nextLineStart(text, open), lineStart(text, closeBrace)),
		step:           indentation[len(outerIndentation):],
		closeLineStart: lineStart(text, closeBrace),
	}, true
}

func operatorKind(node *ast.Node) ast.Kind { return node.AsBinaryExpression().OperatorToken.Kind }

// logicalOperand: the expression as an operand of `&&` or `||`, parenthesized when it binds more loosely or cannot
// mix with them.
func logicalOperand(expression *ast.Node) string {
	expressionText := text(expression)
	loose := false
	switch expression.Kind {
	case ast.KindBinaryExpression:
		operator := operatorKind(expression)
		loose = operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken || operator == ast.KindCommaToken ||
			ast.IsAssignmentOperator(operator)
	case ast.KindConditionalExpression, ast.KindArrowFunction, ast.KindYieldExpression:
		loose = true
	}
	if loose {
		return "(" + expressionText + ")"
	}
	return expressionText
}

// reliesOnLineBreaks: flattening a callback can merge statements or change the value of a bare return.
func reliesOnLineBreaks(node *ast.Node) bool {
	if node.Kind == ast.KindBlock {
		for _, statement := range tsx.Statements(node) {
			if !strings.HasSuffix(text(statement), ";") {
				return strings.Contains(text(node), "\n")
			}
		}
	}
	return someChild(node, reliesOnLineBreaks)
}

// singleLine is the expression's text on one line, for joining conditions; false when it cannot be joined.
func singleLine(expressionText string, node *ast.Node) (string, bool) {
	if !strings.Contains(expressionText, "\n") {
		return expressionText, true
	}
	if hasComments(node) || hasMultilineLiteral(node) || reliesOnLineBreaks(node) {
		return "", false
	}
	joined := joinOpeningBrackets(expressionText)
	joined = joinOpeningBraces(joined)
	return joinGaps(joined), true
}

// isSpaceExceptNewline is JavaScript's [^\S\n].
func isSpaceExceptNewline(character rune) bool {
	return character != '\n' && jskit.IsWhitespace(character)
}

// skipSpaces returns the offset after a run of characters accepted by test.
func skipSpaces(text string, offset int, test func(rune) bool) int {
	for offset < len(text) {
		character, size := utf8.DecodeRuneInString(text[offset:])
		if !test(character) {
			break
		}
		offset += size
	}
	return offset
}

// joinOpeningBrackets is text.replaceAll(/([([])[^\S\n]*\n\s*/g, '$1').
func joinOpeningBrackets(text string) string {
	var out strings.Builder
	for index := 0; index < len(text); {
		character := text[index]
		if character == '(' || character == '[' {
			after := skipSpaces(text, index+1, isSpaceExceptNewline)
			if after < len(text) && text[after] == '\n' {
				out.WriteByte(character)
				index = skipSpaces(text, after+1, jskit.IsWhitespace)
				continue
			}
		}
		out.WriteByte(character)
		index++
	}
	return out.String()
}

// joinOpeningBraces is text.replaceAll(/\{[^\S\n]*\n\s*/g, '{ ').
func joinOpeningBraces(text string) string {
	var out strings.Builder
	for index := 0; index < len(text); {
		if text[index] == '{' {
			after := skipSpaces(text, index+1, isSpaceExceptNewline)
			if after < len(text) && text[after] == '\n' {
				out.WriteString("{ ")
				index = skipSpaces(text, after+1, jskit.IsWhitespace)
				continue
			}
		}
		out.WriteByte(text[index])
		index++
	}
	return out.String()
}

// joinGaps is the /,?\s+/g replacement of singleLine: a gap holding a line break becomes one space, a comma and a
// space, or nothing before a closing bracket.
func joinGaps(text string) string {
	var out strings.Builder
	for index := 0; index < len(text); {
		gapStart := index
		comma := text[index] == ','
		spaces := index
		if comma {
			spaces++
		}
		gapEnd := skipSpaces(text, spaces, jskit.IsWhitespace)
		if gapEnd == spaces {
			// No whitespace: a lone comma or any other character stays.
			out.WriteByte(text[index])
			index++
			continue
		}
		gap := text[gapStart:gapEnd]
		index = gapEnd
		if !strings.Contains(gap, "\n") {
			out.WriteString(gap)
			continue
		}
		var closing byte
		if gapEnd < len(text) {
			closing = text[gapEnd]
		}
		if comma && closing == ']' {
			previous := gapStart - 1
			for previous >= 0 && isWhitespaceByteAt(text, previous) {
				previous--
			}
			if previous >= 0 && (text[previous] == '[' || text[previous] == ',') {
				out.WriteString(", ")
				continue
			}
		}
		switch {
		case closing == ')' || closing == ']':
		case closing == '}':
			out.WriteByte(' ')
		case comma:
			out.WriteString(", ")
		default:
			out.WriteByte(' ')
		}
	}
	return out.String()
}

// isWhitespaceByteAt is /\s/.test(source[index]) for one UTF-16 unit; a byte inside a multi-byte character steps
// back to its start.
func isWhitespaceByteAt(text string, index int) bool {
	if text[index] < utf8.RuneSelf {
		return jskit.IsWhitespace(rune(text[index]))
	}
	for index > 0 && !utf8.RuneStart(text[index]) {
		index--
	}
	character, _ := utf8.DecodeRuneInString(text[index:])
	return character < 0x10000 && jskit.IsWhitespace(character)
}

// withoutParentheses also passes the cast typescript-go puts inside the parentheses of `/** @type {T} */ (value)`,
// which TypeScript does not have.
func withoutParentheses(expression *ast.Node) *ast.Node {
	for expression.Kind == ast.KindParenthesizedExpression {
		expression = tsx.Unreparse(expression.Expression())
	}
	return expression
}

// logicalOperator is '&&' or '||' for those binary expressions, "" otherwise.
func logicalOperator(expression *ast.Node) string {
	if expression.Kind != ast.KindBinaryExpression {
		return ""
	}
	switch operatorKind(expression) {
	case ast.KindAmpersandAmpersandToken:
		return "&&"
	case ast.KindBarBarToken:
		return "||"
	}
	return ""
}

// joinOperator is the top-level operator that decides whether the expression needs parentheses in an `&&` or `||`
// chain.
func joinOperator(expression *ast.Node) string {
	if operator := logicalOperator(expression); operator != "" {
		return operator
	}
	if strings.HasPrefix(logicalOperand(expression), "(") {
		return "loose"
	}
	return ""
}

// clauseCount is the number of `&&` and `||` operands, through parentheses and negations.
func clauseCount(expression *ast.Node) int {
	bare := withoutParentheses(expression)
	if logicalOperator(bare) != "" {
		binary := bare.AsBinaryExpression()
		return clauseCount(binary.Left) + clauseCount(binary.Right)
	}
	if bare.Kind == ast.KindPrefixUnaryExpression && bare.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return clauseCount(bare.AsPrefixUnaryExpression().Operand)
	}
	return 1
}

const (
	maxConditionLineLength = 100
	maxConditionClauses    = 3
)

func readableCondition(line string, clauses int) bool {
	return jskit.Length(line) <= maxConditionLineLength && clauses <= maxConditionClauses
}

// negationText is the text of a negated condition and the operator at its top level.
type negationText struct {
	text     string
	operator string
}

func joinOperands(parts []negationText, operator string) string {
	texts := make([]string, len(parts))
	for index, part := range parts {
		if part.operator != "" && part.operator != operator {
			texts[index] = "(" + part.text + ")"
		} else {
			texts[index] = part.text
		}
	}
	return strings.Join(texts, " "+operator+" ")
}

// negation of the expression; `&&` and `||` chains negate operand by operand (De Morgan).
func negation(expression *ast.Node) negationText {
	bare := withoutParentheses(expression)
	if operator := logicalOperator(bare); operator != "" {
		flipped := "&&"
		if operator == "&&" {
			flipped = "||"
		}
		binary := bare.AsBinaryExpression()
		return negationText{text: joinOperands([]negationText{negation(binary.Left), negation(binary.Right)}, flipped), operator: flipped}
	}
	if bare.Kind == ast.KindPrefixUnaryExpression && bare.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		operand := withoutParentheses(bare.AsPrefixUnaryExpression().Operand)
		return negationText{text: text(operand), operator: joinOperator(operand)}
	}
	return negationText{text: negatedTerm(bare)}
}

func negateCondition(expression *ast.Node) string { return negation(expression).text }

var comparisonInverses = map[ast.Kind]string{
	ast.KindEqualsEqualsEqualsToken:      "!==",
	ast.KindExclamationEqualsEqualsToken: "===",
	ast.KindEqualsEqualsToken:            "!=",
	ast.KindExclamationEqualsToken:       "==",
}

func negatedTerm(expression *ast.Node) string {
	expressionText := text(expression)
	if expression.Kind == ast.KindBinaryExpression {
		operator := expression.AsBinaryExpression().OperatorToken
		if inverse, ok := comparisonInverses[operator.Kind]; ok {
			expressionStart := start(expression)
			return expressionText[:start(operator)-expressionStart] + inverse + expressionText[operator.End()-expressionStart:]
		}
	}
	switch expression.Kind {
	case ast.KindIdentifier, ast.KindPropertyAccessExpression, ast.KindElementAccessExpression, ast.KindCallExpression,
		ast.KindParenthesizedExpression:
		return "!" + expressionText
	}
	return "!(" + expressionText + ")"
}

func addBindingNames(name *ast.Node, names []string) []string {
	if ast.IsIdentifier(name) {
		return append(names, name.Text())
	}
	for _, element := range name.Elements() {
		// An array pattern's hole (`[, second]`) is a binding element without a name.
		if elementName := element.Name(); elementName != nil {
			names = addBindingNames(elementName, names)
		}
	}
	return names
}

func declarationsOf(statement *ast.Node) []*ast.Node {
	return statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
}

// blockScopedNames: names declared directly among statements with block scope.
func blockScopedNames(statements []*ast.Node) []string {
	var names []string
	for _, statement := range statements {
		switch statement.Kind {
		case ast.KindVariableStatement:
			for _, declaration := range declarationsOf(statement) {
				names = addBindingNames(declaration.Name(), names)
			}
		case ast.KindClassDeclaration, ast.KindEnumDeclaration, ast.KindInterfaceDeclaration, ast.KindTypeAliasDeclaration:
			if statement.Name() != nil {
				names = append(names, statement.Name().Text())
			}
		}
	}
	return names
}

// canHoist: moving statements out into the scope of container must not shadow or clash with any name used there
// outside moved.
func canHoist(statements []*ast.Node, container *ast.Node, moved *ast.Node) bool {
	for _, statement := range statements {
		if statement.Kind == ast.KindFunctionDeclaration || statement.Kind == ast.KindLabeledStatement {
			return false
		}
	}
	names := blockScopedNames(statements)
	if len(names) == 0 {
		return true
	}
	outside := map[string]bool{}
	var collect func(node *ast.Node)
	collect = func(node *ast.Node) {
		if node == moved {
			return
		}
		if ast.IsIdentifier(node) {
			outside[node.Text()] = true
		}
		forEachChild(node, collect)
	}
	collect(container)
	for _, name := range names {
		if outside[name] {
			return false
		}
	}
	return true
}
