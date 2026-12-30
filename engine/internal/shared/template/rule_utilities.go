package template

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// LineColumn is the TS `{ line, column }` position object (one-based).
type LineColumn struct {
	Line   int
	Column int
}

// Finding returns the finding object of one markup rule.
func Finding(document *MarkupDocument, at LineColumn, ruleID string, message string) *rule.Finding {
	return rule.NewFinding(document.File, at.Line, at.Column, ruleID, message)
}

// HasAttribute is hasAttribute.
func HasAttribute(element *MarkupElement, name string) bool {
	return AttributeNamed(element, name) != nil
}

// IsStaticValue is isStaticValue.
func IsStaticValue(element *MarkupElement, name string, expected string) bool {
	text, ok := StaticAttributeText(element, name)
	return ok && jskit.ToLowerCase(jskit.Trim(text)) == expected
}

// IsHiddenFromAssistiveTechnology: aria-hidden, even a computed one, takes the element out of what assistive
// technology reads.
func IsHiddenFromAssistiveTechnology(element *MarkupElement) bool {
	hidden := AttributeNamed(element, "aria-hidden")
	return hidden != nil && (hidden.Value.Kind == MarkupValueDynamic || jskit.ToLowerCase(jskit.Trim(hidden.Value.Text)) == "true")
}

// IsPossiblyHidden is isPossiblyHidden.
func IsPossiblyHidden(element *MarkupElement) bool {
	return HasAttribute(element, "hidden") || HasAttribute(element, "v-show") || IsHiddenFromAssistiveTechnology(element)
}

// MaySupplyName is maySupplyName.
func MaySupplyName(element *MarkupElement, name string) bool {
	attribute := AttributeNamed(element, name)
	return attribute != nil && (attribute.Value.Kind == MarkupValueDynamic || jskit.Trim(attribute.Value.Text) != "")
}

// ContentSettingAttributes is contentSettingAttributes.
var ContentSettingAttributes = []string{"v-html", "v-text", "innerhtml", "textcontent", "innertext"}

// IsCertainlyHidden: the element is certainly not shown or read: `hidden` and `aria-hidden="true"` written out. A
// computed one may be off, so it does not count here; isPossiblyHidden is the cautious reading. A style attribute can
// override `hidden` (display:block), so `hidden` alone is not conclusive on an element that has one.
func IsCertainlyHidden(element *MarkupElement) bool {
	_, hasStaticHidden := StaticAttributeText(element, "hidden")
	hiddenByAttribute := hasStaticHidden && !HasAttribute(element, "style")
	return hiddenByAttribute || IsStaticValue(element, "aria-hidden", "true")
}

type visibilityDeclaration struct {
	hidden    bool
	important bool
}

var cssWideValues = jskit.NewSet("initial", "inherit", "unset", "revert", "revert-layer", "revert-rule")

func inlineWinner(previous *visibilityDeclaration, next visibilityDeclaration) *visibilityDeclaration {
	if previous != nil && previous.important && !next.important {
		return previous
	}
	return &next
}

// isInlineStyleCharacter is the complement of `/[^\t\n\f\r a-z0-9_%#:;.,!-]/i` for one byte; a non-ASCII byte is
// outside the set, as in JavaScript (the i flag without u folds no non-ASCII character onto ASCII).
func isInlineStyleCharacter(character byte) bool {
	switch {
	case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z', character >= '0' && character <= '9':
		return true
	}
	return strings.IndexByte("\t\n\f\r _%#:;.,!-", character) >= 0
}

// isStyleAttributeName is `/^style(?:$|[.:])/.test(name)`.
func isStyleAttributeName(name string) bool {
	return name == "style" || strings.HasPrefix(name, "style.") || strings.HasPrefix(name, "style:")
}

// HiddenStyleTarget is the TS `target: 'self' | 'descendants'` parameter of hasHiddenInlineStyle.
type HiddenStyleTarget string

const (
	HiddenStyleSelf        HiddenStyleTarget = "self"
	HiddenStyleDescendants HiddenStyleTarget = "descendants"
)

// HasHiddenInlineStyle is hasHiddenInlineStyle; pass HiddenStyleSelf for the TS default target.
func HasHiddenInlineStyle(element *MarkupElement, requiresPriority bool, target HiddenStyleTarget) bool {
	style, ok := StaticAttributeText(element, "style")
	if !ok || style == "" {
		return false
	}
	styleAttributes := 0
	for _, attribute := range element.Attributes {
		if isStyleAttributeName(attribute.Name) {
			styleAttributes++
		}
	}
	if styleAttributes != 1 {
		return false
	}
	return hiddenByDeclarations(style, requiresPriority, target)
}

