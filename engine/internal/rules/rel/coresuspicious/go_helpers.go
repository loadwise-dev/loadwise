package coresuspicious

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The helpers of this file have no TypeScript counterpart: they spell JavaScript array and node idioms the ported
// functions use.

// walkNodes is `walkNodes(root, visit)` of lib/reliability/walk.ts: the root and every descendant in source order,
// stopping when the visitor returns true.
func walkNodes(root *ast.Node, visit func(node *ast.Node) bool) {
	relmisc.WalkNodes(root, visit, nil)
}

// indexOf is array.indexOf(node): -1 when absent.
func indexOf(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}

// elementAt is nodes[index] in JavaScript: out of range gives nil.
func elementAt(nodes []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(nodes) {
		return nil
	}
	return nodes[index]
}

// last is nodes.at(-1).
func last(nodes []*ast.Node) *ast.Node {
	return elementAt(nodes, len(nodes)-1)
}

func isKind(node *ast.Node, kind ast.Kind) bool {
	return node != nil && node.Kind == kind
}

// isIdentifierNamed is `ts.isIdentifier(node) && node.text === name`.
func isIdentifierNamed(node *ast.Node, name string) bool {
	return node != nil && node.Kind == ast.KindIdentifier && node.Text() == name
}

// isBlockOrSourceFile is `ts.isBlock(node) || ts.isSourceFile(node)`.
func isBlockOrSourceFile(node *ast.Node) bool {
	return node != nil && (node.Kind == ast.KindBlock || node.Kind == ast.KindSourceFile)
}

// lastName is `names.at(-1) ?? ""`.
func lastName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[len(names)-1]
}

// nameAt is `names[index] ?? ""`.
func nameAt(names []string, index int) string {
	if index < len(names) {
		return names[index]
	}
	return ""
}

// hasLeadingComments is `ts.getLeadingCommentRanges(text, position)?.length`.
func hasLeadingComments(context *rule.Context, position int) bool {
	for range scanner.GetLeadingCommentRanges(nil, context.Text, position) {
		return true
	}
	return false
}

// hasTrailingComments is `ts.getTrailingCommentRanges(text, position)?.length`.
func hasTrailingComments(context *rule.Context, position int) bool {
	for range scanner.GetTrailingCommentRanges(nil, context.Text, position) {
		return true
	}
	return false
}

// expressionOf is `node.expression` as TypeScript has it: without the casts typescript-go synthesizes in JavaScript.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// isCaseOrDefaultClause is `ts.isCaseOrDefaultClause(node)`.
func isCaseOrDefaultClause(node *ast.Node) bool {
	return node != nil && (node.Kind == ast.KindCaseClause || node.Kind == ast.KindDefaultClause)
}
