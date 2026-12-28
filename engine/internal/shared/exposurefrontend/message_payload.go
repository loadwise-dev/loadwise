package exposurefrontend

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func PropertyKey(property *ast.Node) *string {
	name := property.Name()
	if name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) {
		text := name.Text()
		return &text
	}
	return nil
}

func WildcardTargetOrigin(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return false
	}
	argument := secexposure.UnwrapAwaited(arguments[1])
	if argument == nil {
		return false
	}
	if ast.IsStringLiteralLike(argument) {
		return argument.Text() == "*"
	}
	if !ast.IsObjectLiteralExpression(argument) {
		return false
	}
	var targetOrigin *ast.Node
	for _, property := range argument.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		key := PropertyKey(property)
		if key != nil && *key == "targetOrigin" {
			targetOrigin = property
			break
		}
	}
	if targetOrigin == nil {
		return false
	}
	value := secexposure.UnwrapAwaited(targetOrigin.Initializer())
	return value != nil && ast.IsStringLiteralLike(value) && value.Text() == "*"
}

func hasSensitivePropertyName(member *ast.Node) bool {
	property := tsx.Parent(member)
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return false
	}
	key := PropertyKey(property)
	return key != nil && isSensitiveKey(*key)
}

// message is nil when the TS argument is undefined.
func CarriesSensitiveKey(message *ast.Node) bool {
	pending := []*ast.Node{}
	if message != nil {
		pending = append(pending, message)
	}
	for len(pending) > 0 {
		value := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		payload := secexposure.UnwrapAwaited(value)
		if !ast.IsObjectLiteralExpression(payload) && !ast.IsArrayLiteralExpression(payload) {
			continue
		}
		// Reading the payload can invoke a getter. Its body isn't a serialized value.
		if ast.IsObjectLiteralExpression(payload) && hasSensitiveGetter(payload) {
			return true
		}
		// Follow only serialized literal values, excluding overwritten fields and method bodies.
		for _, member := range secexposure.LiteralValues(payload) {
			if hasSensitivePropertyName(member) {
				return true
			}
			pending = append(pending, member)
		}
	}
	return false
}

func hasSensitiveGetter(object *ast.Node) bool {
	for _, property := range object.Properties() {
		if !ast.IsGetAccessorDeclaration(property) {
			continue
		}
		key := PropertyKey(property)
		name := ""
		if key != nil {
			name = *key
		}
		if isSensitiveKey(name) {
			return true
		}
	}
	return false
}
