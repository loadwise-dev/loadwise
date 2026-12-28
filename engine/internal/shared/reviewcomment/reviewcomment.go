// Package reviewcomment reads the `loadwise-reviewed <rule-id> -- <reason>` comments of a JavaScript or TypeScript
// file or a template, for the checkers that honour them and the reports that audit and suggest them.
package reviewcomment

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/astnav"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Marker is the word every review comment starts with. A text without it needs no syntax tree.
const Marker = "loadwise-reviewed"

var directive = jsre.MustCompile(`^[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S[^\r\n]*)$`, "")

// Place is where a comment stands, which decides the forms that work there.
type Place int

const (
	// Statement is ordinary code: a `//` comment on its own line.
	Statement Place = iota
	// Children is a JSX expression container that holds nothing but comments.
	Children
	// Tag is between the attributes of a JSX opening tag.
	Tag
	// Text is JSX text that looks like a comment. It is shown to users and reviews nothing.
	Text
	// Markup is a Vue, Svelte, Astro or HTML template: a `<!-- -->` comment on one line.
	Markup
)

// Suggest writes a review comment with the given words in a form that works at the place.
func (place Place) Suggest(words string) string {
	switch place {
	case Children, Text:
		return "{/* " + Marker + " " + words + " */}"
	case Markup:
		return "<!-- " + Marker + " " + words + " -->"
	case Tag:
		return "/* " + Marker + " " + words + " */"
	}
	return "// " + Marker + " " + words
}

// Comment is one comment that starts with the marker. Lines are 1-based.
type Comment struct {
	// RuleID and Reason are empty when the words do not form a directive.
	RuleID, Reason string
	// Words is the comment's text from the marker on.
	Words string
	Line  int
	Place Place
	// next is the line below the comment. own is the line of the element it stands in or beside: the start of the opening
	// tag around it, or a template comment's own line. 0 for none.
	next, own int
}

// Dismisses reports whether the comment covers a finding on the line.
func (comment Comment) Dismisses(line int) bool {
	return line > 0 && (line == comment.next || line == comment.own)
}

// AtFileTop reports whether the comment is line 1 itself, where it also covers a finding about the whole file.
func (comment Comment) AtFileTop() bool { return comment.Line == 1 && comment.next == 2 }

// In lists the file's comments that start with the marker, malformed ones and JSX text included.
func In(source *ast.SourceFile) []Comment {
	text := source.Text()
	var comments []Comment
	for from := 0; ; {
		found := strings.Index(text[from:], Marker)
		if found < 0 {
			return comments
		}
		marker := from + found
		from = marker + len(Marker)
		if start := openerBefore(text, marker); start >= 0 {
			if comment, ok := commentAt(source, start, marker); ok {
				comments = append(comments, comment)
			}
		}
	}
}

func (comment *Comment) readDirective(content string) {
	if match := directive.Exec(content); match != nil {
		comment.RuleID, _ = match.Group(1)
		comment.Reason, _ = match.Group(2)
	}
}

// Directives lists the comments that review a rule, whether or not a finding is there.
func Directives(source *ast.SourceFile) []Comment { return OnlyDirectives(In(source)) }

// OnlyDirectives keeps the comments that review a rule.
func OnlyDirectives(comments []Comment) []Comment {
	var directives []Comment
	for _, comment := range comments {
		if comment.RuleID != "" && comment.Place != Text {
			directives = append(directives, comment)
		}
	}
	return directives
}

// BetweenChildren reports whether a line added above the given one would be JSX text, where only an expression
// container can hold a comment.
func BetweenChildren(source *ast.SourceFile, line int) bool {
	starts := source.ECMALineMap()
	if line < 2 || line > len(starts) {
		return false
	}
	return isJSXText(astnav.GetTokenAtPosition(source, int(starts[line-1])-1))
}

// openerBefore is the offset of the `//` or `/*` that only blanks (and the stars of a block comment) separate from the
// marker, or -1. It looks at the text alone, so the caller still has to ask the syntax tree.
func openerBefore(text string, marker int) int {
	before := text[:marker]
	if line := strings.TrimRight(before, "\t "); strings.HasSuffix(line, "//") {
		return len(line) - 2
	}
	block := strings.TrimRight(before, "\t\r\n *")
	if strings.HasSuffix(block, "/") && strings.HasPrefix(text[len(block):], "*") {
		return len(block) - 1
	}
	return -1
}

