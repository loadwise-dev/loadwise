package quality

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// onlyReplaces is for `var link = function (match, label) {...}; text.replace(pattern, link)`: the language passes the
// match and each captured group by position. Every use of the name in the file must hand it to such a call.
func onlyReplaces(source *ast.SourceFile, node *ast.Node) bool {
	name := boundName(node)
	if name == nil || !strings.Contains(source.Text(), ".replace") {
		return false
	}
	uses := 0
	otherUse := maintanalysis.SearchNodes(source.AsNode(), func(use *ast.Node) model.WalkStep {
		if use == name || !ast.IsIdentifier(use) || use.Text() != name.Text() {
			return model.WalkStepContinue
		}
		if !isReplacerArgument(source, use) {
			return model.WalkStepStop
		}
		uses++
		return model.WalkStepContinue
	})
	return !otherUse && uses > 0
}

// boundName is the name that a file-local function is declared under; an exported one can have callers elsewhere.
func boundName(node *ast.Node) *ast.Node {
	if ast.IsFunctionDeclaration(node) {
		if tsx.HasModifier(node, ast.KindExportKeyword) {
			return nil
		}
		return node.Name()
	}
	declaration := tsx.Parent(node)
	if !isInlineFunction(node) || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if statement != nil && ast.IsVariableStatement(statement) && tsx.HasModifier(statement, ast.KindExportKeyword) {
		return nil
	}
	return declaration.Name()
}

func isReplacerArgument(source *ast.SourceFile, node *ast.Node) bool {
	call := tsx.Parent(node)
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	callee, arguments := call.Expression(), tsx.Arguments(call)
	return ast.IsPropertyAccessExpression(callee) && replaceMethods.Has(callee.Name().Text()) &&
		len(arguments) == 2 && arguments[1] == node && isPattern(source, arguments[0])
}

// isPattern is a regular expression, written here or bound to a name in this file. A string pattern has no groups to
// pass, so `cache.replace("key", build)` with a long parameter list is some other method.
func isPattern(source *ast.SourceFile, node *ast.Node) bool {
	if isWrittenPattern(node) {
		return true
	}
	if !ast.IsIdentifier(node) {
		return false
	}
	return maintanalysis.SearchNodes(source.AsNode(), func(declaration *ast.Node) model.WalkStep {
		if ast.IsVariableDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == node.Text() &&
			declaration.Initializer() != nil && isWrittenPattern(declaration.Initializer()) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

func isWrittenPattern(node *ast.Node) bool {
	if node.Kind == ast.KindRegularExpressionLiteral {
		return true
	}
	return ast.IsNewExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "RegExp"
}
