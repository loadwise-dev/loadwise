// Port of lib/accessibility/jsx-attribute-value.ts.
package a11ycore

import (
	"strings"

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
		if name == "tabindex" && strings.Contains(text, "&") {
			text = template.DecodeCharacterReferences(text, nil)
		}
		return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: text}
	}
	if !ast.IsJsxExpression(initializer) || initializer.AsJsxExpression().Expression == nil {
		return template.MarkupAttributeValue{Kind: template.MarkupValueDynamic}
	}
	value := unwrapExpression(initializer.AsJsxExpression().Expression)
	if name == "style" {
		if styleText, isStyle := staticStyleText(value, staticExpressionText); isStyle {
			return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: styleText}
		}
	}
	// Native boolean false is omitted by the caller; ARIA booleans are serialized as explicit tokens.
	if value.Kind == ast.KindTrueKeyword {
		return template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: "true"}
	}
	if strings.HasPrefix(name, "aria-") && value.Kind == ast.KindFalseKeyword {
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
