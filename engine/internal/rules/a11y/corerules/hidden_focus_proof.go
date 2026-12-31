package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const (
	unprovenRegionReason  = "The region around this control is hidden from assistive technology, and its markup suggests that it may also be off the screen while it is. Check that Tab cannot reach the control in that state."
	unprovenControlReason = "Nothing here shows that this control is on the screen while aria-hidden is set. Check whether a stylesheet or a script takes it off the page."
	hiddenFieldReason     = "A form field hidden from assistive technology usually stands behind another control and is often not displayed. Check that Tab cannot reach it."
)

// Words of a class name that say the element is off the page in some state.
var hidingWords = map[string]bool{
	"hidden": true, "hide": true, "collapse": true, "collapsed": true, "collapsible": true, "closed": true, "invisible": true,
}

// Words of a class name or an id for a part of a page that opens on demand and is taken off the screen when closed.
var openedOnDemandWords = map[string]bool{
	"modal": true, "dialog": true, "popup": true, "popover": true, "drawer": true, "offcanvas": true, "canvas": true, "sheet": true,
	"dropdown": true, "tooltip": true, "menu": true, "submenu": true, "flyout": true, "sidebar": true, "overlay": true, "lightbox": true,
	"tab": true, "tabpanel": true, "pane": true, "panel": true, "accordion": true, "carousel": true, "slide": true, "slider": true, "swiper": true, "toast": true,
}

// `none` says so only about the display: `select-none` and `outline-none` leave the element where it is.
var displayNoneClass = regexp.MustCompile(`(?i)^(?:[\w-]+-)?(?:d|display)-?none$`)

// Utilities that contain a hiding word and leave the element focusable.
var harmlessHidingClass = regexp.MustCompile(`^(?:overflow|backface|visually|scrollbar|border|outline)-|:`)
var classSeparator = regexp.MustCompile(`[^\w:-]+`)
var responsiveDisplay = regexp.MustCompile(`(?:^|\s)[\w-]+:(?:block|flex|grid|inline|inline-block|inline-flex|contents)(?:\s|$)`)
var classWord = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+`)

// Roles that carry no state. A tab panel, a dialog or a menu is hidden while something else is open.
var statelessRoles = []string{"", "none", "presentation", "image", "img", "group"}
var actionRoles = []string{"button", "link", "checkbox", "switch", "menuitem", "tab", "option"}

// Attributes through which a script finds the element, or that say it has an open state.
var stateHandle = regexp.MustCompile(`^(?:id|ref|bind:this|#.*|use:.*|x-ref|data-state|data-open|data-target|data-bs-.*|data-toggle|aria-modal|aria-expanded|css|sx)$`)

// unprovenDisplayReason says why the claim "Tab reaches this hidden control" is only a guess, "" when the markup bears
// it out. An aria-hidden region is most often also taken off the screen by a stylesheet this rule does not see, so
// a finding needs evidence that the control is displayed.
func unprovenDisplayReason(element *template.MarkupElement, context *RuleContext) string {
	if hasStaticAriaHidden(element) {
		return unprovenControl(element, context)
	}
	for index, region := range context.Ancestors {
		if hasStaticAriaHidden(region) && staysHidden(region, context) && !hasHidingClassWord(element, context) &&
			!slices.ContainsFunc(context.Ancestors[index+1:], func(inner *template.MarkupElement) bool { return hasHidingClassWord(inner, context) }) {
			return ""
		}
	}
	return unprovenRegionReason
}

// staysHidden: the region is on the screen with its aria-hidden, because its markup says that it is open or because it
// has no other state. A dialog that opens inside such a region stays hidden from assistive technology.
func staysHidden(region *template.MarkupElement, context *RuleContext) bool {
	if explicitlyDisplayedModal(region) || hasOpenStateClass(region) || template.IsStaticValue(region, "data-state", "open") ||
		template.IsStaticValue(region, "data-bs-show", "true") || template.HasAttribute(region, "open") ||
		displayedByOwnStyles(region, context) && !hiddenByPageStylesheet(region, context) {
		return true
	}
	return !hasClassWord(region, context, openedOnDemandWords) && !hasHidingClassWord(region, context) && !mayChangeState(region, context.Document)
}

// unprovenControl judges a control that carries aria-hidden itself. Opening the dialog or menu around it does not
// remove that, so the state of its ancestors does not matter.
func unprovenControl(element *template.MarkupElement, context *RuleContext) string {
	switch {
	case labelledControlTags[element.TagName] && mayStandBehindControl(element):
		return hiddenFieldReason
	case isFocusableRegion(element):
		return unprovenRegionReason
	case hasHidingClassWord(element, context), runByOutsideScript(element, context.Document):
		return unprovenControlReason
	}
	return ""
}

// mayStandBehindControl: custom selects, uploads and bot traps keep a native field that a class, or the script that
// finds it, takes off the page. A field with none of these is displayed.
func mayStandBehindControl(field *template.MarkupElement) bool {
	return template.IsStaticValue(field, "type", "file") || slices.ContainsFunc(field.Attributes, func(attribute *template.MarkupAttribute) bool {
		return attribute.Name == "name" || isClassAttribute(attribute) || stateHandle.MatchString(attribute.Name)
	})
}

// isFocusableRegion: a tab panel or a scroll area that takes focus itself. Its aria-hidden is a state of the region, not
// a mistake on one control.
func isFocusableRegion(element *template.MarkupElement) bool {
	switch element.TagName {
	case "button", "a", "area", "summary":
		return false
	}
	role := template.ExplicitRole(element)
	return !slices.Contains(actionRoles, role) && !template.HasAttribute(element, "onclick") &&
		(len(element.Children) > 0 || !slices.Contains(statelessRoles, role))
}

// runByOutsideScript: a button of a plain page with an id and no action of its own gets both from a script elsewhere,
// which commonly shows and hides it too.
func runByOutsideScript(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return document.StandaloneHtml && element.TagName == "button" && template.HasAttribute(element, "id") &&
		!slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
			return strings.HasPrefix(attribute.Name, "on") || strings.HasPrefix(attribute.Name, "ng-") || strings.HasSuffix(attribute.Name, "-dismiss")
		})
}

