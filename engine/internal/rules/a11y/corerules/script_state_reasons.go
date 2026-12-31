package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const (
	repeatedCorrectAttributeReason = "The element already has the correctly spelled attribute with the same value, so nothing is lost here. Check that scripts update the correct one."
	obsidianTooltipReason          = "This attribute is an option for the tooltip that Obsidian draws from aria-label, not a misspelled ARIA attribute."
	namedButtonContentReason       = "The button around this image has its own aria-label, and what is inside a button is not announced separately."
)

// The attributes Obsidian adds beside aria-label for its tooltips.
var obsidianTooltipAttributes = []string{"aria-label-classes", "aria-label-delay", "aria-label-position"}

// explainElementState marks a finding about a state or name that a script, a caller or a library already takes care of.
func explainElementState(result *rule.Finding, element *template.MarkupElement, context *RuleContext) {
	if result.String("contextualReason") != "" {
		return
	}
	if reason := elementStateReason(result, element, context); reason != "" {
		result.Set("contextualReason", reason)
	}
}

func elementStateReason(result *rule.Finding, element *template.MarkupElement, context *RuleContext) string {
	switch result.RuleID() {
	case "a11y-aria-role-missing-checked":
		if checkedByScript(element, context) {
			return scriptCheckedStateReason
		}
		if checkedByCallers(element, context) {
			return fallthroughCheckedStateReason
		}
	case "a11y-invalid-aria":
		return invalidAttributeReason(result, element, context)
	case "a11y-svg-image-missing-name":
		if slices.ContainsFunc(context.Ancestors, isLabelledButton) {
			return namedButtonContentReason
		}
		if isInsideNamedControl(element, context) {
			return namedControlReason
		}
	}
	return ""
}

// Roles whose content is not exposed on its own. Another role on a button, such as menuitem, exposes it again.
var rolesHidingContent = []string{"button", "checkbox", "menuitemcheckbox", "menuitemradio", "option", "radio", "switch", "tab"}

func isLabelledButton(element *template.MarkupElement) bool {
	label, _ := template.StaticAttributeText(element, "aria-label")
	if !element.IsIntrinsic || element.TagName != "button" || strings.TrimSpace(label) == "" {
		return false
	}
	attribute := template.AttributeNamed(element, "role")
	role, _ := template.ResolveRole(attribute)
	return attribute == nil || slices.Contains(rolesHidingContent, role)
}

// invalidAttributeReason reads the finding's own attribute, since an element may carry several unknown ones.
func invalidAttributeReason(result *rule.Finding, element *template.MarkupElement, context *RuleContext) string {
	for _, attribute := range element.Attributes {
		if attribute.Line != result.Line() || attribute.Column != result.Column() || !strings.HasPrefix(attribute.Name, "aria-") {
			continue
		}
		if repeatsCorrectAttribute(element, attribute) {
			return repeatedCorrectAttributeReason
		}
		if slices.Contains(obsidianTooltipAttributes, attribute.Name) && template.AttributeNamed(element, "aria-label") != nil && isObsidianPlugin(context) {
			return obsidianTooltipReason
		}
	}
	return ""
}

// repeatsCorrectAttribute is true when the suggested name is on the element with the same written value. A different
// value may be what the author meant, and it is lost.
func repeatsCorrectAttribute(element *template.MarkupElement, misspelled *template.MarkupAttribute) bool {
	suggestion, found := template.ClosestAttributeName(misspelled.Name)
	if !found || suggestion == misspelled.Name {
		return false
	}
	correct := template.AttributeNamed(element, suggestion)
	return correct != nil && correct.Value.Kind == staticValueKind && misspelled.Value.Kind == staticValueKind &&
		correct.Value.Text == misspelled.Value.Text
}

type obsidianPluginKey struct{}

// isObsidianPlugin reads the manifest every Obsidian plugin ships.
func isObsidianPlugin(context *RuleContext) bool {
	if context.FileSystem == nil || !isAbsolutePath(context.Document.File) {
		return false
	}
	return context.Document.Memo(obsidianPluginKey{}, func() any {
		directory := nearestPackage(context.FileSystem, context.Document.File)
		if directory == "" {
			return false
		}
		manifest, _ := context.FileSystem.ReadFile(tspath.CombinePaths(directory, "manifest.json"))
		return strings.Contains(manifest, `"minAppVersion"`)
	}).(bool)
}
