// Port of lib/security/site-fixes/exposure.ts.
package secexposure

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	secliterals "github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	nonProductionCheck = "process.env.NODE_ENV !== 'production'"
	whitelistNote      = "With whitelist enabled, DTO properties that carry no validation decorator are stripped from the request. Check each DTO before applying."
)

var (
	cookieMethods             = map[string]bool{"cookie": true, "setCookie": true}
	scriptReadableNamePattern = jsre.MustCompile(`csrf|xsrf`, "i")
	publicAclPattern          = jsre.MustCompile(`^public-read(?:-write)?$`, "i")
)

func cookieNameOf(expression *ast.Node) string {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil {
		return ""
	}
	if ast.IsStringLiteralLike(node) || ast.IsIdentifier(node) {
		return node.Text()
	}
	if ast.IsTemplateExpression(node) {
		return node.AsTemplateExpression().Head.Text()
	}
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text()
	}
	return ""
}

func isScriptReadableCookieName(expression *ast.Node) bool {
	return scriptReadableNamePattern.Test(cookieNameOf(expression))
}

func cookieFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if callee == nil || !ast.IsPropertyAccessExpression(callee) || !cookieMethods[callee.Name().Text()] {
		return nil
	}
	args := tsx.Arguments(call)
	if len(args) > 0 && isScriptReadableCookieName(args[0]) {
		return nil
	}
	var options *ast.Node
	if len(args) > 2 {
		options = sharedmisc.UnwrapExpression(args[2])
	}
	if options == nil && len(args) == 2 {
		return &sitefix.Result{Edits: []sitefix.Edit{fixkit.AddOptionsArgument(source, call, "httpOnly: true")}}
	}
	if options == nil || !ast.IsObjectLiteralExpression(options) || !secliterals.IsFullyLiteral(options) {
		return nil
	}
	if secliterals.LiteralsFindProperty(options, "httpOnly") != nil {
		return nil
	}
	return &sitefix.Result{Edits: []sitefix.Edit{fixkit.AddProperty(source, options, "httpOnly: true")}}
}

func validationPipeFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	pipe := fixkit.Ancestor(input.Node, ast.IsNewExpression)
	if pipe == nil || pipe.ArgumentList() == nil {
		return nil
	}
	args := tsx.Arguments(pipe)
	if len(args) == 0 {
		insertAt := pipe.End() - 1
		return &sitefix.Result{
			Edits:          []sitefix.Edit{{Start: insertAt, End: insertAt, NewText: "{ whitelist: true }"}},
			Note:           whitelistNote,
			RequiresReview: true,
		}
	}
	options := sharedmisc.UnwrapExpression(args[0])
	if !ast.IsObjectLiteralExpression(options) || !secliterals.IsFullyLiteral(options) {
		return nil
	}
	whitelist, unknown := secliterals.EffectiveDataProperty(options, "whitelist")
	if unknown {
		return nil
	}
	if whitelist == nil {
		return &sitefix.Result{
			Edits:          []sitefix.Edit{fixkit.AddProperty(source, options, "whitelist: true")},
			Note:           whitelistNote,
			RequiresReview: true,
		}
	}
	if !secliterals.IsFalse(whitelist.Value) {
		return nil
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(source, whitelist.Value, "true")},
		Note:           whitelistNote,
		RequiresReview: true,
	}
}

func graphqlFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	property := fixkit.Ancestor(input.Node, ast.IsPropertyAssignment)
	if property == nil {
		return nil
	}
	value := sharedmisc.UnwrapExpression(property.Initializer())
	if value == nil || !secliterals.IsTrue(value) {
		return nil
	}
	return &sitefix.Result{Edits: []sitefix.Edit{fixkit.ReplaceNode(source, value, nonProductionCheck)}}
}

func corsCredentialsOriginFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	property := fixkit.Ancestor(input.Node, ast.IsPropertyAssignment)
	if property == nil {
		return nil
	}
	name, ok := secliterals.NameText(property.Name())
	if !ok || name != "origin" {
		return nil
	}
	literal := sharedmisc.UnwrapExpression(property.Initializer())
	if literal == nil || (!secliterals.IsTrue(literal) && !(ast.IsStringLiteralLike(literal) && literal.Text() == "*")) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			fixkit.ReplaceNode(
				source,
				literal,
				"(process.env.ALLOWED_ORIGINS?.split(',').map(origin => origin.trim()).filter(Boolean) ?? [])",
			),
		},
		Note: "Replaces wildcard/reflecting origin with an explicit `ALLOWED_ORIGINS` env allowlist.",
	}
}

func storagePublicAclFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	literal := input.Node
	if !ast.IsStringLiteralLike(literal) {
		literal = fixkit.Ancestor(input.Node, ast.IsStringLiteralLike)
	}
	if literal == nil || !publicAclPattern.Test(literal.Text()) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, literal, "'private'")},
		Note:  "Sets ACL to `'private'` so uploaded objects are not publicly readable.",
	}
}

func secretInLogFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	node := input.Node
	call := fixkit.Ancestor(node, ast.IsCallExpression)
	if call == nil {
		return nil
	}
	args := tsx.Arguments(call)
	if len(args) < 1 {
		return nil
	}
	var arg *ast.Node
	for _, candidate := range args {
		if candidate.Pos() <= node.Pos() && node.End() <= candidate.End() {
			arg = candidate
			break
		}
	}
	if arg == nil {
		return nil
	}
	const marker = "'[REDACTED]'"
	var edit sitefix.Edit
	if ast.IsIdentifier(arg) && node == arg {
		edit = fixkit.ReplaceNode(source, arg, marker)
	} else {
		if !ast.IsObjectLiteralExpression(arg) {
			return nil
		}
		var property *ast.Node
		for _, item := range arg.Properties() {
			if item.Pos() <= node.Pos() && node.End() <= item.End() {
				property = item
				break
			}
		}
		if property != nil && ast.IsShorthandPropertyAssignment(property) && property.AsShorthandPropertyAssignment().ObjectAssignmentInitializer == nil {
			edit = fixkit.ReplaceNode(source, property, property.Name().Text()+": "+marker)
		} else if property != nil && ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Initializer()) {
			edit = fixkit.ReplaceNode(source, property.Initializer(), marker)
		} else {
			return nil
		}
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{edit},
		Note:  "Replaces the logged secret argument with `'[REDACTED]'`.",
	}
}

func xmlExternalEntitiesFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	property := fixkit.Ancestor(input.Node, ast.IsPropertyAssignment)
	if property == nil {
		return nil
	}
	value := sharedmisc.UnwrapExpression(property.Initializer())
	if value == nil || !secliterals.IsTrue(value) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, value, "false")},
		Note:  "Disables XML external entity expansion.",
	}
}