func hiddenByDeclarations(style string, requiresPriority bool, target HiddenStyleTarget) bool {
	// Compound CSS values can contain semicolons. Only interpret simple literal declarations.
	for index := 0; index < len(style); index++ {
		if !isInlineStyleCharacter(style[index]) {
			return false
		}
	}
	var display *visibilityDeclaration
	var visibility *visibilityDeclaration
	for declaration := range strings.SplitSeq(jskit.ToLowerCase(style), ";") {
		declarationParts := strings.Split(declaration, ":")
		if len(declarationParts) < 2 || len(declarationParts) > 2 {
			continue
		}
		rawProperty, rawValue := declarationParts[0], declarationParts[1]
		valueParts := strings.Split(rawValue, "!")
		token := valueParts[0]
		hasPriority := len(valueParts) > 1
		important := hasPriority && jskit.Trim(valueParts[1]) == "important"
		value := jskit.Trim(token)
		if value == "" || len(valueParts) > 2 || (hasPriority && !important) {
			continue
		}
		property := jskit.Trim(rawProperty)
		reset := cssWideValues.Has(value)
		if property == "all" && reset {
			display = inlineWinner(display, visibilityDeclaration{hidden: false, important: important})
			visibility = inlineWinner(visibility, visibilityDeclaration{hidden: false, important: important})
		}
		if property == "display" {
			// A display value outside this small proof may make the iframe visible.
			display = inlineWinner(display, visibilityDeclaration{hidden: value == "none", important: important})
		}
		if property == "visibility" && (reset || value == "hidden" || value == "collapse" || value == "visible") {
			visibility = inlineWinner(visibility, visibilityDeclaration{hidden: value == "hidden" || value == "collapse", important: important})
		}
	}
	// A descendant can override inherited visibility, but cannot undo an ancestor's display:none.
	winners := []*visibilityDeclaration{display, visibility}
	if target == HiddenStyleDescendants {
		winners = winners[:1]
	}
	for _, winner := range winners {
		if winner != nil && winner.hidden && (!requiresPriority || winner.important) {
			return true
		}
	}
	return false
}

// IsPresentationalRole is isPresentationalRole.
func IsPresentationalRole(element *MarkupElement) bool {
	role := AttributeNamed(element, "role")
	if role == nil {
		return false
	}
	if role.Value.Kind == MarkupValueDynamic {
		return true
	}
	name, _ := ResolveRole(role)
	return name == "presentation" || name == "none"
}

func firstChildOrLabel(parent *MarkupElement, tagName string) *MarkupElement {
	for _, child := range parent.Children {
		if !child.IsIntrinsic || child.TagName == tagName {
			return child
		}
	}
	return nil
}

// IsFirstSummary is isFirstSummary; either argument may be nil.
func IsFirstSummary(parent *MarkupElement, branch *MarkupElement) bool {
	if parent == nil || parent.TagName != "details" || branch == nil || branch.TagName != "summary" {
		return false
	}
	// A component may render a summary before the first native summary in the source.
	return firstChildOrLabel(parent, "summary") == branch
}

// BlocksFocusBranch is blocksFocusBranch; branch may be nil.
func BlocksFocusBranch(element *MarkupElement, branch *MarkupElement) bool {
	if element.TagName == "fieldset" && HasAttribute(element, "disabled") {
		return branch == nil || branch.TagName != "legend" || firstChildOrLabel(element, "legend") != branch
	}
	_, hasStaticOpen := StaticAttributeText(element, "open")
	return element.TagName == "details" && !hasStaticOpen && !IsFirstSummary(element, branch)
}

// MayBePresentationalControl: a native control retains its implicit role when focusable, including with
// tabindex="-1".
func MayBePresentationalControl(element *MarkupElement, ancestors []*MarkupElement) bool {
	if !IsPresentationalRole(element) {
		return false
	}
	if role := AttributeNamed(element, "role"); role != nil && role.Value.Kind == MarkupValueDynamic {
		return true
	}
	if HasAttribute(element, "disabled") || HasAttribute(element, "inert") {
		return true
	}
	for index, ancestor := range ancestors {
		branch := element
		if index+1 < len(ancestors) {
			branch = ancestors[index+1]
		}
		if HasAttribute(ancestor, "inert") || BlocksFocusBranch(ancestor, branch) {
			return true
		}
	}
	return false
}

// MayPreventTabFocus is mayPreventTabFocus; branch may be nil.
func MayPreventTabFocus(element *MarkupElement, branch *MarkupElement) bool {
	_, hasStaticOpen := StaticAttributeText(element, "open")
	return !element.IsIntrinsic ||
		element.HasSpreadAttributes ||
		HasAttribute(element, "hidden") ||
		HasAttribute(element, "inert") ||
		HasAttribute(element, "style") ||
		HasAttribute(element, "popover") ||
		HasAttribute(element, "v-show") ||
		element.TagName == "template" ||
		element.TagName == "datalist" ||
		element.TagName == "iframe" ||
		BlocksFocusBranch(element, branch) ||
		(element.TagName == "dialog" && !hasStaticOpen)
}
