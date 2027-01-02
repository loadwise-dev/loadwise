package requestnode2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const mongooseModelMaxDepth = 8

var (
	convertedOutputChanges = rule.NewKey[bool](unitID + ".mongooseConvertedOutput")
	convertedOutputFiles   = rule.NewKey[map[*ast.SourceFile]bool](unitID + ".mongooseConvertedOutputFiles")
)

// leanKeepsOutput is true when the read's model resolves to its schema and nothing in the project can make
// toObject() differ from the stored document. An injected model cannot be followed, so it is not proven.
func leanKeepsOutput(receiver *ast.Node, context *rule.Context) bool {
	return resolvesToSchemaModel(receiver, context.Checker, 0) && !convertedOutputChanges.InProgram(context.Program, func() bool {
		return slices.ContainsFunc(context.Program.TS.SourceFiles(), func(file *ast.SourceFile) bool {
			return !file.IsDeclarationFile && !strings.Contains(file.FileName(), "/node_modules/") &&
				inFile(context, convertedOutputFiles, file, changesConvertedOutput)
		})
	})
}

func resolvesToSchemaModel(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	return resolvesTo(expression, typeChecker, depth, func(value *ast.Node, depth int) bool {
		if !ast.IsCallExpression(value) || len(tsx.Arguments(value)) < 2 {
			return false
		}
		name, _ := perfanalysis.CalleeName(value)
		return name == "model" && resolvesTo(tsx.Arguments(value)[1], typeChecker, depth, func(schema *ast.Node, _ int) bool {
			if !ast.IsNewExpression(schema) {
				return false
			}
			constructor := tsx.Unreparse(schema.Expression())
			return ast.IsIdentifier(constructor) && constructor.Text() == "Schema" ||
				ast.IsPropertyAccessExpression(constructor) && constructor.Name().Text() == "Schema"
		})
	})
}

// resolvesTo follows names to their initializers. `mongoose.models.User || mongoose.model(...)` is its right side.
func resolvesTo(expression *ast.Node, typeChecker *checker.Checker, depth int, accept func(*ast.Node, int) bool) bool {
	if expression == nil || depth > mongooseModelMaxDepth {
		return false
	}
	value := ast.SkipOuterExpressions(tsx.Unreparse(expression), ast.OEKAll)
	if ast.IsBinaryExpression(value) {
		operator := value.AsBinaryExpression().OperatorToken.Kind
		return (operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken) &&
			resolvesTo(value.AsBinaryExpression().Right, typeChecker, depth+1, accept)
	}
	if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
		return accept(value, depth)
	}
	declarations := perfanalysis.SymbolDeclarations(value, typeChecker)
	if len(declarations) != 1 {
		return false
	}
	declaration := declarations[0]
	if !ast.IsVariableDeclaration(declaration) && !ast.IsPropertyDeclaration(declaration) {
		return false
	}
	return resolvesTo(declaration.Initializer(), typeChecker, depth+1, accept)
}

// changesConvertedOutput covers schema options, virtuals and plugins, which may add either.
func changesConvertedOutput(node *ast.Node) bool {
	switch {
	case ast.IsAssignmentExpression(node, false):
		target := ast.SkipOuterExpressions(node.AsBinaryExpression().Left, ast.OEKAll)
		name, _ := coresyntaxast.StaticMemberName(target)
		if name == "transform" || name == "virtuals" || name == "getters" {
			target = ast.SkipOuterExpressions(target.Expression(), ast.OEKAll)
			name, _ = coresyntaxast.StaticMemberName(target)
		}
		if name == "toObject" {
			parent, _ := coresyntaxast.StaticMemberName(ast.SkipOuterExpressions(target.Expression(), ast.OEKAll))
			if parent == "options" {
				return true
			}
		}
	case ast.IsCallExpression(node):
		name, _ := perfanalysis.CalleeName(node)
		arguments := tsx.Arguments(node)
		if name == "virtual" || name == "plugin" {
			return true
		}
		if name == "set" && len(arguments) > 1 && ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == "toObject" {
			return true
		}
	case ast.IsPropertyAssignment(node) || ast.IsShorthandPropertyAssignment(node):
		key, _ := coresyntaxast.StaticPropertyName(node.Name(), nil)
		if key == "toObject" || ((key == "virtuals" || key == "getters") &&
			!(ast.IsPropertyAssignment(node) && node.Initializer().Kind == ast.KindFalseKeyword)) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, changesConvertedOutput)
}
