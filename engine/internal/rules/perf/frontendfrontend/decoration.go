package frontendfrontend

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A status dot can be remounted without losing state or focus. Keep any
// potentially interactive, stateful or externally rendered child actionable.
func decorativeMarkerReason(component *ast.Node, typeChecker *checker.Checker) string {
	marker := false
	for _, item := range frontendlifecycle.ReturnedExpressions(component) {
		switch {
		case item.Kind == ast.KindNullKeyword:
			continue
		case ast.IsJsxSelfClosingElement(item):
		case ast.IsJsxElement(item) && hiddenMarker(item.AsJsxElement().OpeningElement):
		default:
			return ""
		}
		marker = true
	}
	if !marker {
		return ""
	}
	var couldHoldState func(*ast.Node) bool
	couldHoldState = func(node *ast.Node) bool {
		switch {
		case ast.IsJsxExpression(node) && !ast.IsJsxAttribute(tsx.Parent(node)):
			return true
		case ast.IsJsxOpeningElement(node) || ast.IsJsxSelfClosingElement(node):
			if !plainMarker(node) {
				return true
			}
		case ast.IsCallExpression(node):
			name, _ := collections.CalleeName(node)
			if strings.HasPrefix(name, "use") || name == "createElement" {
				return true
			}
			if imported, ok := collections.ImportedName(node.Expression(), typeChecker, collections.REACT_MODULES); ok && strings.HasPrefix(imported, "use") {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, couldHoldState)
	}
	if couldHoldState(component.Body()) {
		return ""
	}
	return "The component appears to render only a decorative marker, with no hooks, controls or refs. Check whether remounting it affects the interface."
}

func plainMarker(tag *ast.Node) bool {
	if !ast.IsIdentifier(tag.TagName()) {
		return false
	}
	switch tag.TagName().Text() {
	case "span", "div", "i", "b", "em", "small":
	default:
		return false
	}
	for _, attribute := range tag.Attributes().Properties() {
		if !ast.IsJsxAttribute(attribute) || !ast.IsIdentifier(attribute.Name()) {
			return false
		}
		switch attribute.Name().Text() {
		case "className", "style", "aria-hidden":
		default:
			return false
		}
	}
	return true
}

func hiddenMarker(tag *ast.Node) bool {
	for _, attribute := range tag.Attributes().Properties() {
		if !ast.IsJsxAttribute(attribute) || !ast.IsIdentifier(attribute.Name()) || attribute.Name().Text() != "aria-hidden" {
			continue
		}
		value := attribute.Initializer()
		if value == nil {
			return true
		}
		if ast.IsJsxExpression(value) {
			value = sharedmisc.UnwrapExpression(value.Expression())
		}
		return value != nil && (value.Kind == ast.KindTrueKeyword || ast.IsStringLiteralLike(value) && value.Text() == "true")
	}
	return false
}
