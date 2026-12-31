package corejsonreact

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// itemFlow follows an array of elements through constants, private helpers and
// component props. A consumer that cannot be seen fails the whole flow.
type itemFlow struct {
	typeChecker *checker.Checker
	seen        map[*ast.Node]bool
	wrapped     bool
}

func everyConsumerWrapsItems(value *ast.Node, typeChecker *checker.Checker) bool {
	flow := &itemFlow{typeChecker: typeChecker, seen: map[*ast.Node]bool{}}
	return flow.safe(value) && flow.wrapped
}

func (flow *itemFlow) safe(value *ast.Node) bool {
	parent := value.Parent
	switch {
	case ast.IsParenthesizedExpression(parent), ast.IsAsExpression(parent), ast.IsSatisfiesExpression(parent), ast.IsNonNullExpression(parent):
		return flow.safe(parent)
	case ast.IsConditionalExpression(parent):
		return parent.AsConditionalExpression().Condition == value || flow.safe(parent)
	case ast.IsBinaryExpression(parent):
		return flow.safeOperand(value, parent.AsBinaryExpression())
	case ast.IsPrefixUnaryExpression(parent):
		return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	case ast.IsTypeOfExpression(parent):
		return true
	case ast.IsIfStatement(parent):
		return parent.Expression() == value
	case ast.IsElementAccessExpression(parent):
		// One element on its own needs no key.
		return parent.Expression() == value
	case ast.IsCallExpression(parent):
		// Only the function variant of a prop is callable, never the array.
		return parent.Expression() == value
	case ast.IsPropertyAccessExpression(parent):
		return parent.Expression() == value && flow.safeMember(parent)
	case ast.IsVariableDeclaration(parent):
		return parent.Initializer() == value && flow.safeConstant(parent)
	case ast.IsReturnStatement(parent):
		return flow.safeReturn(tsx.FindAncestor(parent, ast.IsFunctionLike))
	case ast.IsArrowFunction(parent):
		return parent.Body() == value && flow.safeReturn(parent)
	case ast.IsJsxExpression(parent):
		return flow.safeProp(parent)
	case ast.IsArrayLiteralExpression(parent):
		return hookDependency(value, flow.typeChecker)
	}
	return false
}

func (flow *itemFlow) safeOperand(value *ast.Node, binary *ast.BinaryExpression) bool {
	switch binary.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return binary.Left == value || flow.safe(binary.AsNode())
	case ast.KindBarBarToken, ast.KindQuestionQuestionToken:
		return flow.safe(binary.AsNode())
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsToken,
		ast.KindExclamationEqualsEqualsToken, ast.KindGreaterThanToken, ast.KindLessThanToken:
		return true
	}
	return false
}

func (flow *itemFlow) safeMember(member *ast.Node) bool {
	name := member.Name().Text()
	if name == "length" {
		return true
	}
	call := member.Parent
	if !ast.IsCallExpression(call) || call.Expression() != member {
		return false
	}
	args := tsx.Arguments(call)
	switch name {
	case "map":
		if !wrapsEachItem(inlineMapper(call), flow.typeChecker) {
			return false
		}
		flow.wrapped = true
		return true
	case "filter":
		return len(args) == 1 && coresyntaxast.IsUnshadowedGlobal(args[0], "Boolean", flow.typeChecker) && flow.safe(call)
	case "slice", "reverse":
		return flow.safe(call)
	}
	return false
}

func (flow *itemFlow) safeConstant(declaration *ast.Node) bool {
	if !coresyntaxast.IsConstDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	scope := privateScope(declaration.Parent.Parent)
	if scope == nil {
		return false
	}
	// Bindings can name themselves or each other, and one binding can be read many times.
	if flow.seen[declaration] {
		return true
	}
	flow.seen[declaration] = true
	for _, use := range coresyntaxast.ReferencesOf(declaration.Name(), scope, flow.typeChecker) {
		if !appendsItem(use) && !flow.safe(use) {
			return false
		}
	}
	return true
}

// A helper's callers are all visible only when the helper is not exported.
func (flow *itemFlow) safeReturn(helper *ast.Node) bool {
	if helper == nil || ast.HasSyntacticModifier(helper, ast.ModifierFlagsAsync) {
		return false
	}
	var name, scope *ast.Node
	switch {
	case ast.IsFunctionDeclaration(helper):
		name, scope = helper.Name(), privateScope(helper)
	case ast.IsVariableDeclaration(helper.Parent) && coresyntaxast.IsConstDeclaration(helper.Parent) && ast.IsIdentifier(helper.Parent.Name()):
		name, scope = helper.Parent.Name(), privateScope(helper.Parent.Parent.Parent)
	}
	if name == nil || scope == nil {
		return false
	}
	if flow.seen[helper] {
		return true
	}
	flow.seen[helper] = true
	uses := coresyntaxast.ReferencesOf(name, scope, flow.typeChecker)
	for _, use := range uses {
		if !ast.IsCallExpression(use.Parent) || use.Parent.Expression() != use || !flow.safe(use.Parent) {
			return false
		}
	}
	return len(uses) > 0
}

// privateScope is where every reference to a statement's binding must appear,
// or nil when other files can reach it.
func privateScope(statement *ast.Node) *ast.Node {
	if statement.Parent == nil || ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
		return nil
	}
	scope := statement.Parent
	if ast.IsBlock(scope) || ast.IsSourceFile(scope) && ast.IsExternalModule(scope.AsSourceFile()) {
		return scope
	}
	return nil
}

func (flow *itemFlow) safeProp(container *ast.Node) bool {
	if flow.seen[container] {
		return true
	}
	flow.seen[container] = true
	uses := receivingPropUses(container, flow.typeChecker)
	for _, use := range uses {
		if !flow.safe(use) {
			return false
		}
	}
	return len(uses) > 0
}
