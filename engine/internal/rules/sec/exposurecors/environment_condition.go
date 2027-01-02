package exposurecors

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Words that pick an environment or a trusted reader, matched as whole words of a name split by lowerWords.
var environmentWords = jsre.MustCompile(`(?:^|[^a-z])(?:prod|production|dev|development|debug|env|environment|stag(?:e|ing)|local|localhost|testing|verbose|admin|internal)(?:$|[^a-z])|(?:show|include|expose|send|return)_(?:error_?)?(?:stack|trace|details?|errors?)|(?:^|[^a-z])(?:is|under|in)_test`, "")

var developmentFileName = jsre.MustCompile(`(?:^|[-_.])(?:dev|development|debug|mock|storybook|vite|vitest|webpack|rspack|rsbuild)(?:[-_.]|$)`, "")

func namesEnvironment(text string) bool {
	// The storage API is not an environment.
	return environmentWords.Test(lowerWords(strings.ReplaceAll(text, "localStorage", "")))
}

// underEnvironmentCondition reports whether something around node reads like an environment switch. The guard checks
// already silence the switches they can prove; one they cannot follow (an imported or computed flag, a `switch` on
// the environment, a function for the development server) may still keep this code out of production or show it only
// to an administrator, so nothing under it is confirmed.
func underEnvironmentCondition(node *ast.Node) bool {
	fileName := ast.GetSourceFileOfNode(node).FileName()
	if developmentFileName.Test(lowerWords(fileName[strings.LastIndexByte(fileName, '/')+1:])) || exitsForEnvironment(node) {
		return true
	}
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if condition := environmentCarrier(parent); condition != nil && condition != child && namesEnvironment(nodeText(condition)) {
			return true
		}
		if ast.IsCallExpression(parent) && namesEnvironmentBeside(parent, child) {
			return true
		}
		if ast.IsFunctionLike(parent) && exitsForEnvironment(parent) {
			return true
		}
	}
	return false
}

// namesEnvironmentBeside covers `app.configure('development', () => ...)`.
func namesEnvironmentBeside(call, child *ast.Node) bool {
	return slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool {
		return argument != child && ast.IsStringLiteralLike(argument) && namesEnvironment(argument.Text())
	})
}

// environmentCarrier is the part of parent that can say when the code below it runs, or what it is for.
func environmentCarrier(parent *ast.Node) *ast.Node {
	switch parent.Kind {
	case ast.KindIfStatement:
		return parent.AsIfStatement().Expression
	case ast.KindConditionalExpression:
		return parent.AsConditionalExpression().Condition
	case ast.KindCaseClause:
		return parent.Expression()
	case ast.KindBinaryExpression:
		binary := parent.AsBinaryExpression()
		if operator := binary.OperatorToken.Kind; operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
			return binary.Left
		}
	case ast.KindPropertyAssignment, ast.KindFunctionDeclaration, ast.KindMethodDeclaration, ast.KindVariableDeclaration:
		return parent.Name()
	}
	return nil
}

func exitsForEnvironment(node *ast.Node) bool {
	for _, condition := range secexposure.PrecedingExitGuards(node) {
		if namesEnvironment(nodeText(condition)) {
			return true
		}
	}
	return false
}
