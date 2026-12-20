// Port of lib/accessibility/frame-head.ts.
package coreautofocus

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func isContentDocument(value *ast.Node) bool {
	return ast.IsPropertyAccessExpression(value) && value.Name().Text() == "contentDocument"
}

func initializedFromFrame(value *ast.Node, typeChecker *checker.Checker) bool {
	if isContentDocument(value) {
		return true
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) {
		return false
	}
	declarationList := tsx.Parent(declaration)
	if declarationList == nil || declarationList.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	initializer := tsx.Unreparse(declaration.Initializer())
	return initializer != nil && isContentDocument(initializer)
}

// stateInitializer returns (initial, true) when the TS returns an Expression or null (initial is nil for null), and
// (nil, false) when it returns undefined.
func stateInitializer(binding *ast.Node, typeChecker *checker.Checker) (*ast.Node, bool) {
	if !ast.IsVariableDeclaration(binding) {
		return nil, false
	}
	call := tsx.Unreparse(binding.Initializer())
	if call == nil || !ast.IsCallExpression(call) {
		return nil, false
	}
	hook := securitybindings.ImportedFrom(tsx.Unreparse(call.Expression()), typeChecker)
	if hook == nil || hook.Exported == nil || *hook.Exported != "useState" || (hook.Module != "react" && hook.Module != "preact/hooks") {
		return nil, false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil, true
	}
	initial := tsx.Unreparse(arguments[0])
	if initial.Kind == ast.KindNullKeyword {
		return nil, true
	}
	return initial, true
}

func frameDocumentState(value *ast.Node, component *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(value) {
		return false
	}
	valueSymbol := typeChecker.GetSymbolAtLocation(value)
	if valueSymbol == nil || valueSymbol.ValueDeclaration == nil {
		return false
	}
	binding := valueSymbol.ValueDeclaration
	if !ast.IsBindingElement(binding) {
		return false
	}
	pattern := tsx.Parent(binding)
	if pattern == nil || !ast.IsArrayBindingPattern(pattern) {
		return false
	}
	elements := pattern.Elements()
	if len(elements) < 2 {
		return false
	}
	document, setter := elements[0], elements[1]
	if binding != document || !ast.IsBindingElement(setter) || setter.Name() == nil || !ast.IsIdentifier(setter.Name()) {
		return false
	}
	setterName := setter.Name()
	setterSymbol := typeChecker.GetSymbolAtLocation(setterName)
	initial, hasInitial := stateInitializer(tsx.Parent(pattern), typeChecker)
	if !hasInitial || (initial != nil && !initializedFromFrame(initial, typeChecker)) {
		return false
	}
	assignedFrame := initial != nil
	assignedOther := false
	relmisc.WalkNodes(component, func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || node == setterName || typeChecker.GetSymbolAtLocation(node) != setterSymbol {
			return false
		}
		call := tsx.Parent(node)
		if call == nil || !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != node {
			assignedOther = true
			return false
		}
		arguments := tsx.Arguments(call)
		if len(arguments) > 0 && initializedFromFrame(tsx.Unreparse(arguments[0]), typeChecker) {
			assignedFrame = true
		} else {
			assignedOther = true
		}
		return false
	}, nil)
	return assignedFrame && !assignedOther
}

func frameHeadProperty(value *ast.Node) bool {
	return ast.IsPropertyAccessExpression(value) && value.Name().Text() == "head" && isContentDocument(tsx.Unreparse(value.Expression()))
}

func frameHeadField(component *ast.Node, field string) bool {
	var initial *ast.Node
	if index := slices.IndexFunc(component.Members(), func(member *ast.Node) bool {
		return ast.IsPropertyDeclaration(member) && ast.IsIdentifier(member.Name()) && member.Name().Text() == field
	}); index >= 0 {
		initial = tsx.Unreparse(component.Members()[index].Initializer())
	}
	if initial != nil && initial.Kind != ast.KindNullKeyword && !frameHeadProperty(initial) {
		return false
	}
	assignedFrame := initial != nil && frameHeadProperty(initial)
	assignedOther := false
	relmisc.WalkNodes(component, func(node *ast.Node) bool {
		if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			return false
		}
		left, right := tsx.Unreparse(node.AsBinaryExpression().Left), tsx.Unreparse(node.AsBinaryExpression().Right)
		if !ast.IsPropertyAccessExpression(left) ||
			tsx.Unreparse(left.Expression()).Kind != ast.KindThisKeyword ||
			left.Name().Text() != field {
			return false
		}
		if frameHeadProperty(right) {
			assignedFrame = true
		} else {
			assignedOther = true
		}
		return false
	}, nil)
	return assignedFrame && !assignedOther
}

func isFrameHead(value *ast.Node, component *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(value) {
		return false
	}
	if value.Name().Text() == "head" {
		expression := tsx.Unreparse(value.Expression())
		return initializedFromFrame(expression, typeChecker) || frameDocumentState(expression, component, typeChecker)
	}
	return ast.IsClassDeclaration(component) &&
		tsx.Unreparse(value.Expression()).Kind == ast.KindThisKeyword &&
		frameHeadField(component, value.Name().Text())
}
