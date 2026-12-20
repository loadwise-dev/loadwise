package maint

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// walkStep is the WalkStep a searchNodes visitor returns.
type walkStep int

const (
	walkContinue walkStep = iota
	walkSkipChildren
	walkStop
)

// searchNodes is analysis/walk.ts searchNodes: a preorder walk from root that prunes subtrees and stops at the first
// visit that asks to; it reports whether one did.
func searchNodes(root *ast.Node, visit func(node *ast.Node) walkStep) bool {
	pending := []*ast.Node{root}
	var children []*ast.Node
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		switch visit(node) {
		case walkStop:
			return true
		case walkSkipChildren:
			continue
		}
		children = children[:0]
		forEachChild(node, func(child *ast.Node) { children = append(children, child) })
		for index := len(children) - 1; index >= 0; index-- {
			pending = append(pending, children[index])
		}
	}
	return false
}

// forOwnNodes visits the nodes of root that run as part of it, skipping the bodies of nested functions and classes;
// a false visit skips the node's children.
func forOwnNodes(root *ast.Node, visit func(node *ast.Node) bool) {
	searchNodes(root, func(node *ast.Node) walkStep {
		if !visit(node) {
			return walkSkipChildren
		}
		if node != root && (functionWithBody(node) || ast.IsClassLike(node)) {
			return walkSkipChildren
		}
		return walkContinue
	})
}

func contains(outer *ast.Node, inner *ast.Node) bool {
	return inner.Pos() >= outer.Pos() && inner.End() <= outer.End() && sourceOf(inner) == sourceOf(outer)
}

func isAssignment(node *ast.Node) bool {
	return ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind)
}

func isIncrement(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindPrefixUnaryExpression:
		operator := node.AsPrefixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	case ast.KindPostfixUnaryExpression:
		operator := node.AsPostfixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	return false
}

func incrementOperand(node *ast.Node) *ast.Node {
	if node.Kind == ast.KindPrefixUnaryExpression {
		return node.AsPrefixUnaryExpression().Operand
	}
	return node.AsPostfixUnaryExpression().Operand
}

// bindingList is the variable declaration list a declaration or binding element belongs to; nil for other
// declarations.
func bindingList(declaration *ast.Node) *ast.Node {
	node := declaration
	for node != nil && (node.Kind == ast.KindBindingElement || node.Kind == ast.KindObjectBindingPattern ||
		node.Kind == ast.KindArrayBindingPattern) {
		node = parent(node)
	}
	if node != nil && ast.IsVariableDeclaration(node) {
		return parent(node)
	}
	return nil
}

func symbolOf(typeChecker *checker.Checker, identifier *ast.Node) *ast.Symbol {
	owner := parent(identifier)
	if owner != nil && owner.Kind == ast.KindShorthandPropertyAssignment && owner.Name() == identifier {
		return typeChecker.GetShorthandAssignmentValueSymbol(owner)
	}
	return typeChecker.GetSymbolAtLocation(identifier)
}

