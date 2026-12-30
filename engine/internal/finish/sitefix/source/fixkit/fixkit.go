// Package fixkit holds the syntax helpers every source site-fix builder shares. Edits are byte offsets into the file
// text (sitefix.Edit).
package fixkit

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var referenceChecks = perfmisc.CreateReferenceChecks()

// IsPlainReference is an identifier, `this`, or a non-optional property access chain of them.
func IsPlainReference(node *ast.Node) bool { return referenceChecks.IsPlainReference(node) }

// MentionsIdentifier reports whether an identifier with this text appears anywhere under node.
func MentionsIdentifier(node *ast.Node, name string) bool {
	return referenceChecks.MentionsIdentifier(node, name)
}

// Start is node.getStart().
func Start(source *ast.SourceFile, node *ast.Node) int { return sitefix.Start(source, node) }

// TextOf is node.getText().
func TextOf(source *ast.SourceFile, node *ast.Node) string {
	return source.Text()[Start(source, node):node.End()]
}

// ReplaceNode replaces the node from its first token.
func ReplaceNode(source *ast.SourceFile, node *ast.Node, text string) sitefix.Edit {
	return sitefix.Edit{Start: Start(source, node), End: node.End(), NewText: text}
}

// Ancestor is ast-helpers ancestor: the node itself or the nearest ancestor that matches.
func Ancestor(node *ast.Node, predicate func(*ast.Node) bool) *ast.Node {
	return tsx.FindAncestor(node, predicate)
}

// UnwrapExpression is ast-semantics unwrapExpression: without parentheses, `as`, `satisfies`, `!` and `<T>x`.
func UnwrapExpression(expression *ast.Node) *ast.Node { return sharedmisc.UnwrapExpression(expression) }

// EditableOptionsLiteral is the object literal expression evaluates to, unless a satisfies wrapper would make adding a
// property violate its excess-property check.
func EditableOptionsLiteral(expression *ast.Node) *ast.Node {
	literal := UnwrapExpression(expression)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	for current := literal; current != nil; current = tsx.Parent(current) {
		if ast.IsSatisfiesExpression(current) {
			return nil
		}
		if current == expression {
			return literal
		}
	}
	return nil
}

// CalleeCall is the innermost call whose callee (`find`, `repo.find`) contains node.
func CalleeCall(node *ast.Node) *ast.Node {
	isCall := func(current *ast.Node) bool { return ast.IsCallExpression(current) }
	for call := Ancestor(node, isCall); call != nil; call = Ancestor(tsx.Parent(call), isCall) {
		callee := call.Expression()
		if Ancestor(node, func(current *ast.Node) bool { return current == callee }) != nil {
			return call
		}
	}
	return nil
}

// IsStatementList is a block, source file, module block or case/default clause.
func IsStatementList(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindBlock, ast.KindSourceFile, ast.KindModuleBlock, ast.KindCaseClause, ast.KindDefaultClause:
		return true
	}
	return false
}

// EnclosingStatement is the nearest statement whose parent is a block or the source file.
func EnclosingStatement(node *ast.Node) *ast.Node {
	return Ancestor(node, func(current *ast.Node) bool {
		parent := tsx.Parent(current)
		return ast.IsStatement(current) && parent != nil && (ast.IsBlock(parent) || ast.IsSourceFile(parent))
	})
}

// LineStart is the offset of the line holding offset.
func LineStart(text string, offset int) int {
	if offset <= 0 {
		return 0
	}
	return strings.LastIndexByte(text[:offset], '\n') + 1
}

// IndentationAt is the spaces and tabs that start the line holding offset.
func IndentationAt(text string, offset int) string {
	from := LineStart(text, offset)
	end := from
	for end < len(text) && (text[end] == ' ' || text[end] == '\t') {
		end++
	}
	return text[from:end]
}

// InsertLinesBefore inserts whole lines before the line that holds node, matching that line's indentation.
func InsertLinesBefore(source *ast.SourceFile, node *ast.Node, lines []string) sitefix.Edit {
	text := source.Text()
	at := LineStart(text, Start(source, node))
	indentation := IndentationAt(text, at)
	var inserted strings.Builder
	for _, line := range lines {
		inserted.WriteString(indentation + line + "\n")
	}
	return sitefix.Edit{Start: at, End: at, NewText: inserted.String()}
}