func commentAt(source *ast.SourceFile, start, marker int) (Comment, bool) {
	text := source.Text()
	comment := Comment{Line: tsx.ECMALine(source, marker) + 1}
	token := astnav.GetTokenAtPosition(source, start)
	if isJSXText(token) {
		comment.Place = Text
		words, _, _ := strings.Cut(text[marker:], "\n")
		comment.Words = jskit.TrimEnd(words)
		return comment, isBlank(text[lineStart(source, start):start])
	}
	found, leading, ok := commentRange(text, token.Pos(), start)
	if !ok {
		return comment, false
	}
	content := contentOf(text, found)
	comment.Words = strings.TrimLeft(content, "\t ")
	comment.readDirective(content)
	if container := commentContainer(token); container != nil {
		comment.Place = Children
		comment.next = lineBelow(source, tsx.Start(source, container), container.End())
		return comment, true
	}
	comment.next = lineBelow(source, found.Pos(), found.End())
	if tag := openingTagAround(source, token, start); tag != nil {
		comment.Place = Tag
		comment.own = tsx.ECMALine(source, tsx.Start(source, tag)) + 1
		return comment, true
	}
	return comment, leading && comment.next > 0 && found.Kind == ast.KindSingleLineCommentTrivia
}

// commentRange is the comment that starts at the offset in the trivia before a token, and whether it leads the token
// rather than trails the code before it.
func commentRange(text string, tokenPos, start int) (found ast.CommentRange, leading, ok bool) {
	for comment := range scanner.GetLeadingCommentRanges(nil, text, tokenPos) {
		if comment.Pos() == start {
			return comment, true, true
		}
	}
	for comment := range scanner.GetTrailingCommentRanges(nil, text, tokenPos) {
		if comment.Pos() == start {
			return comment, false, true
		}
	}
	return found, false, false
}

// contentOf is what a comment says. A block comment becomes one line, without the star that may start each line.
func contentOf(text string, comment ast.CommentRange) string {
	inner := text[comment.Pos()+2 : comment.End()]
	if comment.Kind == ast.KindSingleLineCommentTrivia {
		return jskit.TrimEnd(inner)
	}
	var words []string
	for _, line := range strings.Split(strings.TrimSuffix(inner, "*/"), "\n") {
		words = append(words, strings.Fields(strings.TrimLeft(line, "\t *"))...)
	}
	return " " + strings.Join(words, " ")
}

// commentContainer is the `{/* … */}` between JSX children whose closing brace is the token, else nil.
func commentContainer(token *ast.Node) *ast.Node {
	container := token.Parent
	if container == nil || container.Kind != ast.KindJsxExpression || container.Expression() != nil || container.Parent == nil {
		return nil
	}
	if owner := container.Parent.Kind; owner != ast.KindJsxElement && owner != ast.KindJsxFragment {
		return nil
	}
	return container
}

// openingTagAround is the opening tag whose own tokens include the given one, when the tag starts before the offset. A
// comment inside an attribute's `{…}` belongs to that expression instead.
func openingTagAround(source *ast.SourceFile, token *ast.Node, offset int) *ast.Node {
	node := token.Parent
	for node != nil && isAttributePart(node.Kind) {
		node = node.Parent
	}
	if node == nil || node.Kind != ast.KindJsxOpeningElement && node.Kind != ast.KindJsxSelfClosingElement ||
		tsx.Start(source, node) > offset {
		return nil
	}
	return node
}

func isAttributePart(kind ast.Kind) bool {
	switch kind {
	case ast.KindJsxAttribute, ast.KindJsxAttributes, ast.KindJsxSpreadAttribute, ast.KindJsxNamespacedName:
		return true
	}
	return false
}

func isJSXText(token *ast.Node) bool {
	return token != nil && (token.Kind == ast.KindJsxText || token.Kind == ast.KindJsxTextAllWhiteSpaces)
}

// lineBelow is the 1-based line below a comment that has its lines to itself, else 0.
func lineBelow(source *ast.SourceFile, start, end int) int {
	text, starts := source.Text(), source.ECMALineMap()
	next := tsx.ECMALine(source, end) + 1
	lineEnd := len(text)
	if next < len(starts) {
		lineEnd = int(starts[next])
	}
	if !isBlank(text[lineStart(source, start):start]) || jskit.TrimEnd(text[end:lineEnd]) != "" {
		return 0
	}
	return next + 1
}

func lineStart(source *ast.SourceFile, offset int) int {
	return int(source.ECMALineMap()[tsx.ECMALine(source, offset)])
}

func isBlank(text string) bool { return strings.Trim(text, "\t ") == "" }

// Covering is the directive that dismisses the rule's finding on a line, one beside the finding first; nil for none.
func Covering(comments []Comment, line int, ruleID string) *Comment {
	var above *Comment
	for index := range comments {
		comment := &comments[index]
		if comment.RuleID != ruleID || !comment.Dismisses(line) {
			continue
		}
		if comment.Line == line {
			return comment
		}
		if above == nil {
			above = comment
		}
	}
	return above
}