// declarationOfSymbol is `symbol.valueDeclaration ?? symbol.declarations?.[0]`.
func declarationOfSymbol(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// jumpTarget is the statement a break or continue leaves: by label, or the nearest loop (or switch, for break).
func jumpTarget(jump *ast.Node) *ast.Node {
	var label *ast.Node
	if jump.Kind == ast.KindBreakStatement {
		label = jump.AsBreakStatement().Label
	} else {
		label = jump.AsContinueStatement().Label
	}
	for node := parent(jump); node != nil; node = parent(node) {
		if functionWithBody(node) {
			return nil
		}
		if label != nil {
			if node.Kind == ast.KindLabeledStatement && node.AsLabeledStatement().Label.Text() == label.Text() {
				return node
			}
		} else if ast.IsIterationStatement(node, false) || (jump.Kind == ast.KindBreakStatement && node.Kind == ast.KindSwitchStatement) {
			return node
		}
	}
	return nil
}

// leavesFunction: the statement cannot run inside a function of its own unchanged.
func leavesFunction(statement *ast.Node) bool {
	blocked := false
	forOwnNodes(statement, func(node *ast.Node) bool {
		if blocked {
			return false
		}
		switch {
		case node.Kind == ast.KindReturnStatement || node.Kind == ast.KindAwaitExpression ||
			node.Kind == ast.KindYieldExpression || node.Kind == ast.KindFunctionDeclaration ||
			(node.Kind == ast.KindForOfStatement && node.AsForInOrOfStatement().AwaitModifier != nil):
			blocked = true
		case ast.IsBreakOrContinueStatement(node):
			target := jumpTarget(node)
			if target == nil {
				target = parent(statement)
			}
			blocked = !contains(statement, target)
		case node.Kind == ast.KindVariableDeclarationList:
			// var is visible to the rest of the function, and `await using` awaits when the block ends.
			blocked = node.Flags&ast.NodeFlagsBlockScoped == 0 || node.Flags&ast.NodeFlagsAwaitUsing == ast.NodeFlagsAwaitUsing
		case node.Kind == ast.KindCallExpression && node.Expression().Kind == ast.KindSuperKeyword:
			blocked = true
		}
		return !blocked
	})
	return blocked
}

func isMemberName(identifier *ast.Node) bool {
	owner := parent(identifier)
	if owner.Kind == ast.KindQualifiedName {
		return owner.AsQualifiedName().Right == identifier
	}
	switch owner.Kind {
	case ast.KindPropertyAccessExpression, ast.KindPropertyAssignment, ast.KindMethodDeclaration, ast.KindPropertyDeclaration:
		return owner.Name() == identifier
	}
	return false
}

type receiverKind int

const (
	receiverNone receiverKind = iota
	receiverThis
	receiverBlocked
)

// receiverUse is how the statement uses its function's own `this`, looking through arrows.
func receiverUse(statement *ast.Node) receiverKind {
	usesReceiver := false
	blocked := searchNodes(statement, func(node *ast.Node) walkStep {
		if node != statement && ((functionWithBody(node) && node.Kind != ast.KindArrowFunction) || ast.IsClassLike(node)) {
			return walkSkipChildren
		}
		if node.Kind == ast.KindMetaProperty || (ast.IsIdentifier(node) && node.Text() == "arguments" && !isMemberName(node)) {
			return walkStop
		}
		if node.Kind == ast.KindThisKeyword || node.Kind == ast.KindSuperKeyword {
			usesReceiver = true
		}
		return walkContinue
	})
	if blocked {
		return receiverBlocked
	}
	if usesReceiver {
		return receiverThis
	}
	return receiverNone
}

// placement is where the new function goes.
type placement struct {
	method    bool
	container *ast.Node
}

func hasStaticModifier(node *ast.Node) bool {
	for _, modifier := range modifierNodes(node) {
		if modifier.Kind == ast.KindStaticKeyword {
			return true
		}
	}
	return false
}

// placementOf: a private method after a non-static class member, or a function after the top-level statement.
func placementOf(statement *ast.Node, receiver bool) (placement, bool) {
	for node := parent(statement); node != nil; node = parent(node) {
		if node.Kind == ast.KindArrowFunction {
			continue
		}
		var member *ast.Node
		if functionWithBody(node) || node.Kind == ast.KindPropertyDeclaration {
			member = node
		}
		if member != nil && parent(member) != nil && ast.IsClassLike(parent(member)) && member.Kind != ast.KindClassStaticBlockDeclaration {
			if !hasStaticModifier(member) {
				return placement{method: true, container: member}, true
			}
		}
		if functionWithBody(node) || ast.IsClassLike(node) || node.Kind == ast.KindClassStaticBlockDeclaration {
			break
		}
	}
	if receiver {
		return placement{}, false
	}
	top := statement
	for parent(top) != nil && parent(top).Kind != ast.KindSourceFile {
		top = parent(top)
	}
	if parent(top) != nil {
		return placement{container: top}, true
	}
	return placement{}, false
}

// statementsOf is the statement list a block, source file, module block or case clause holds.
func statementsOf(node *ast.Node) ([]*ast.Node, bool) {
	switch node.Kind {
	case ast.KindBlock, ast.KindSourceFile, ast.KindModuleBlock, ast.KindCaseClause, ast.KindDefaultClause:
		return tsx.Statements(node), true
	}
	return nil, false
}

func indexOfNode(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}
