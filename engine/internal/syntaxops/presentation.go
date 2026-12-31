package syntaxops

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The syntax questions of fix presentation, for the style and Prettier steps. What a style is and which rows change are
// decided by the caller.

type formatSiblingsInput struct {
	File       string `json:"file"`
	Text       string `json:"text"`
	Formatted  string `json:"formatted"`
	RangeStart int    `json:"rangeStart"`
	RangeEnd   int    `json:"rangeEnd"`
}

// childrenOf lists what ts.forEachChild visits.
func childrenOf(node *ast.Node) []*ast.Node {
	var children []*ast.Node
	node.ForEachChild(func(child *ast.Node) bool {
		if !tsx.IsReparsed(child) {
			children = append(children, child)
		}
		return false
	})
	return children
}

type formatSide struct {
	source   *ast.SourceFile
	text     string
	children []*ast.Node
}

func (side formatSide) start(index int) int {
	return scanner.GetTokenPosOfNode(side.children[index], side.source, false)
}

// span is the whole lines from the first to the last of the siblings.
func (side formatSide) span(first, last int) (int, int) {
	lineStart := strings.LastIndexByte(side.text[:side.start(first)], '\n') + 1
	end := side.children[last].End()
	if newline := strings.IndexByte(side.text[end:], '\n'); newline >= 0 {
		return lineStart, end + newline
	}
	return lineStart, len(side.text)
}

// formattedSiblings swaps in only the formatted siblings that overlap the range: the innermost node holding the range
// has the same children in both texts. ok is false when the two parses do not line up.
func formattedSiblings(input formatSiblingsInput) (string, bool) {
	original, reformatted := parse(input.File, input.Text), parse(input.File, input.Formatted)
	rangeStart, rangeEnd := tsx.ByteOffset(input.Text, input.RangeStart), tsx.ByteOffset(input.Text, input.RangeEnd)
	holder, formattedHolder := original.AsNode(), reformatted.AsNode()
	for {
		children := childrenOf(holder)
		index := slices.IndexFunc(children, func(child *ast.Node) bool { return child.Pos() <= rangeStart && rangeEnd <= child.End() })
		if index < 0 {
			break
		}
		holder = children[index]
		if formattedHolder != nil {
			formatted := childrenOf(formattedHolder)
			formattedHolder = nil
			if index < len(formatted) {
				formattedHolder = formatted[index]
			}
		}
	}
	if formattedHolder == nil || formattedHolder.Kind != holder.Kind {
		return "", false
	}
	left := formatSide{original, input.Text, childrenOf(holder)}
	right := formatSide{reformatted, input.Formatted, childrenOf(formattedHolder)}
	if len(left.children) != len(right.children) ||
		!slices.EqualFunc(left.children, right.children, func(a, b *ast.Node) bool { return a.Kind == b.Kind }) {
		return "", false
	}
	first := slices.IndexFunc(left.children, func(child *ast.Node) bool { return child.End() >= rangeStart })
	last := len(left.children) - 1
	for last >= 0 && left.start(last) > rangeEnd {
		last--
	}
	if first < 0 || last < first {
		return "", false
	}
	// Siblings that share a line with the span are taken along, so both spans hold the same children.
	for widened := true; widened; {
		widened = false
		for _, side := range []formatSide{left, right} {
			start, end := side.span(first, last)
			if first > 0 && side.children[first-1].End() > start {
				first--
				widened = true
			}
			if last < len(side.children)-1 && side.start(last+1) < end {
				last++
				widened = true
			}
		}
	}
	keptStart, keptEnd := left.span(first, last)
	replacementStart, replacementEnd := right.span(first, last)
	spliced := input.Text[:keptStart] + input.Formatted[replacementStart:replacementEnd] + input.Text[keptEnd:]
	// Whole lines can hold more than the siblings, such as a `);` whose original row stays outside the span.
	if len(parse(input.File, spliced).Diagnostics()) > len(original.Diagnostics()) {
		return "", false
	}
	return spliced, true
}

func formatSiblings(input formatSiblingsInput) (any, error) {
	var result *string
	if spliced, ok := formattedSiblings(input); ok {
		result = &spliced
	}
	return map[string]any{"text": result}, nil
}

// Statements that end in a semicolon when the file writes them.
var semicolonStatements = map[ast.Kind]bool{
	ast.KindExpressionStatement: true, ast.KindVariableStatement: true, ast.KindReturnStatement: true,
	ast.KindThrowStatement: true, ast.KindBreakStatement: true, ast.KindContinueStatement: true,
	ast.KindDebuggerStatement: true, ast.KindImportDeclaration: true, ast.KindImportEqualsDeclaration: true,
	ast.KindExportDeclaration: true, ast.KindExportAssignment: true, ast.KindTypeAliasDeclaration: true,
}

