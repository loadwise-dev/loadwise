package corerules

import (
	"slices"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const neverDisplayedReason = "An inline `display: none` keeps this off the page and no script of the page shows elements, so screen readers skip it."

// Controls of these rules are also absent from the accessibility tree when they are not displayed.
var displayedElementRules = map[string]bool{
	"a11y-img-missing-alt":           true,
	"a11y-aria-role-missing-checked": true,
}

var notDisplayedStyle = regexp.MustCompile(`(?i)(?:^|;)\s*display\s*:\s*none\s*(?:!important\s*)?(?:;|$)`)

// Beside the writes that scriptShows lists: animations and widgets that bring an element back, and a style object that
// is kept or handed on.
var scriptReveals = regexp.MustCompile(`\.(?:toggle|fadeIn|fadeTo|fadeToggle|slideDown|slideToggle|animate|dialog|modal)\(|\.style\s*(?:[,;)\]}]|\n)`)

var importantDisplayRule = regexp.MustCompile(`(?i)display\s*:[^;}]*!important`)

// Attributes by which a framework controls the element that holds them.
var directiveAttribute = regexp.MustCompile(`^(?:[:@#*\[(]|x-|v-|ng-|data-(?:ng-|bind|show|style|attr))`)

// staysNotDisplayed asks for a style on the element itself, since code can move or copy what a hidden container holds,
// and for a complete page whose scripts are all read: a fragment may be shown by the page around it.
func staysNotDisplayed(element *template.MarkupElement, context *RuleContext) bool {
	style, _ := template.StaticAttributeText(element, "style")
	if !notDisplayedStyle.MatchString(style) || bindsStyle(element) || hasDisplayingClass(element) || hasDirective(element) {
		return false
	}
	text := context.Document.Text
	// A script's own string templates are no sign of a server that writes the page.
	if !plainHtmlFile.Test(context.Document.File) || !wholePage.MatchString(text) || loadsUnreadLibrary(context) ||
		template.ServerTemplateMarker.Test(scriptAndStyle.ReplaceAllString(text, " ")) {
		return false
	}
	if slices.ContainsFunc(pageStyles(context), func(rule styleRule) bool { return importantDisplayRule.MatchString(rule.body) }) {
		return false
	}
	return !scriptsMatch(context, inlineStyleAttribute, " ", scriptShows) && !scriptsMatch(context, inlineStyleAttribute, " ", scriptReveals)
}

func hasDirective(element *template.MarkupElement) bool {
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return directiveAttribute.MatchString(attribute.Name)
	})
}

// loadsUnreadLibrary is true for a page with a library that everyPageScript passes over. A slideshow or a lightbox shows
// pictures without a word in the page's own scripts.
func loadsUnreadLibrary(context *RuleContext) bool {
	return slices.ContainsFunc(template.WalkElements(context.Document.Roots), func(element *template.MarkupElement) bool {
		address, _ := template.StaticAttributeText(element, "src")
		return element.TagName == "script" && libraryScript.MatchString(address)
	})
}
