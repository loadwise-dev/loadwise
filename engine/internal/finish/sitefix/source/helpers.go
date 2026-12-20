package source

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// finished is a builder result that waits for review.
func finished(edits []sitefix.Edit, note string) *sitefix.Result {
	return &sitefix.Result{Edits: edits, Note: note, RequiresReview: true}
}

// ancestor is ast-helpers ancestor: the node itself or the nearest ancestor that matches.
func ancestor(node *ast.Node, predicate func(*ast.Node) bool) *ast.Node {
	for current := node; current != nil; current = tsx.Parent(current) {
		if predicate(current) {
			return current
		}
	}
	return nil
}

// start is node.getStart().
func start(input sitefix.Input, node *ast.Node) int { return sitefix.Start(input.File.Source, node) }

// textOf is node.getText().
func textOf(input sitefix.Input, node *ast.Node) string {
	return input.File.Text[start(input, node):node.End()]
}

// lineStart is helpers lineStart: the start of the line holding offset.
func lineStart(text string, offset int) int {
	if offset <= 0 {
		return 0
	}
	return strings.LastIndexByte(text[:offset], '\n') + 1
}

// indentationAt is helpers indentationAt: the spaces and tabs that start the line holding offset.
func indentationAt(text string, offset int) string {
	from := lineStart(text, offset)
	end := from
	for end < len(text) && (text[end] == ' ' || text[end] == '\t') {
		end++
	}
	return text[from:end]
}

// skipOuter is ts.skipOuterExpressions with the default kinds.
func skipOuter(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// leadingWhitespace is the length of /^\s*/ on text.
func leadingWhitespace(text string) int {
	return len(text) - len(strings.TrimLeftFunc(text, jskit.IsWhitespace))
}

func isBlank(text string) bool { return jskit.Trim(text) == "" }

// offsetOfLine is the offset of a one-based line (source-position offsetOf / lineStartOfLine without the column), or
// false when the text has fewer lines.
func offsetOfLine(text string, line int) (int, bool) {
	offset := 0
	for current := 1; current < line; current++ {
		newline := strings.IndexByte(text[offset:], '\n')
		if newline < 0 {
			return 0, false
		}
		offset += newline + 1
	}
	return offset, true
}
