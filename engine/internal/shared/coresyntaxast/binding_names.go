// Port of lib/shared/analysis/binding-names.ts.
package coresyntaxast

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// BindingNames is bindingNames(name, names). A nil names is the omitted argument (a new set).
func BindingNames(name *ast.Node, names *jskit.Set[string]) *jskit.Set[string] {
	if names == nil {
		names = jskit.NewSet[string]()
	}
	if name.Kind == ast.KindIdentifier {
		names.Add(name.Text())
		return names
	}
	// Native array patterns can represent a hole as an element with no binding name.
	for _, element := range name.Elements() {
		if element.Kind != ast.KindOmittedExpression && element.Name() != nil {
			BindingNames(element.Name(), names)
		}
	}
	return names
}

// AssignmentTargetNames is assignmentTargetNames(target, names, members). A destructuring leaf that is a member
// access writes a path, not a bare name, so a caller that tracks member writes passes members to collect leaves such
// as `({ next: state.next } = ...)`. A nil names is the omitted argument (a new set); a nil members is the omitted
// collector.
func AssignmentTargetNames(target *ast.Node, names *jskit.Set[string], members *jskit.Set[string]) *jskit.Set[string] {
	if names == nil {
		names = jskit.NewSet[string]()
	}
	node := target
	if ast.IsExpression(target) {
		node = ast.SkipOuterExpressions(target, ast.OEKAll)
	}
	switch {
	case node.Kind == ast.KindIdentifier:
		names.Add(node.Text())
		return names
	case node.Kind == ast.KindObjectLiteralExpression:
		for _, property := range node.Properties() {
			switch property.Kind {
			case ast.KindShorthandPropertyAssignment:
				names.Add(property.Name().Text())
			case ast.KindPropertyAssignment:
				AssignmentTargetNames(property.Initializer(), names, members)
			case ast.KindSpreadAssignment:
				AssignmentTargetNames(property.Expression(), names, members)
			}
		}
		return names
	case node.Kind == ast.KindArrayLiteralExpression:
		for _, element := range node.Elements() {
			if element.Kind == ast.KindOmittedExpression {
				continue
			}
			if element.Kind == ast.KindSpreadElement {
				AssignmentTargetNames(element.Expression(), names, members)
			} else {
				AssignmentTargetNames(element, names, members)
			}
		}
		return names
	case node.Kind == ast.KindBinaryExpression && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken:
		AssignmentTargetNames(node.AsBinaryExpression().Left, names, members)
		return names
	}
	if path, ok := MemberPath(node); ok && members != nil {
		members.Add(path)
	}
	return names
}

// MemberPath: `state.next` and `state['next']` both name the member path `state.next`, so a write to a member and a
// read of the same path are the same value. Bare identifiers are their own path. The second result is false where
// TypeScript returns undefined.
func MemberPath(target *ast.Node) (string, bool) {
	node := target
	if ast.IsExpression(target) {
		node = ast.SkipOuterExpressions(target, ast.OEKAll)
	}
	switch node.Kind {
	case ast.KindIdentifier:
		return node.Text(), true
	case ast.KindPropertyAccessExpression:
		owner, ok := MemberPath(node.Expression())
		if !ok {
			return "", false
		}
		return owner + "." + node.Name().Text(), true
	case ast.KindElementAccessExpression:
		owner, ok := MemberPath(node.Expression())
		var key *ast.Node
		if argument := node.AsElementAccessExpression().ArgumentExpression; argument != nil {
			key = ast.SkipOuterExpressions(argument, ast.OEKAll)
		}
		if !ok || key == nil || !ast.IsStringLiteralLike(key) {
			return "", false
		}
		return owner + "." + key.Text(), true
	}
	return "", false
}

// WriteFeedsRead: a write to a member path carries into a read of that exact path or of a deeper member of it, not
// into a read of the object that owns it.
func WriteFeedsRead(written string, read string) bool {
	return written == read || strings.HasPrefix(read, written+".")
}
