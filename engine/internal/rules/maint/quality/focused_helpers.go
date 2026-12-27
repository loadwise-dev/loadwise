package quality

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const focusModeReason = "This focus runs only when the helper is given the `only` mode, and nothing in this file gives it that mode."

// callsOwnFunction is for `const fit = (name) => ...` beside `fit("label")`: the call reaches the file's own function,
// not Jasmine's focused test. A local alias of a runner (`const fit = it.only`) is not a function written here, and a
// call that hands over a body (`fit("title", () => {})`) can still register a focused test through its wrapper.
func callsOwnFunction(call *ast.Node) bool {
	if slices.ContainsFunc(tsx.Arguments(call), isInlineFunction) {
		return false
	}
	name := call.Expression().Text()
	for scope := tsx.Parent(call); scope != nil; scope = tsx.Parent(scope) {
		if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) && !ast.IsModuleBlock(scope) {
			continue
		}
		for _, statement := range tsx.Statements(scope) {
			if body := ownFunctionBody(statement, name); body != nil {
				return !registersTests(body)
			}
		}
	}
	return false
}

// ownFunctionBody is the body of the function that statement declares under name, or nil.
func ownFunctionBody(statement *ast.Node, name string) *ast.Node {
	if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && statement.Name().Text() == name {
		return statement.Body()
	}
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	list := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList()
	for _, declaration := range list.Declarations.Nodes {
		value := declaration.Initializer()
		if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name && value != nil && isInlineFunction(value) {
			return value.Body()
		}
	}
	return nil
}

// registersTests is true for a wrapper that can focus a test itself.
func registersTests(body *ast.Node) bool {
	return maintanalysis.SearchNodes(body, func(node *ast.Node) model.WalkStep {
		if ast.IsIdentifier(node) && (focusableRunners[node.Text()] || jasmineFocused[node.Text()]) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// focusModeContext is the reason for a focused call inside `if (mode === 'only')` when no code in the file passes
// `only` as a value, or "".
func focusModeContext(source *ast.SourceFile, node *ast.Node) string {
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if !ast.IsIfStatement(parent) || parent.AsIfStatement().ThenStatement != child || !comparesToOnly(parent.Expression()) {
			continue
		}
		if passesOnlyValue(source) || !isHelperMode(parent, parent.Expression().AsBinaryExpression().Left.Text()) {
			return ""
		}
		return focusModeReason
	}
	return ""
}

// isHelperMode is true for a parameter or a local of a function around node. A mode of the whole module, such as an
// imported setting, is given its value somewhere else and focuses the file each time it loads.
func isHelperMode(node *ast.Node, name string) bool {
	for function := tsx.Parent(node); function != nil; function = tsx.Parent(function) {
		if ast.IsFunctionLike(function) && maintanalysis.SearchNodes(function, func(declaration *ast.Node) model.WalkStep {
			if (ast.IsParameterDeclaration(declaration) || ast.IsVariableDeclaration(declaration)) &&
				ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name {
				return model.WalkStepStop
			}
			return model.WalkStepContinue
		}) {
			return true
		}
	}
	return false
}

func comparesToOnly(condition *ast.Node) bool {
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	comparison := condition.AsBinaryExpression()
	return comparison.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken &&
		ast.IsIdentifier(comparison.Left) && isOnlyLiteral(comparison.Right)
}

func isOnlyLiteral(node *ast.Node) bool {
	return ast.IsStringLiteralLike(node) && node.Text() == "only"
}

// passesOnlyValue finds `'only'` anywhere but in a type or a strict comparison.
func passesOnlyValue(source *ast.SourceFile) bool {
	return maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		if !isOnlyLiteral(node) {
			return model.WalkStepContinue
		}
		parent := tsx.Parent(node)
		if ast.IsLiteralTypeNode(parent) || ast.IsBinaryExpression(parent) && comparesToOnly(parent) {
			return model.WalkStepContinue
		}
		return model.WalkStepStop
	})
}