// IsLoopKind is a for, for-of, for-in, while or do statement kind.
func IsLoopKind(kind ast.Kind) bool {
	switch kind {
	case ast.KindForOfStatement, ast.KindForInStatement, ast.KindForStatement, ast.KindWhileStatement, ast.KindDoStatement:
		return true
	}
	return false
}

var iteratingMethods = jskit.NewSet("map", "forEach", "filter", "some", "every", "find", "findIndex", "flatMap",
	"reduce")

// Iteration is a loop statement (Callback nil), or the call of an array-iteration callback.
type Iteration struct {
	Node     *ast.Node
	Callback *ast.Node
	Method   string
}

// IsCallback is `kind === 'callback'`.
func (iteration *Iteration) IsCallback() bool { return iteration.Callback != nil }

// EnclosingIteration is the nearest loop statement or array-iteration callback around node, inside the same function.
func EnclosingIteration(node *ast.Node) *Iteration {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if IsLoopKind(current.Kind) {
			return &Iteration{Node: current}
		}
		if ast.IsFunctionLike(current) {
			return callbackIteration(current)
		}
	}
	return nil
}

// callbackIteration is the array iteration fn is the callback of, or nil.
func callbackIteration(fn *ast.Node) *Iteration {
	call := tsx.Parent(fn)
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	arguments := call.Arguments()
	callee := call.Expression()
	if len(arguments) == 0 || arguments[0] != fn || !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.AsPropertyAccessExpression().Name().Text()
	if !iteratingMethods.Has(method) {
		return nil
	}
	return &Iteration{Node: call, Callback: fn, Method: method}
}

// NameTaken is true when an identifier with this text appears anywhere in the file, so a new binding with that name
// could shadow or clash.
func NameTaken(source *ast.SourceFile, name string) bool {
	// Most candidate names appear nowhere in the text, which saves the walk; only an escape (`\u0061`) spells one differently.
	text := source.Text()
	if !strings.Contains(text, name) && !strings.Contains(text, `\u`) {
		return false
	}
	return MentionsIdentifier(source.AsNode(), name)
}

// FreshName is base, or base with the first free numeric suffix below 100; false when all are taken.
func FreshName(source *ast.SourceFile, base string, reserved *jskit.Set[string]) (string, bool) {
	unavailable := func(name string) bool {
		return (reserved != nil && reserved.Has(name)) || NameTaken(source, name)
	}
	if !unavailable(base) {
		return base, true
	}
	for suffix := 2; suffix < 100; suffix++ {
		if name := base + strconv.Itoa(suffix); !unavailable(name) {
			return name, true
		}
	}
	return "", false
}

// SpansLines is whether text[from:to] holds a newline (an empty or reversed range holds none, as slice does).
func SpansLines(text string, from int, to int) bool {
	return from < to && strings.Contains(text[from:to], "\n")
}

// AddProperty adds property to an object literal, on its own line when the literal is already multi-line.
func AddProperty(source *ast.SourceFile, literal *ast.Node, property string) sitefix.Edit {
	text := source.Text()
	properties := literal.AsObjectLiteralExpression().Properties
	if len(properties.Nodes) == 0 {
		start := Start(source, literal)
		if !HasCommentBetween(text, start, literal.End()) {
			return sitefix.Edit{Start: start, End: literal.End(), NewText: "{ " + property + " }"}
		}
		// An otherwise empty options object may still contain notes or commented-out options.
		closeBrace := literal.End() - 1
		if row := LineStart(text, closeBrace); row > start && jskit.Trim(text[row:closeBrace]) == "" {
			return sitefix.Edit{Start: row, End: row, NewText: IndentationAt(text, closeBrace) + "  " + property + "\n"}
		}
		endComment := start + len(strings.TrimRight(text[start:closeBrace], " \t"))
		return sitefix.Edit{Start: endComment, End: closeBrace, NewText: " " + property + " "}
	}
	last := properties.Nodes[len(properties.Nodes)-1]
	trailingComma := properties.HasTrailingComma()
	commaEnd := properties.End()
	if SpansLines(text, Start(source, literal), Start(source, last)) {
		lineText := "\n" + IndentationAt(text, Start(source, last)) + property
		if trailingComma {
			return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: lineText + ","}
		}
		return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: "," + lineText}
	}
	if trailingComma {
		return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: " " + property + ","}
	}
	return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: ", " + property}
}

