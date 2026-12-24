package architecturequalitydata

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const queuedCommandReason = "This chain starts at Cypress's `cy`, whose commands are queued and are not promises. Returning the chain would give the caller something other than a promise."

// queuedCommandContext is for `cy.load().then(resolve)`, custom commands included: all of them start at `cy`.
func queuedCommandContext(wrapper *ast.Node) string {
	executor := sharedmisc.UnwrapExpression(tsx.Arguments(wrapper)[0])
	source := sharedmisc.UnwrapExpression(executorBodyExpression(executor))
	for source != nil && (ast.IsCallExpression(source) || ast.IsPropertyAccessExpression(source)) {
		source = sharedmisc.UnwrapExpression(source.Expression())
	}
	if source != nil && ast.IsIdentifier(source) && source.Text() == "cy" && !declaresName(ast.GetSourceFileOfNode(source), "cy", nil) {
		return queuedCommandReason
	}
	return ""
}
