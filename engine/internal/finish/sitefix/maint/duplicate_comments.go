package maint

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// boundary is where bodyComments asks for comments: leading comments at a child's pos, trailing ones at its end.
type boundary struct {
	offset  int
	leading bool
}

// childBoundaries walks node.getChildren(sourceFile) below the root as TypeScript lists them (nodes, a SyntaxList
// per node array and the tokens the parser keeps no node for, found by scanning the gaps) and returns the pos and
// end of each child, in visit order. JSDoc is left out: its comments are the leading comments of the node it
// documents.
func childBoundaries(source *ast.SourceFile, root *ast.Node) []boundary {
	walker := &childWalker{source: source, scanner: scanner.NewScanner()}
	walker.scanner.SetText(source.Text())
	for _, child := range walker.children(root) {
		walker.visit(child)
	}
	return walker.boundaries
}

// listedChild is one entry of getChildren: a node, a token without a node (node nil, pos..end) or a SyntaxList
// (list set).
type listedChild struct {
	node     *ast.Node
	list     *ast.NodeList
	pos, end int
}

type childWalker struct {
	source     *ast.SourceFile
	scanner    *scanner.Scanner
	boundaries []boundary
}

func (w *childWalker) visit(child listedChild) {
	w.boundaries = append(w.boundaries, boundary{offset: child.pos, leading: true}, boundary{offset: child.end})
	switch {
	case child.list != nil:
		for _, grandchild := range w.listChildren(child.list) {
			w.visit(grandchild)
		}
	case child.node != nil && child.node.Kind > ast.KindLastToken:
		for _, grandchild := range w.children(child.node) {
			w.visit(grandchild)
		}
	}
}

// gapTokens is addSyntheticNodes: the tokens between pos and end.
func (w *childWalker) gapTokens(children []listedChild, pos int, end int) []listedChild {
	if pos >= end {
		return children
	}
	w.scanner.ResetTokenState(pos)
	for pos < end {
		token := w.scanner.Scan()
		textPos := w.scanner.TokenEnd()
		if textPos <= end {
			children = append(children, listedChild{pos: pos, end: textPos})
		}
		pos = textPos
		if token == ast.KindEndOfFile {
			break
		}
	}
	return children
}

func sourceChild(child *ast.Node) *ast.Node {
	if child == nil || child.Kind == ast.KindJSDoc || ast.IsJSDocSingleCommentNodeComment(child) {
		return nil
	}
	unreparsed := tsx.Unreparse(child)
	if tsx.IsReparsed(unreparsed) {
		return nil
	}
	return unreparsed
}

func (w *childWalker) listChildren(list *ast.NodeList) []listedChild {
	var children []listedChild
	position := list.Pos()
	for _, node := range list.Nodes {
		if node = sourceChild(node); node == nil {
			continue
		}
		children = w.gapTokens(children, position, node.Pos())
		children = append(children, listedChild{node: node, pos: node.Pos(), end: node.End()})
		position = node.End()
	}
	return w.gapTokens(children, position, list.End())
}

func (w *childWalker) children(node *ast.Node) []listedChild {
	var children []listedChild
	position := node.Pos()
	visitNode := func(child *ast.Node, _ *ast.NodeVisitor) *ast.Node {
		if visited := sourceChild(child); visited != nil {
			children = w.gapTokens(children, position, visited.Pos())
			children = append(children, listedChild{node: visited, pos: visited.Pos(), end: visited.End()})
			position = visited.End()
		}
		return child
	}
	visitList := func(list *ast.NodeList, _ *ast.NodeVisitor) *ast.NodeList {
		if list == nil || ast.IsJSDocSingleCommentNodeList(list) {
			return list
		}
		children = w.gapTokens(children, position, list.Pos())
		children = append(children, listedChild{list: list, pos: list.Pos(), end: list.End()})
		position = list.End()
		return list
	}
	visitor := ast.NewNodeVisitor(core.Identity, nil, ast.NodeVisitorHooks{
		VisitNode:  visitNode,
		VisitToken: visitNode,
		VisitNodes: visitList,
		VisitModifiers: func(modifiers *ast.ModifierList, visitor *ast.NodeVisitor) *ast.ModifierList {
			if modifiers != nil {
				visitList(&modifiers.NodeList, visitor)
			}
			return modifiers
		},
	})
	node.VisitEachChild(visitor)
	return w.gapTokens(children, position, node.End())
}
