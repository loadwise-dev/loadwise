// Port of lib/security/site-fixes/frontend-security-fixes.ts.
package secexposure

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var selfWindows = map[string]bool{
	"window":     true,
	"self":       true,
	"globalThis": true,
}

func domXssTextContentFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	assignment := fixkit.Ancestor(input.Node, ast.IsBinaryExpression)
	if assignment == nil || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	if fixkit.Start(source, assignment) != fixkit.Start(source, input.Node) {
		return nil
	}
	target := assignment.AsBinaryExpression().Left
	if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != "innerHTML" {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   fixkit.Start(source, target.Name()),
			End:     target.Name().End(),
			NewText: "textContent",
		}},
		Note: "Replaced `innerHTML` with `textContent`. If HTML formatting is required, sanitize with `DOMPurify.sanitize(...)` instead.",
	}
}

func postMessageOriginFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	args := tsx.Arguments(call)
	if !ast.IsPropertyAccessExpression(callee) || len(args) < 2 {
		return nil
	}
	receiver := callee.Expression()
	targetOrigin := args[1]
	if !ast.IsIdentifier(receiver) || !selfWindows[receiver.Text()] {
		return nil
	}
	if !ast.IsStringLiteralLike(targetOrigin) || targetOrigin.Text() != "*" {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   fixkit.Start(source, targetOrigin),
			End:     targetOrigin.End(),
			NewText: receiver.Text() + ".location.origin",
		}},
		Note: "Restricted the `postMessage` target origin from `*` to the current origin. A page served from a `file:` URL has the origin `null`, which `postMessage` rejects.",
	}
}

func dangerouslySetInnerHtmlFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil || input.Finding == nil {
		return nil
	}
	hasDomPurify, ok := input.Finding.Get("hasDomPurify").(bool)
	if !ok || !hasDomPurify {
		return nil
	}
	source := input.File.Source
	attr := fixkit.Ancestor(input.Node, ast.IsJsxAttribute)
	if attr == nil || fixkit.TextOf(source, attr.Name()) != "dangerouslySetInnerHTML" {
		return nil
	}
	init := attr.Initializer()
	if init == nil || !ast.IsJsxExpression(init) {
		return nil
	}
	expr := init.Expression()
	if expr == nil || !ast.IsObjectLiteralExpression(expr) {
		return nil
	}
	var htmlProp *ast.Node
	for _, prop := range expr.Properties() {
		if ast.IsPropertyAssignment(prop) && fixkit.TextOf(source, prop.Name()) == "__html" {
			htmlProp = prop
			break
		}
	}
	if htmlProp == nil {
		return nil
	}
	inner := fixkit.TextOf(source, htmlProp.Initializer())
	if strings.Contains(inner, "DOMPurify.sanitize") {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, htmlProp.Initializer(), "DOMPurify.sanitize("+inner+")")},
		Note:  "Sanitizes HTML with `DOMPurify.sanitize(...)`.",
	}
}
