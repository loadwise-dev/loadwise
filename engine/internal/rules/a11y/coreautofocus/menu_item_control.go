package coreautofocus

import (
	"slices"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const menuItemReason = "An item in a menu that a named button opens makes the same call, so the keyboard already has the action."

// The parts of a menu that opens from a button. A context menu opens with the pointer, so it does not count.
var (
	droppedItem = regexp.MustCompile(`^(?:Dropdown)?Menu\.?Item$`)
	menuRoot    = regexp.MustCompile(`^(?:Dropdown)?Menu(?:\.?Root)?$`)
	menuTrigger = regexp.MustCompile(`^(?:Dropdown)?Menu\.?(?:Trigger|Target)$`)
	menuPart    = regexp.MustCompile(`^(?:Dropdown)?Menu\.?(?:Content|Portal|Positioner|Popup|Dropdown|Group)$`)
)

func isDroppedItem(control *template.MarkupElement) bool {
	return droppedItem.MatchString(control.TagName)
}

func isMenuRoot(part *template.MarkupElement) bool { return menuRoot.MatchString(part.TagName) }

// letsMenuItemShow reports that a named button opens the menu which stands at an index of the item's path, and that
// only parts of the menu lie between the two.
func letsMenuItemShow(item *callingControl, root int, context *RuleContext) bool {
	menu := item.path[root]
	inside := item.path[:root+1]
	return staysVisible(menu, context) &&
		!slices.ContainsFunc(item.path[root+1:], func(part *template.MarkupElement) bool {
			return !menuPart.MatchString(part.TagName) || !staysVisible(part, context)
		}) &&
		slices.ContainsFunc(menu.Children, func(trigger *template.MarkupElement) bool {
			// A trigger is refused by its name elsewhere, because it opens something of its own.
			drawn := *trigger
			drawn.TagName = "div"
			if !menuTrigger.MatchString(trigger.TagName) || !staysVisible(&drawn, context) {
				return false
			}
			around := append(slices.Clone(inside), trigger)
			return slices.ContainsFunc(trigger.Children, func(button *template.MarkupElement) bool {
				asked, readable := enabledTerms(button, context.Document)
				return isButton(button) && alwaysShowsIn(menu, button, inside[:root], around, context) && readable && len(asked) == 0 &&
					isOperable(button, around, context) && namingOf(button, around, context) == hasName
			})
		})
}

// alwaysShowsIn reports a part that no condition or list between it and the menu can leave out.
func alwaysShowsIn(menu, part *template.MarkupElement, aroundMenu, aroundPart []*template.MarkupElement, context *RuleContext) bool {
	_, shown := renderedParts(menu, part, aroundMenu, aroundPart, context)
	return shown.known && !shown.inLoop && len(shown.terms) == 0
}