// AddOptionsArgument appends `{ property }` as a new last argument.
func AddOptionsArgument(source *ast.SourceFile, call *ast.Node, property string) sitefix.Edit {
	text := source.Text()
	options := "{ " + property + " }"
	arguments := call.ArgumentList()
	if arguments == nil || len(arguments.Nodes) == 0 {
		at := call.Expression().End()
		if arguments != nil {
			at = arguments.Pos()
		}
		return sitefix.Edit{Start: at, End: at, NewText: options}
	}
	last := arguments.Nodes[len(arguments.Nodes)-1]
	trailingComma := arguments.HasTrailingComma()
	commaEnd := arguments.End()
	if SpansLines(text, call.Expression().End(), Start(source, last)) {
		lineText := "\n" + IndentationAt(text, Start(source, last)) + options
		if trailingComma {
			return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: lineText + ","}
		}
		return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: "," + lineText}
	}
	if trailingComma {
		return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: " " + options + ","}
	}
	return sitefix.Edit{Start: commaEnd, End: commaEnd, NewText: ", " + options}
}

// HasMultilineTemplate reports whether a template literal that spans lines overlaps start..end.
func HasMultilineTemplate(source *ast.SourceFile, start int, end int) bool {
	found := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if found || child.End() <= start || Start(source, child) >= end {
			return
		}
		isTemplate := ast.IsTemplateExpression(child) || ast.IsNoSubstitutionTemplateLiteral(child)
		if isTemplate && strings.Contains(TextOf(source, child), "\n") {
			found = true
		} else {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(source.AsNode())
	return found
}

// RequireReview wraps a builder so the fixes it returns wait for individual review: reason leads the note. appliesTo,
// when not nil, limits the review to the variants that change behaviour.
func RequireReview(reason string, builder sitefix.Builder, appliesTo func(*sitefix.Result) bool) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result {
		fix := builder(input)
		if fix == nil || (appliesTo != nil && !appliesTo(fix)) {
			return fix
		}
		reviewed := *fix
		reviewed.RequiresReview = true
		if fix.Note != "" {
			reviewed.Note = reason + " " + fix.Note
		} else {
			reviewed.Note = reason
		}
		return &reviewed
	}
}

// HasCommentBetween reports whether text[from:to] holds a comment, which a whole-loop rewrite would silently drop.
func HasCommentBetween(text string, from int, to int) bool {
	scan := scanner.NewScanner()
	scan.SetSkipTrivia(false)
	scan.SetScriptTarget(core.ScriptTargetLatest)
	scan.SetLanguageVariant(core.LanguageVariantStandard)
	scan.SetText(jsSlice(text, from, to))
	// Open braces inside each `${...}` substitution still open; the scanner alone cannot tell the brace that resumes
	// a template from one that closes a block.
	var substitutionBraces []int
	previous := ast.KindUnknown
	hasPrevious := false
	for {
		token := scan.Scan()
		switch {
		case token == ast.KindEndOfFile:
			return false
		case token == ast.KindSingleLineCommentTrivia || token == ast.KindMultiLineCommentTrivia:
			return true
		case token == ast.KindCloseBraceToken && len(substitutionBraces) > 0 && substitutionBraces[len(substitutionBraces)-1] == 0:
			token = scan.ReScanTemplateToken(false)
		case (token == ast.KindSlashToken || token == ast.KindSlashEqualsToken) && StartsRegex(previous, hasPrevious):
			token = scan.ReScanSlashToken()
		}
		depth := len(substitutionBraces) - 1
		switch {
		case token == ast.KindTemplateHead:
			substitutionBraces = append(substitutionBraces, 0)
		case token == ast.KindTemplateTail:
			if depth >= 0 {
				substitutionBraces = substitutionBraces[:depth]
			}
		case depth < 0:
		case token == ast.KindOpenBraceToken:
			substitutionBraces[depth]++
		case token == ast.KindCloseBraceToken:
			substitutionBraces[depth]--
		}
		if token != ast.KindWhitespaceTrivia && token != ast.KindNewLineTrivia {
			previous, hasPrevious = token, true
		}
	}
}

