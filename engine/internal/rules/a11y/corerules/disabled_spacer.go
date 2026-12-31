package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const disabledSpacerReason = "This empty button is always disabled and the style of its component hides disabled buttons, so nobody meets it."

var disabledButtonSelector = regexp.MustCompile(`^(?:button)?((?:\.[\w-]+)*):disabled$`)

// The last part of a selector that may mean a button in its normal or disabled state.
var buttonSubject = regexp.MustCompile(`^(?:button|\*)?((?:\.[\w-]+)*)(?::disabled|\[disabled\]|:not\([^)]*\))*$`)
var noVisibility = regexp.MustCompile(`(?i)(?:^|;)\s*visibility\s*:\s*(?:collapse|hidden)\s*(?:!important\s*)?(?:;|$)`)
var noDisplay = regexp.MustCompile(`(?i)(?:^|;)\s*display\s*:\s*none\s*(?:!important\s*)?(?:;|$)`)
var givesVisibility = regexp.MustCompile(`(?i)(?:^|;)\s*visibility\s*:\s*(?:visible|var\()`)
var givesDisplay = regexp.MustCompile(`(?i)(?:^|;)\s*display\s*:\s*(?:[^n\s;]|n[^o])`)

// A script that writes the state enables the button, which then shows without a name.
var disabledWord = regexp.MustCompile(`\bdisabled\s*=[^=]|(?:Attribute|[aA]ttr|[pP]rop)\(\s*['"\x60]disabled`)
var writtenDisabled = regexp.MustCompile(`(?i)\sdisabled(?:\s*=\s*(?:"[^"]*"|'[^']*'|\{[^{}]*\}))?([\s/>])`)

// isDisabledSpacer: the button is written as disabled for good and empty, and a style of its component takes disabled
// buttons off the screen.
func isDisabledSpacer(element *template.MarkupElement, context *RuleContext) bool {
	if element.TagName != "button" || len(element.Children) > 0 || !isAlwaysDisabled(element) ||
		bindsClassOrStyle(element) || template.HasAttribute(element, "style") {
		return false
	}
	return styleHidesDisabled(element, pageStyles(context)) &&
		onlyReadScriptsReach(element, context) && !scriptsMatch(context, writtenDisabled, "$1", disabledWord)
}

func isAlwaysDisabled(element *template.MarkupElement) bool {
	// The JSX parser omits disabled={false}. A literal disabled="false" still disables the control.
	_, written := template.StaticAttributeText(element, "disabled")
	computed := slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return attribute.Value.Kind == template.MarkupValueDynamic && strings.Contains(strings.ToLower(attribute.Name), "disabled")
	})
	return written && !computed && !element.HasSpreadAttributes
}

// styleHidesDisabled is false when any rule that may mean the button gives back what the hiding rule takes.
func styleHidesDisabled(element *template.MarkupElement, rules []styleRule) bool {
	class, _ := template.StaticAttributeText(element, "class")
	takes := func(pattern *regexp.Regexp) bool {
		return slices.ContainsFunc(rules, func(rule styleRule) bool {
			return !rule.conditional && pattern.MatchString(rule.body) && rule.selects(disabledButtonSelector, class, strings.TrimSpace)
		})
	}
	gives := func(pattern *regexp.Regexp) bool {
		return slices.ContainsFunc(rules, func(rule styleRule) bool {
			return pattern.MatchString(rule.body) && rule.selects(buttonSubject, class, func(selector string) string {
				return lastCompound.FindString(strings.TrimSpace(selector))
			})
		})
	}
	return takes(noVisibility) && !gives(givesVisibility) || takes(noDisplay) && !gives(givesDisplay)
}

// selects: a selector has the wanted form, and the button holds the classes it asks for.
func (rule styleRule) selects(form *regexp.Regexp, class string, part func(string) string) bool {
	written := strings.Fields(class)
	return slices.ContainsFunc(rule.selectors, func(selector string) bool {
		found := form.FindStringSubmatch(part(selector))
		return found != nil && !slices.ContainsFunc(strings.FieldsFunc(found[1], func(letter rune) bool { return letter == '.' }), func(name string) bool {
			return !slices.Contains(written, name)
		})
	})
}
