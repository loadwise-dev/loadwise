package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var testAddressBinding = regexp.MustCompile(`^test(?:Email|Mail)(?:Address|Recipient)?$`)
var sendTestAction = regexp.MustCompile(`^sendTest(?:Email|Mail)\(\s*\)$`)
var saveMailSettings = regexp.MustCompile(`^(?:save|update)(?:Email|Mail|Smtp)Settings\(\s*\)$`)

// A test delivery button can sit beside a user's own address. Require a
// dedicated test address and a separate settings form submission.
func testMailRecipient(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	model, _ := template.StaticAttributeText(element, "ng-model")
	if !testAddressBinding.MatchString(model) || template.HasAttribute(element, "form") || len(ancestors) == 0 {
		return false
	}
	controls := ancestors[len(ancestors)-1].Children
	if len(controls) != 2 || controls[0] != element {
		return false
	}
	button := controls[1]
	if button.TagName == "span" && len(button.Children) == 1 {
		button = button.Children[0]
	}
	action, _ := template.StaticAttributeText(button, "ng-click")
	if button.TagName != "button" || !template.IsStaticValue(button, "type", "button") || template.HasAttribute(button, "form") || !sendTestAction.MatchString(action) {
		return false
	}
	for index := len(ancestors) - 1; index >= 0; index-- {
		if form := ancestors[index]; form.TagName == "form" {
			submit, _ := template.StaticAttributeText(form, "ng-submit")
			return saveMailSettings.MatchString(submit)
		}
	}
	return false
}

var switchState = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)
var emptyChangeHandler = regexp.MustCompile(`^\(\s*\)\s*=>\s*\{\s*\}$`)

// Keep the finding for review: avoiding tab and pointer input does not
// establish that assistive technology ignores the nested checkbox.
func mirrorsSwitch(element *template.MarkupElement, context *RuleContext) bool {
	if element.TagName != "input" || !template.IsStaticValue(element, "type", "checkbox") ||
		!template.MaySupplyName(element, "name") || len(context.Ancestors) == 0 {
		return false
	}
	button := context.Ancestors[len(context.Ancestors)-1]
	if button.TagName != "button" || template.ExplicitRole(button) != "switch" || !template.HasAttribute(button, "onclick") {
		return false
	}
	written := func(node *template.MarkupElement, name string) string {
		return strings.TrimSpace(template.WrittenValue(context.Document, template.AttributeNamed(node, name)))
	}
	state := template.AttributeNamed(element, "checked")
	switchStatus := template.AttributeNamed(button, "aria-checked")
	if state == nil || switchStatus == nil || state.Value.Kind != dynamicValueKind || switchStatus.Value.Kind != dynamicValueKind {
		return false
	}
	checked := written(element, "checked")
	return switchState.MatchString(checked) && checked == written(button, "aria-checked") &&
		written(element, "tabindex") == "-1" && emptyChangeHandler.MatchString(written(element, "onchange")) &&
		hiddenMirrorStyle(written(element, "style"))
}

// Reject spreads and computed keys that could override the hiding declarations.
func hiddenMirrorStyle(style string) bool {
	if !strings.HasPrefix(style, "{") || !strings.HasSuffix(style, "}") {
		return false
	}
	var transparent, ignoresPointer bool
	for property := range strings.SplitSeq(style[1:len(style)-1], ",") {
		key, value, _ := strings.Cut(strings.TrimSpace(property), ":")
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "opacity":
			transparent = value == "0"
		case "pointerEvents":
			ignoresPointer = value == "'none'" || value == `"none"`
		case "position", "width", "height", "margin", "":
			continue
		default:
			return false
		}
	}
	return transparent && ignoresPointer
}
