package corejsonreact

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const cardActionsWrapped = "antd's `Card` wraps each entry of `actions` in its own keyed `<li>`, so these elements are never siblings of one another."

// The releases whose `Card` is known to key each action itself.
var antdMajorsWrappingActions = []string{"3", "4", "5"}

// cardActionsReason holds when the mapped array is the whole `actions` list of an antd `Card`, or spread into it.
func cardActionsReason(call *ast.Node, context *rule.Context) string {
	tag := cardReceivingActions(call)
	if tag == nil || !ast.IsIdentifier(tag) {
		return ""
	}
	binding := coresyntaxast.ResolveImportedBinding(tag, context.Checker, nil)
	if binding == nil || binding.Module != "antd" || binding.Exported == nil || *binding.Exported != "Card" {
		return ""
	}
	if !declaresWrappingAntd(context) {
		return ""
	}
	return cardActionsWrapped
}

// An array nested as one entry of `actions` still needs keys, so only the list itself or a spread into it counts.
func cardReceivingActions(call *ast.Node) *ast.Node {
	value := call
	for parent := value.Parent; parent != nil; value, parent = parent, parent.Parent {
		switch parent.Kind {
		case ast.KindParenthesizedExpression:
		case ast.KindConditionalExpression:
			if parent.AsConditionalExpression().Condition == value {
				return nil
			}
		case ast.KindSpreadElement:
			if !ast.IsArrayLiteralExpression(parent.Parent) {
				return nil
			}
		case ast.KindArrayLiteralExpression:
			if !ast.IsSpreadElement(value) {
				return nil
			}
		case ast.KindJsxExpression:
			attribute := parent.Parent
			if !ast.IsJsxAttribute(attribute) || !ast.IsIdentifier(attribute.Name()) || attribute.Name().Text() != "actions" {
				return nil
			}
			return attribute.Parent.Parent.TagName()
		default:
			return nil
		}
	}
	return nil
}

func declaresWrappingAntd(context *rule.Context) bool {
	return secexposure.NearestManifestAnswer(context.FS(), context.File.FileName(), func(manifest secexposure.Manifest, _ string) (bool, bool) {
		rangeText, declared := secexposure.DeclaredRange(manifest, "antd")
		if !declared {
			return false, false
		}
		major, _, _ := strings.Cut(strings.TrimLeft(rangeText, "^~="), ".")
		return slices.Contains(antdMajorsWrappingActions, major), true
	})
}