// mayChangeState is true when a script or a stylesheet has a way to take the region off the screen. The stylesheets of a
// plain page are out of sight, so there any class is one; a component that hid a region would also bind its aria-hidden.
func mayChangeState(region *template.MarkupElement, document *template.MarkupDocument) bool {
	attribute := template.AttributeNamed(region, "role")
	role, _ := template.ResolveRole(attribute)
	if attribute != nil && (attribute.Value.Kind == dynamicValueKind || !slices.Contains(statelessRoles, role)) {
		return true
	}
	return slices.ContainsFunc(region.Attributes, func(attribute *template.MarkupAttribute) bool {
		return stateHandle.MatchString(attribute.Name) || (isClassAttribute(attribute) && document.StandaloneHtml)
	})
}

func isClassAttribute(attribute *template.MarkupAttribute) bool {
	return strings.Contains(strings.ToLower(attribute.Name), "class")
}

// writtenClasses is every class the element is given, also the ones an expression picks between.
func writtenClasses(element *template.MarkupElement, document *template.MarkupDocument) string {
	var written strings.Builder
	for _, attribute := range element.Attributes {
		if !isClassAttribute(attribute) {
			continue
		}
		if attribute.Value.Kind == dynamicValueKind {
			written.WriteString(template.WrittenValue(document, attribute))
		} else {
			written.WriteString(attribute.Value.Text)
		}
		// `class:hidden={closed}` and `[class.hidden]="closed"` name the class in the attribute.
		if _, class, named := strings.Cut(strings.Trim(attribute.Name, ":[]"), "class"); named {
			written.WriteString(" " + strings.TrimLeft(class, ":."))
		}
		written.WriteByte(' ')
	}
	return written.String()
}

func classNames(element *template.MarkupElement, context *RuleContext) []string {
	return classSeparator.Split(writtenClasses(element, context.Document), -1)
}

func hasClassWord(element *template.MarkupElement, context *RuleContext, words map[string]bool) bool {
	return slices.ContainsFunc(classNames(element, context), func(class string) bool {
		return !harmlessHidingClass.MatchString(class) && slices.ContainsFunc(classWord.FindAllString(class, -1), func(word string) bool {
			return words[strings.ToLower(word)]
		})
	})
}

// hasHidingClassWord: `hidden md:flex` does not count, because the element is displayed on wide screens.
func hasHidingClassWord(element *template.MarkupElement, context *RuleContext) bool {
	hides := hasClassWord(element, context, hidingWords) || slices.ContainsFunc(classNames(element, context), displayNoneClass.MatchString)
	return (hides && !responsiveDisplay.MatchString(writtenClasses(element, context.Document))) ||
		ownStylesSet(element, context, "none")
}

// displayedByOwnStyles: a rule of the same file displays the region, and none there reacts to aria-hidden.
func displayedByOwnStyles(region *template.MarkupElement, context *RuleContext) bool {
	return !strings.Contains(context.Document.Text, "[aria-hidden") && ownStylesSet(region, context, "(?:block|flex|grid)")
}

// ownStylesSet reads the stylesheet of the same file for a rule that gives a class of the element this display.
func ownStylesSet(element *template.MarkupElement, context *RuleContext, display string) bool {
	text := context.Document.Text
	if !context.HasStylesheet || !strings.Contains(text, "display") {
		return false
	}
	return slices.ContainsFunc(classNames(element, context), func(class string) bool {
		return class != "" && strings.Contains(text, "."+class) && regexp.MustCompile(`\.`+regexp.QuoteMeta(class)+`(?:[^\w{}-][^{}]*)?\{[^{}]*display\s*:\s*`+display).MatchString(text)
	})
}
