package coreautofocus

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Props for a part of the component that stands on the page whenever the component does.
var shownSlot = regexp.MustCompile(`^(?:actions?|buttons?|extra|header|footer|toolbar|(?:start|end|left|right|before|after|leading|trailing)(?:Icon|Content|Section|Element|Slot|Adornment|Actions?|Addon|Accessory|Component|Buttons?|Extra|Node)?)$`)

// Components that are closed at first, or a part of one, such as `DialogContent` and `ModalForm`.
var closedComponent = regexp.MustCompile(`Dialog|Modal|Drawer|Sheet|Popover|Popup|Popconfirm|Menu|Dropdown|Tooltip|HoverCard|Offcanvas|Flyout|Overlay|Lightbox|Collaps|Accordion|Disclosure|Tabs?$`)

func isClosedPart(part *template.MarkupElement) bool {
	return !part.IsIntrinsic && closedComponent.MatchString(part.TagName)
}

func isShownSlot(attribute *ast.Node) bool {
	return ast.IsJsxAttribute(attribute) && shownSlot.MatchString(attribute.Name().Text())
}

// showsSlot reports that the part is what the component is given for such a prop, as in `<Empty actions={<Button />} />`.
func showsSlot(component, part *template.MarkupElement, context *RuleContext) bool {
	if component.IsIntrinsic || isClosedPart(component) || !isScriptFile(context.Document.File) {
		return false
	}
	nodes := jsxNodes(context)
	around := nodes[offsetOf(component, context.Document)]
	for node := nodes[offsetOf(part, context.Document)]; node != nil && node != around; node = node.Parent {
		if ast.IsJsxAttribute(node) {
			return isShownSlot(node)
		}
	}
	return false
}
