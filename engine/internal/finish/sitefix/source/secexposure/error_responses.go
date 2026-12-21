// Port of lib/security/site-fixes/error-responses.ts.
package secexposure

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	genericMessage = "'Internal server error'"
	genericBody    = "{ message: " + genericMessage + " }"
	errorRespNote  = "Clients that read the removed or replaced field now get a generic value; the status code is unchanged. This fix does not log the error: log it server-side where it is caught if it is not already."
	contextualNote = " This handler may also receive errors that did not come from the database; their messages are replaced as well."
)

var (
	errorBodyWriters  = map[string]bool{"send": true, "json": true}
	stackPropertyName = jsre.MustCompile(`stack|trace`, "i")
)

func reportedErrorValue(source *ast.SourceFile, node *ast.Node, leaf string) *ast.Node {
	parent := tsx.Parent(node)
	if parent != nil && ast.IsShorthandPropertyAssignment(parent) && parent.Name() == node {
		return parent
	}
	nodeStart := fixkit.Start(source, node)
	read := fixkit.Ancestor(node, func(candidate *ast.Node) bool {
		return ast.IsPropertyAccessExpression(candidate) && fixkit.Start(source, candidate) == nodeStart
	})
	if read != nil && read.Name().Text() == leaf {
		return read
	}
	if ast.IsIdentifier(node) && (parent == nil || !ast.IsPropertyAccessExpression(parent)) {
		return node
	}
	return nil
}

func receiverChainEnd(value *ast.Node) *ast.Node {
	end := value
	for {
		parent := tsx.Parent(end)
		if parent != nil && ((ast.IsPropertyAccessExpression(parent) && parent.Expression() == end) ||
			(ast.IsCallExpression(parent) && parent.Expression() == end)) {
			end = parent
			continue
		}
		return end
	}
}

func isBodyWriterArgument(value *ast.Node) bool {
	call := tsx.Parent(value)
	if call == nil || !ast.IsCallExpression(call) || !slices.Contains(tsx.Arguments(call), value) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && errorBodyWriters[callee.Name().Text()]
}

func dropFromObject(source *ast.SourceFile, item *ast.Node) *sitefix.Result {
	parent := tsx.Parent(item)
	if parent == nil || !ast.IsObjectLiteralExpression(parent) {
		return nil
	}
	edit, ok := removeListItem(source, parent.Properties(), item)
	if !ok {
		return nil
	}
	return &sitefix.Result{Edits: []sitefix.Edit{edit}}
}

func replaceErrorProperty(source *ast.SourceFile, property *ast.Node, isWholeError bool) *sitefix.Result {
	if ast.IsShorthandPropertyAssignment(property) {
		return &sitefix.Result{
			Edits: []sitefix.Edit{fixkit.ReplaceNode(source, property, property.Name().Text()+": "+genericMessage)},
		}
	}
	if !isWholeError && stackPropertyName.Test(fixkit.TextOf(source, property.Name())) {
		return dropFromObject(source, property)
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, property.Initializer(), genericMessage)},
	}
}

func fixForErrorValue(source *ast.SourceFile, value *ast.Node, isWholeError bool) *sitefix.Result {
	if ast.IsShorthandPropertyAssignment(value) {
		return replaceErrorProperty(source, value, isWholeError)
	}
	parent := tsx.Parent(value)
	if parent != nil && ast.IsSpreadAssignment(parent) {
		return dropFromObject(source, parent)
	}
	if parent != nil && ast.IsPropertyAssignment(parent) && parent.Initializer() == value {
		return replaceErrorProperty(source, parent, isWholeError)
	}
	if isBodyWriterArgument(value) {
		replacement := genericMessage
		if isWholeError {
			replacement = genericBody
		}
		return &sitefix.Result{Edits: []sitefix.Edit{fixkit.ReplaceNode(source, value, replacement)}}
	}
	return nil
}

func responseFix(leaf string) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result {
		if input.Node == nil || input.File == nil || input.File.Source == nil {
			return nil
		}
		source := input.File.Source
		reported := reportedErrorValue(source, input.Node, leaf)
		if reported == nil {
			return nil
		}
		isRead := ast.IsPropertyAccessExpression(reported)
		target := reported
		if isRead {
			target = receiverChainEnd(reported)
		}
		fix := fixForErrorValue(source, target, !isRead)
		if fix == nil {
			return nil
		}
		note := errorRespNote
		if input.Finding != nil {
			if reason, ok := input.Finding.Get("contextualReason").(string); ok && reason != "" {
				note += contextualNote
			}
		}
		fix.RequiresReview = true
		fix.Note = note
		return fix
	}
}
