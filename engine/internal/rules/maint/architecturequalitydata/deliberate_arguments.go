package architecturequalitydata

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	restBesideArgumentsReason = "This function uses the rest parameter separately or needs the original `arguments` object. Check how both are used before replacing it."
	loaderQueueReason         = "This stub queues each call for a script that loads later. Such snippets are supplied by the script's vendor and copied as they are."
)

func argumentsAdvice(node *ast.Node) (modernRule, string) {
	owner := argumentsOwner(node)
	for _, parameter := range tsx.Parameters(owner) {
		if parameter.AsParameterDeclaration().DotDotDotToken == nil {
			continue
		}
		if usesArgumentsSeparately(owner, parameter.Name()) {
			return argumentsRule, restBesideArgumentsReason
		}
		advice := argumentsRule
		advice.message = "Use the existing rest parameter `" + parameter.Name().Text() + "` for the argument count and indexed values. It already contains the arguments as an array."
		return advice, ""
	}
	if callsDojoSuperclass(owner) {
		return argumentsRule, dojoSuperclassReason
	}
	if queuesCallsForLoader(owner) {
		return argumentsRule, loaderQueueReason
	}
	return argumentsRule, ""
}

// A rest array can be changed independently of arguments, and a callee may need
// the original object. Only suggest reusing a spare array for length and indices.
func usesArgumentsSeparately(owner, rest *ast.Node) bool {
	if !ast.IsIdentifier(rest) || owner.Body() == nil {
		return true
	}
	return maintanalysis.SearchNodes(owner.Body(), func(node *ast.Node) model.WalkStep {
		if ast.IsIdentifier(node) && node.Text() == rest.Text() {
			return model.WalkStepStop
		}
		if !isArgumentsReference(node) || argumentsOwner(node) != owner {
			return model.WalkStepContinue
		}
		if readsArgumentValue(node) {
			return model.WalkStepContinue
		}
		return model.WalkStepStop
	})
}

func readsArgumentValue(node *ast.Node) bool {
	value := sharedmisc.OutermostExpression(node)
	access := tsx.Parent(value)
	if ast.IsAssignmentTarget(access) || ast.IsDeleteExpression(tsx.Parent(access)) {
		return false
	}
	if ast.IsPropertyAccessExpression(access) {
		return access.Expression() == value && access.Name().Text() == "length"
	}
	if !ast.IsElementAccessExpression(access) || access.Expression() != value {
		return false
	}
	index := access.AsElementAccessExpression().ArgumentExpression
	return index != nil && (ast.IsIdentifier(index) || ast.IsNumericLiteral(index))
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
