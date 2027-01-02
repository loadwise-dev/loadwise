package a11ycore

import (
	"html"
	"strconv"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func unwrapExpression(expression *ast.Node) *ast.Node {
	expression = tsx.Unreparse(expression)
	if ast.IsParenthesizedExpression(expression) {
		return unwrapExpression(expression.Expression())
	}
	return expression
}

// staticExpressionText returns false where the TS returns undefined.
func staticExpressionText(expression *ast.Node) (string, bool) {
	inner := unwrapExpression(expression)
	if ast.IsStringLiteral(inner) || ast.IsNoSubstitutionTemplateLiteral(inner) || ast.IsNumericLiteral(inner) {
		return inner.Text(), true
	}
	if ast.IsPrefixUnaryExpression(inner) && ast.IsNumericLiteral(inner.AsPrefixUnaryExpression().Operand) {
		prefix := inner.AsPrefixUnaryExpression()
		if prefix.Operator == ast.KindMinusToken {
			return "-" + prefix.Operand.Text(), true
		}
		if prefix.Operator == ast.KindPlusToken {
			return prefix.Operand.Text(), true
		}
	}
	return "", false
}

// The JSX transformer requires a semicolon and lowercase x. Only decode
// numeric references and relevant names in its entity table, once per literal.
var jsxTokenReference = regexp.MustCompile(`&(?:#(?:[0-9]+|x[0-9a-fA-F]+)|amp|apos|quot|gt|lt|nbsp|ensp|emsp|thinsp);`)

func decodeJSXTokenReference(reference string) string {
	if reference[1] != '#' {
		return html.UnescapeString(reference)
	}
	// Match the transformer's signed 32-bit limit. HTML unescaping can wrap
	// an oversized number back into a valid ASCII token.
	digits, base := reference[2:len(reference)-1], 10
	if digits[0] == 'x' {
		digits, base = digits[1:], 16
	}
	code, err := strconv.ParseInt(digits, base, 32)
	if err != nil {
		return reference
	}
	return string(rune(code))
}

func attributeValue(attribute *ast.Node, name string) template.MarkupAttributeValue {
	initializer := attribute.AsJsxAttribute().Initializer
	// A valueless JSX attribute is `true`; React writes an ARIA one out as "true". Native booleans keep the empty
	// string, which the rules already read as present.
	if initializer == nil {
		if strings.HasPrefix(name, "aria-") {
			return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: "true"}
		}
		return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: ""}
	}
	if ast.IsStringLiteral(initializer) {
		text := initializer.Text()
		if (name == "aria-level" || name == "role" || name == "lang") && strings.Contains(text, "&") {
			text = jsxTokenReference.ReplaceAllStringFunc(text, decodeJSXTokenReference)
		} else if name == "tabindex" && strings.Contains(text, "&") {
			text = template.DecodeCharacterReferences(text, nil)
		}
		return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: text}
	}
	if !ast.IsJsxExpression(initializer) || initializer.AsJsxExpression().Expression == nil {
		return template.MarkupAttributeValue{Kind: template.MarkupValueDynamic}
	}
	value := skipOuterExpressions(initializer.AsJsxExpression().Expression)
	if name == "style" {
		if styleText, isStyle := staticStyleText(value, staticExpressionText); isStyle {
			return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: styleText}
		}
	}
	// React serializes false for enumerated contentEditable and ARIA states.
	if value.Kind == ast.KindTrueKeyword {
		return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: "true"}
	}
	if value.Kind == ast.KindFalseKeyword && (name == "contenteditable" || strings.HasPrefix(name, "aria-")) {
		return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: "false"}
	}
	text, isStatic := staticExpressionText(value)
	if !isStatic && name == "value" {
		if ast.IsIdentifier(value) {
			return template.MarkupAttributeValue{Kind: template.MarkupValueDynamic, ValueField: value.Text()}
		}
		if ast.IsPropertyAccessExpression(value) {
			return template.MarkupAttributeValue{Kind: template.MarkupValueDynamic, ValueField: value.Name().Text()}
		}
	}
	if !isStatic {
		return template.MarkupAttributeValue{Kind: template.MarkupValueDynamic}
	}
	return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: text}
}

// skipOuterExpressions is `ts.skipOuterExpressions(node)` with the default kinds. Go-only helper shared by the files
// of this unit.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(tsx.Unreparse(node), ast.OEKAll)
}
