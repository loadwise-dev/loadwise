package corerules

import (
	"slices"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const renderDefaultReason = "This element is only the default of a `render` prop, and the caller's props are merged into it. Check the name the callers pass."

const renderProp = "render"

var defaultsRender = regexp.MustCompile(`\brender\s*(?:\?\?|\|\||=)\s*\(?\s*$`)

// The text before an element that can hold `render ??`, so that a long file is not searched for each element.
const renderDefaultReach = 80

// isRenderDefault is true for a bare element that stands for the `render` prop of a component when the caller gives
// none, where the component hands the rest of its props to whichever element is rendered.
func isRenderDefault(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !element.IsIntrinsic || len(element.Children) > 0 || !jsxSource.Test(document.File) {
		return false
	}
	start := len(document.Text) - len(template.TextFrom(document, element.Line, element.Column))
	if !defaultsRender.MatchString(document.Text[max(0, start-renderDefaultReach):start]) {
		return false
	}
	file := renderSource(document)
	if file == nil {
		return false
	}
	binding, merges := renderBinding(jsxStartingAt(file, start))
	if binding == nil {
		return false
	}
	rest := restBeside(binding)
	if rest == nil {
		return false
	}
	if merges != nil {
		return mergesRest(merges, binding, rest)
	}
	return slices.ContainsFunc(callsWithin(ast.FindAncestor(binding, ast.IsFunctionLike)), func(call *ast.Node) bool {
		return mergesRest(call, binding, rest)
	})
}

type renderSourceKey struct{}

func renderSource(document *template.MarkupDocument) *ast.SourceFile {
	return document.Memo(renderSourceKey{}, func() any {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/component.tsx", Path: "/component.tsx"}, document.Text, core.ScriptKindTSX)
		if file == nil || len(file.Diagnostics()) > 0 {
			return (*ast.SourceFile)(nil)
		}
		return file
	}).(*ast.SourceFile)
}

func jsxStartingAt(file *ast.SourceFile, start int) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if found == nil && (ast.IsJsxElement(node) || ast.IsJsxSelfClosingElement(node)) && tsx.Start(file, node) == start {
			found = node
		}
	})
	return found
}

// renderBinding is where the component takes `render` out of its props. For `render ?? <input />` it is found with the
// call that receives the expression; for a default in the pattern the call is still to be found.
func renderBinding(element *ast.Node) (binding, call *ast.Node) {
	if element == nil {
		return nil, nil
	}
	value := outOfParentheses(element)
	parent := value.Parent
	if ast.IsBindingElement(parent) {
		if parent.Initializer() == value && ast.IsIdentifier(parent.Name()) && parent.Name().Text() == renderProp {
			return parent, nil
		}
		return nil, nil
	}
	if !ast.IsBinaryExpression(parent) || parent.AsBinaryExpression().Right != value || !ast.IsIdentifier(parent.AsBinaryExpression().Left) {
		return nil, nil
	}
	binding = declarationOf(parent.AsBinaryExpression().Left)
	if binding == nil || !ast.IsBindingElement(binding) {
		return nil, nil
	}
	call = ast.FindAncestor(parent, ast.IsCallExpression)
	if call == nil || ast.SkipOuterExpressions(renderedBy(call), ast.OEKAll) != parent {
		return nil, nil
	}
	return binding, call
}

func outOfParentheses(node *ast.Node) *ast.Node {
	for node.Parent.Kind == ast.KindParenthesizedExpression {
		node = node.Parent
	}
	return node
}

// restBeside is the `...props` of the pattern that takes `render`.
func restBeside(binding *ast.Node) *ast.Node {
	elements := binding.Parent.AsBindingPattern().Elements.Nodes
	last := elements[len(elements)-1]
	if last.AsBindingElement().DotDotDotToken == nil {
		return nil
	}
	return last
}

func callsWithin(function *ast.Node) []*ast.Node {
	var calls []*ast.Node
	if function != nil {
		tsx.ForEachDescendant(function, func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				calls = append(calls, node)
			}
		})
	}
	return calls
}

// renderedBy is the element that `useRender({ render })` or `cloneElement(render, props)` renders, nil for other calls.
func renderedBy(call *ast.Node) *ast.Node {
	arguments := call.AsCallExpression().Arguments.Nodes
	switch scriptCalledName(call.AsCallExpression()) {
	case "useRender":
		if len(arguments) > 0 {
			return optionNamed(arguments[0], renderProp)
		}
	case "cloneElement":
		if len(arguments) > 1 {
			return arguments[0]
		}
	}
	return nil
}

func mergesRest(call, binding, rest *ast.Node) bool {
	rendered := renderedBy(call)
	if rendered == nil {
		return false
	}
	rendered = ast.SkipOuterExpressions(rendered, ast.OEKAll)
	if ast.IsBinaryExpression(rendered) {
		rendered = rendered.AsBinaryExpression().Left
	}
	if !ast.IsIdentifier(rendered) || declarationOf(rendered) != binding {
		return false
	}
	arguments := call.AsCallExpression().Arguments.Nodes
	if scriptCalledName(call.AsCallExpression()) == "useRender" {
		return handsOn(optionNamed(arguments[0], "props"), rest)
	}
	return handsOn(arguments[1], rest)
}

// optionNamed is the value of a property of an object literal; for `{ render }` it is the name itself.
func optionNamed(object *ast.Node, name string) *ast.Node {
	if !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	for _, property := range object.Properties() {
		if property.Name() == nil || !ast.IsIdentifier(property.Name()) || property.Name().Text() != name {
			continue
		}
		switch {
		case ast.IsPropertyAssignment(property):
			return property.Initializer()
		case ast.IsShorthandPropertyAssignment(property):
			return property.Name()
		}
	}
	return nil
}

// handsOn reads `props`, `{ ...props }` and `mergeProps(defaults, props)`.
func handsOn(value, rest *ast.Node) bool {
	if value == nil {
		return false
	}
	value = ast.SkipOuterExpressions(value, ast.OEKAll)
	switch {
	case ast.IsIdentifier(value):
		return declarationOf(value) == rest
	case ast.IsObjectLiteralExpression(value):
		return slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool {
			return ast.IsSpreadAssignment(property) && handsOn(property.Expression(), rest)
		})
	case ast.IsCallExpression(value) && scriptCalledName(value.AsCallExpression()) == "mergeProps":
		return slices.ContainsFunc(value.AsCallExpression().Arguments.Nodes, func(argument *ast.Node) bool { return handsOn(argument, rest) })
	}
	return false
}