// jsSlice is String.prototype.slice on byte offsets: negative and out-of-range bounds clamp, a reversed range is empty.
func jsSlice(text string, from int, to int) string {
	from, to = clamp(from, len(text)), clamp(to, len(text))
	if from >= to {
		return ""
	}
	return text[from:to]
}

func clamp(offset int, length int) int {
	if offset < 0 {
		offset += length
		if offset < 0 {
			return 0
		}
	}
	return min(offset, length)
}

var valueEndTokens = map[ast.Kind]bool{
	ast.KindIdentifier: true, ast.KindPrivateIdentifier: true, ast.KindNumericLiteral: true, ast.KindBigIntLiteral: true,
	ast.KindStringLiteral: true, ast.KindRegularExpressionLiteral: true, ast.KindNoSubstitutionTemplateLiteral: true,
	ast.KindTemplateTail: true, ast.KindCloseParenToken: true, ast.KindCloseBracketToken: true,
	ast.KindCloseBraceToken: true, ast.KindPlusPlusToken: true, ast.KindMinusMinusToken: true, ast.KindThisKeyword: true,
	ast.KindSuperKeyword: true, ast.KindTrueKeyword: true, ast.KindFalseKeyword: true, ast.KindNullKeyword: true,
}

// StartsRegex: after anything but a value a slash starts a regular expression; contextual keywords such as `of`
// are ordinary names in expressions.
func StartsRegex(previous ast.Kind, hasPrevious bool) bool {
	if !hasPrevious {
		return true
	}
	contextual := previous > ast.KindLastFutureReservedWord && previous <= ast.KindLastKeyword
	return !contextual && !valueEndTokens[previous]
}

var importPreambleRe = jsre.MustCompile(`^(?:\uFEFF)?(?:#![^\r\n]*(?:\r\n|\n|\r))?`, "")

// EndOfLineComments skips a comment after a statement on its line, such as a lint directive: it belongs to that
// statement, so an insertion goes after it.
func EndOfLineComments(text string, statementEnd int) int {
	end := statementEnd
	for comment := range scanner.GetTrailingCommentRanges(&ast.NodeFactory{}, text, statementEnd) {
		end = comment.End()
	}
	return end
}

// NewImportInsertion places an import after the last import, else after the directive prologue, else after a byte order
// mark and a shebang line.
func NewImportInsertion(text string, source *ast.SourceFile, existingImports []*ast.Node, lines []string) sitefix.Edit {
	lineBreak := "\n"
	if strings.Contains(text, "\r\n") {
		lineBreak = "\r\n"
	}
	joined := strings.Join(lines, lineBreak)
	if len(existingImports) > 0 {
		last := existingImports[len(existingImports)-1]
		end := EndOfLineComments(text, last.End())
		return sitefix.Edit{Start: end, End: end, NewText: lineBreak + joined}
	}
	var lastDirective *ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsExpressionStatement(stmt) || !ast.IsStringLiteralLike(stmt.AsExpressionStatement().Expression) {
			break
		}
		lastDirective = stmt
	}
	if lastDirective != nil {
		end := EndOfLineComments(text, lastDirective.End())
		return sitefix.Edit{Start: end, End: end, NewText: lineBreak + joined}
	}
	start := 0
	// The preamble is over with the first line, and the pattern is run on that line alone: matching decodes all the
	// text it is given, which is the size of the file for every import a fix adds.
	if m := importPreambleRe.Exec(firstLine(text)); m != nil {
		start = m.End()
	}
	return sitefix.Edit{Start: start, End: start, NewText: joined + lineBreak}
}

// firstLine is the text up to its first line break, the break included.
func firstLine(text string) string {
	end := strings.IndexAny(text, "\r\n")
	if end < 0 {
		return text
	}
	if strings.HasPrefix(text[end:], "\r\n") {
		return text[:end+2]
	}
	return text[:end+1]
}

// WithoutPrismaComment is a schema line up to its `//` comment.
func WithoutPrismaComment(line string) string {
	if index := strings.Index(line, "//"); index >= 0 {
		return line[:index]
	}
	return line
}
