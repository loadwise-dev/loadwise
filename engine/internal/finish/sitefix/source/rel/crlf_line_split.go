package rel

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func splitAtFinding(source *ast.SourceFile, node *ast.Node) *ast.Node {
	start := fixkit.Start(source, node)
	var split *ast.Node
	for call := fixkit.Ancestor(node, ast.IsCallExpression); call != nil; call = fixkit.Ancestor(tsx.Parent(call), ast.IsCallExpression) {
		callStart := fixkit.Start(source, call)
		if callStart < start {
			break
		}
		if callStart != start || staticMemberName(call.Expression()) != "split" {
			continue
		}
		if split != nil {
			return nil
		}
		split = call
	}
	return split
}

func isSplitResult(value *ast.Node, split *ast.Node, names *jskit.Set[string]) bool {
	src := ast.SkipOuterExpressions(value, ast.OEKAll)
	if ast.IsCallExpression(src) && ast.IsPropertyAccessExpression(src.Expression()) {
		method := src.Expression().AsPropertyAccessExpression().Name().Text()
		if method == "slice" || method == "filter" || method == "map" {
			return isSplitResult(src.Expression().Expression(), split, names)
		}
	}
	return src == split || (ast.IsIdentifier(src) && names.Has(src.Text()))
}

func splitResultNames(split *ast.Node, scope *ast.Node) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	record := func(target *ast.Node, value *ast.Node) {
		if target != nil && ast.IsIdentifier(target) && value != nil && isSplitResult(value, split, names) {
			names.Add(target.Text())
		}
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsVariableDeclaration(node) && node.Initializer() != nil {
			record(node.Name(), node.Initializer())
		}
		if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			bin := node.AsBinaryExpression()
			record(bin.Left, bin.Right)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return names
}

func mentionsSplit(node *ast.Node, split *ast.Node, names *jskit.Set[string]) bool {
	if node == split || (ast.IsIdentifier(node) && names.Has(node.Text())) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return mentionsSplit(child, split, names)
	})
}

func mayRejoinSplitLines(split *ast.Node, source *ast.SourceFile) bool {
	scope := fixkit.Ancestor(split, ast.IsFunctionLike)
	if scope == nil {
		scope = source.AsNode()
	}
	names := splitResultNames(split, scope)
	holdsLines := func(value *ast.Node) bool {
		return value != nil && isSplitResult(value, split, names)
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsVariableDeclaration(node) && ast.IsArrayBindingPattern(node.Name()) && holdsLines(node.Initializer()) {
			return true
		}
		if ast.IsBinaryExpression(node) {
			bin := node.AsBinaryExpression()
			if ast.IsArrayLiteralExpression(bin.Left) && holdsLines(bin.Right) {
				return true
			}
		}
		if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
			for _, arg := range node.Arguments() {
				if holdsLines(arg) {
					return true
				}
			}
		}
		if ast.IsReturnStatement(node) && holdsLines(node.Expression()) {
			return true
		}
		if ast.IsCallExpression(node) && isAccess(node.Expression()) &&
			staticMemberName(node.Expression()) == "join" &&
			mentionsSplit(node.Expression().Expression(), split, names) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

func crlfSplitFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	if fixable, ok := input.Finding.Get("fixable").(bool); ok && !fixable {
		return nil
	}
	source := input.File.Source
	split := splitAtFinding(source, input.Node)
	if split == nil || len(split.Arguments()) == 0 {
		return nil
	}
	delimiter := split.Arguments()[0]
	if !ast.IsStringLiteralLike(delimiter) || delimiter.Text() != "\n" {
		return nil
	}
	if mayRejoinSplitLines(split, source) {
		return nil
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(source, delimiter, `/\r?\n/`)},
		Note:           "The delimiter handles LF and CRLF line endings. Review the other consumers of the split lines.",
		RequiresReview: true,
	}
}
