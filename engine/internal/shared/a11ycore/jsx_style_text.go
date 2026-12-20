// Port of lib/accessibility/jsx-style-text.ts.
package a11ycore

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// React ignores a style value with a priority or a second declaration in it, so such an object stays unread.
// `/[!;]/` of the TS: strings.ContainsAny does the same test.
const unreadableStyleValue = "!;"

// `backgroundColor` is written `background-color` in CSS; a custom property (`--gap`) keeps its spelling.
func cssPropertyName(key string) string {
	if strings.HasPrefix(key, "--") {
		return key
	}
	// `/[A-Z]/g` matches ASCII capitals only; every other byte is copied unchanged.
	var name strings.Builder
	for index := 0; index < len(key); index++ {
		character := key[index]
		if character >= 'A' && character <= 'Z' {
			name.WriteByte('-')
			name.WriteByte(character + ('a' - 'A'))
			continue
		}
		name.WriteByte(character)
	}
	return name.String()
}

// The CSS text of a JSX `style={{ display: 'none' }}` object whose keys and values are all literal, so rules read it
// like an HTML style attribute. The second result is false (undefined) for a computed key or value, a spread, a
// shorthand or a method. literalText returns false where the TS returns undefined.
func staticStyleText(expression *ast.Node, literalText func(value *ast.Node) (string, bool)) (string, bool) {
	if !ast.IsObjectLiteralExpression(expression) {
		return "", false
	}
	declarations := []string{}
	for _, property := range expression.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return "", false
		}
		name := property.Name()
		key, hasKey := "", false
		if ast.IsIdentifier(name) || ast.IsStringLiteral(name) {
			key, hasKey = name.Text(), true
		}
		value, hasValue := literalText(property.Initializer())
		if !hasKey || !hasValue || strings.ContainsAny(value, unreadableStyleValue) {
			return "", false
		}
		if key == "display" && strings.Contains(value, "(") {
			return "", false
		}
		declarations = append(declarations, cssPropertyName(key)+": "+value)
	}
	return strings.Join(declarations, "; "), true
}
