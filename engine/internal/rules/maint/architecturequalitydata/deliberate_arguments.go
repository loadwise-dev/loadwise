package architecturequalitydata

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	restBesideArgumentsReason = "This function already declares a rest parameter, so it reads `arguments` as well on purpose: some callees accept only the real object."
	loaderQueueReason         = "This stub queues each call for a script that loads later. Such snippets are supplied by the script's vendor and copied as they are."
)

// deliberateArgumentsContext is for functions where a rest parameter is already there, or is not the author's to add.
func deliberateArgumentsContext(node *ast.Node) string {
	owner := argumentsOwner(node)
	if slices.ContainsFunc(tsx.Parameters(owner), func(parameter *ast.Node) bool {
		return parameter.AsParameterDeclaration().DotDotDotToken != nil
	}) {
		return restBesideArgumentsReason
	}
	if callsDojoSuperclass(owner) {
		return dojoSuperclassReason
	}
	if queuesCallsForLoader(owner) {
		return loaderQueueReason
	}
	return ""
}

// queuesCallsForLoader finds a stub such as `window.track = function () { track.queue.push([].slice.call(arguments)) }`
// in a file that adds the real script to the page itself.
func queuesCallsForLoader(owner *ast.Node) bool {
	return pushesCalls(owner) && createsScriptElement(ast.GetSourceFileOfNode(owner).AsNode())
}

func pushesCalls(owner *ast.Node) bool {
	return maintanalysis.SearchNodes(owner, func(node *ast.Node) model.WalkStep {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
			(node.Expression().Name().Text() == "push" || node.Expression().Name().Text() == "unshift") {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

func createsScriptElement(file *ast.Node) bool {
	return maintanalysis.SearchNodes(file, func(node *ast.Node) model.WalkStep {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "createElement" {
			if arguments := tsx.Arguments(node); len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == "script" {
				return model.WalkStepStop
			}
		}
		return model.WalkStepContinue
	})
}