// StyleStatement is a statement that ends in a semicolon when the file writes them.
type StyleStatement struct {
	End int `json:"end"`
	// What follows the statement, which decides whether its semicolon may be dropped.
	ClosesAfter   bool   `json:"closesAfter"`
	NewLineAfter  bool   `json:"newLineAfter"`
	NextCharacter string `json:"nextCharacter"`
}

// StyleString is a string literal outside a JSX attribute.
type StyleString struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// FileStyle is what a file's own style is read from. Rows are zero-based.
type FileStyle struct {
	SyntaxErrors  int              `json:"syntaxErrors"`
	LineCount     int              `json:"lineCount"`
	InsideText    []int            `json:"insideText"`
	NodeStartRows []int            `json:"nodeStartRows"`
	Statements    []StyleStatement `json:"statements"`
	Strings       []StyleString    `json:"strings"`
}

type fileStyleInput struct {
	File string `json:"file"`
	Text string `json:"text"`
}

type styleFacts struct {
	source     *ast.SourceFile
	offsets    utf16Offsets
	insideText map[int]bool
	nodeStarts map[int]bool
	statements []StyleStatement
	strings    []StyleString
	scan       *scanner.Scanner
}

func (facts *styleFacts) row(offset int) int { return tsx.ECMALine(facts.source, offset) }

// protect records the rows that start inside a string, template or comment, whose leading space belongs to that text.
func (facts *styleFacts) protect(start, end int) {
	lastRow := facts.row(end)
	for row := facts.row(start) + 1; row <= lastRow; row++ {
		facts.insideText[row] = true
	}
}

func (facts *styleFacts) statement(end int) StyleStatement {
	facts.scan.ResetPos(end)
	kind := facts.scan.Scan()
	statement := StyleStatement{
		End:          facts.offsets.at(end),
		ClosesAfter:  kind == ast.KindEndOfFile || kind == ast.KindCloseBraceToken,
		NewLineAfter: facts.scan.HasPrecedingLineBreak(),
	}
	if token := facts.scan.TokenText(); token != "" {
		first, _ := utf8.DecodeRuneInString(token)
		statement.NextCharacter = string(first)
	}
	return statement
}

func (facts *styleFacts) visit(node *ast.Node) bool {
	if tsx.IsReparsed(node) {
		return false
	}
	text := facts.source.Text()
	start := scanner.GetTokenPosOfNode(node, facts.source, false)
	facts.nodeStarts[start] = true
	for comment := range scanner.GetLeadingCommentRanges(nil, text, node.Pos()) {
		facts.protect(comment.Pos(), comment.End())
	}
	switch node.Kind {
	case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral, ast.KindTemplateExpression, ast.KindJsxText:
		facts.protect(start, node.End())
	}
	if semicolonStatements[node.Kind] {
		facts.statements = append(facts.statements, facts.statement(node.End()))
	}
	if node.Kind == ast.KindStringLiteral && (node.Parent == nil || node.Parent.Kind != ast.KindJsxAttribute) {
		facts.strings = append(facts.strings, StyleString{facts.offsets.at(start), facts.offsets.at(node.End())})
	}
	node.ForEachChild(facts.visit)
	return false
}

// fileStyle answers the nodes matchFileStyle samples.
func fileStyle(input fileStyleInput) (any, error) {
	return styleOf(input, utf16OffsetsOf(input.Text)), nil
}

func styleOf(input fileStyleInput, offsets utf16Offsets) FileStyle {
	source := parse(input.File, input.Text)
	facts := &styleFacts{
		source: source, offsets: offsets, insideText: map[int]bool{}, nodeStarts: map[int]bool{},
		statements: []StyleStatement{}, strings: []StyleString{}, scan: scanner.NewScanner(),
	}
	facts.scan.SetText(input.Text)
	facts.scan.SetSkipTrivia(true)
	facts.scan.SetLanguageVariant(source.LanguageVariant)
	source.AsNode().ForEachChild(facts.visit)
	insideText, nodeStartRows := []int{}, []int{}
	for row := range facts.insideText {
		insideText = append(insideText, row)
	}
	slices.Sort(insideText)
	for row, lineStart := range source.ECMALineMap() {
		position := int(lineStart)
		for position < len(input.Text) && (input.Text[position] == ' ' || input.Text[position] == '\t') {
			position++
		}
		if facts.nodeStarts[position] {
			nodeStartRows = append(nodeStartRows, row)
		}
	}
	return FileStyle{len(source.Diagnostics()), len(source.ECMALineMap()), insideText, nodeStartRows, facts.statements, facts.strings}
}
