package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const (
	inertReason         = "This element is inside inert markup that no script here changes, so keyboard and screen reader users never reach it."
	keptHiddenReason    = "The `hidden` attribute and a `[hidden]` style keep this element off the page, and no script here shows it."
	invisibleReason     = "An ancestor's inline style makes this invisible and no script of the page changes it, so screen readers skip it."
	odooInvisibleReason = "Odoo's `o_invisible_modifier` class is `display: none`, so nobody meets this element."
)

const odooInvisibleClass = "o_invisible_modifier"

// The rules that ask for something only a person who reaches the element would need.
var reachedElementRules = map[string]bool{
	"a11y-button-missing-name":        true,
	"a11y-iframe-missing-title":       true,
	"a11y-input-missing-autocomplete": true,
	"a11y-missing-form-label":         true,
	"a11y-positive-tabindex":          true,
}

// Beside the attribute itself, any mention of `inert` in the page or its scripts may be what lifts it.
var inertWord = regexp.MustCompile(`\binert\b`)
var writtenInert = regexp.MustCompile(`(?i)\sinert(?:\s*=\s*(?:"[^"]*"|'[^']*'))?([\s/>])`)

// "visible" is also the class by which utility stylesheets show an element with priority.
var visibilityWrite = regexp.MustCompile(`(?i)visib|\.show\(|\.toggle\(|\.fadeIn\(|cssText|\.style\s*=[^=]|(?:Attribute|Attr)\(\s*['"]style`)
var invisibleStyle = regexp.MustCompile(`(?i)(?:^|;)\s*visibility\s*:\s*(?:hidden|collapse)\s*(?:!important\s*)?(?:;|$)`)
var inlineStyleAttribute = regexp.MustCompile(`(?i)\sstyle\s*=\s*(?:"[^"]*"|'[^']*')`)

func explainUnexposedElement(result *rule.Finding, element *template.MarkupElement, context *RuleContext) {
	reached := reachedElementRules[result.RuleID()]
	if result.String("contextualReason") != "" || !reached && !displayedElementRules[result.RuleID()] {
		return
	}
	chain := append(slices.Clip(context.Ancestors), element)
	if displayedElementRules[result.RuleID()] && staysNotDisplayed(element, context) {
		result.Set("contextualReason", neverDisplayedReason)
	} else if result.RuleID() == "a11y-aria-role-missing-checked" && hiddenAround(context) {
		result.Set("contextualReason", hiddenAroundReason)
	} else if reason := neverShownByOwnCode(chain, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := unexposedReason(chain, context); reached && reason != "" {
		result.Set("contextualReason", reason)
	}
}

// unexposedReason reads the element and its ancestors, outermost first.
func unexposedReason(chain []*template.MarkupElement, context *RuleContext) string {
	switch {
	case staysInert(chain, context):
		return inertReason
	case keptOutOfReach(chain, context):
		return outOfReachReason
	case staysInvisible(chain, context):
		return invisibleReason
	case keptByHiddenAttribute(chain, context):
		return keptHiddenReason
	case staysOdooInvisible(chain, context):
		return odooInvisibleReason
	case unrenderedInSelect(chain, context):
		return selectButtonReason
	case hiddenByOwnStylesheet(chain[len(chain)-1], context), hiddenByQualifiedStyle(chain, context):
		return ownStyleHiddenReason
	case hiddenPageFilePicker(chain[len(chain)-1], context):
		return pageHiddenPickerReason
	case controlHiddenByOwnStylesheet(chain[len(chain)-1], context):
		return ownStyleControlReason
	case isDisabledSpacer(chain[len(chain)-1], context):
		return disabledSpacerReason
	}
	return ""
}

func staysInert(chain []*template.MarkupElement, context *RuleContext) bool {
	held := slices.ContainsFunc(chain, func(element *template.MarkupElement) bool {
		return isStaticallyInert(element, context.Document) && onlyReadScriptsReach(element, context)
	})
	return held && !scriptsMatch(context, writtenInert, "$1", inertWord)
}

func isStaticallyInert(element *template.MarkupElement, document *template.MarkupDocument) bool {
	value, written := template.StaticAttributeText(element, "inert")
	// HTML boolean attributes apply by presence, even when written as inert="false".
	return written && (document.StandaloneHtml || value != "false")
}

func staysOdooInvisible(chain []*template.MarkupElement, context *RuleContext) bool {
	return slices.ContainsFunc(chain, hasOdooInvisibleClass) && !scriptsMatch(context, writtenClass, " ", odooInvisibleWord)
}

var writtenClass = regexp.MustCompile(`\sclass\s*=\s*(?:"[^"]*"|'[^']*')`)
var odooInvisibleWord = regexp.MustCompile(odooInvisibleClass)

func hasOdooInvisibleClass(element *template.MarkupElement) bool {
	class, _ := template.StaticAttributeText(element, "class")
	return slices.Contains(strings.Fields(class), odooInvisibleClass)
}

// staysInvisible needs the hiding style on an ancestor or the element, nothing below it that turns visibility on again,
// and every script of the page at hand.
func staysInvisible(chain []*template.MarkupElement, context *RuleContext) bool {
	outermost := slices.IndexFunc(chain, func(element *template.MarkupElement) bool {
		style, _ := template.StaticAttributeText(element, "style")
		return invisibleStyle.MatchString(style)
	})
	if outermost < 0 {
		return false
	}
	if bindsStyle(chain[outermost]) {
		return false
	}
	for _, element := range chain[outermost+1:] {
		style, _ := template.StaticAttributeText(element, "style")
		if bindsStyle(element) || strings.Contains(strings.ToLower(style), "visibility") && !invisibleStyle.MatchString(style) {
			return false
		}
	}
	for _, rule := range pageStyles(context) {
		if strings.Contains(rule.body, "visibility") {
			return false
		}
	}
	return onlyReadScriptsReach(chain[outermost], context) && !scriptsMatch(context, inlineStyleAttribute, " ", visibilityWrite)
}

// bindsStyle: a computed style beside or instead of the written one can say anything about visibility.
func bindsStyle(element *template.MarkupElement) bool {
	return element.HasSpreadAttributes || slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		name := strings.ToLower(attribute.Name)
		return attribute.Value.Kind == template.MarkupValueDynamic && strings.Contains(name, "style")
	})
}
