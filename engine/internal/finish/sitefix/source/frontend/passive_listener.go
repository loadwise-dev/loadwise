package frontend

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var passiveCapableEvents = map[string]bool{
	"wheel":      true,
	"touchmove":  true,
	"touchstart": true,
}

func mayPreventDefault(handler *ast.Node) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil {
			return
		}
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "preventDefault" {
				found = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(handler)
	return found
}

func passesEventOn(handler *ast.Node) bool {
	body := handler.Body()
	if ast.IsFunctionExpression(handler) && fixkit.MentionsIdentifier(handler, "arguments") {
		return true
	}
	var eventParam *ast.Node
	for _, param := range tsx.Parameters(handler) {
		name := param.Name()
		if !ast.IsIdentifier(name) || name.Text() != "this" {
			eventParam = param
			break
		}
	}
	if eventParam == nil {
		return false
	}
	if !ast.IsIdentifier(eventParam.Name()) || eventParam.AsParameterDeclaration().DotDotDotToken != nil {
		return true
	}
	eventName := eventParam.Name().Text()
	passed := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil {
			return
		}
		if ast.IsIdentifier(node) && node.Text() == eventName && node != eventParam.Name() {
			parent := tsx.Parent(node)
			safeRead := parent != nil &&
				ast.IsPropertyAccessExpression(parent) &&
				parent.Expression() == node &&
				parent.Name().Text() != "returnValue" &&
				parent.Name().Text() != "preventDefault"
			if !safeRead {
				passed = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	// Browsers pass only the event. Defaults for later parameters therefore
	// run before the body and can forward the event to a cancelling helper.
	for _, parameter := range tsx.Parameters(handler) {
		if parameter != eventParam {
			visit(parameter)
		}
	}
	visit(body)
	return passed
}

func passiveListenerFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil {
		return nil
	}
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	args := tsx.Arguments(call)
	if len(args) != 2 {
		return nil
	}
	eventArg, handler := args[0], args[1]
	if !ast.IsStringLiteralLike(eventArg) || !passiveCapableEvents[eventArg.Text()] {
		return nil
	}
	if !ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler) {
		return nil
	}
	if mayPreventDefault(handler) || passesEventOn(handler) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   handler.End(),
			End:     handler.End(),
			NewText: ", { passive: true }",
		}},
		Note: "Added `{ passive: true }` so the browser does not block scrolling waiting for preventDefault().",
	}
}
