// Port of lib/accessibility/document-reference-rules.ts.
package coreautofocus

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

// DocumentIds is the TS ReadonlyMap<string, readonly MarkupElement[]>; nil is the TS undefined. It is only read by key.
type DocumentIds map[string][]*template.MarkupElement

const maxTargetsPerId = 2

// DocumentReferenceContext is declared here, not in model: model cannot name the template package's MarkupElement.
type DocumentReferenceContext struct {
	Document      *template.MarkupDocument
	Ancestors     []*template.MarkupElement
	DocumentIds   DocumentIds
	SvgVisibility map[*template.MarkupElement]*SvgVisibility
}

// SvgVisibility is declared here, not in model (see DocumentReferenceContext).
type SvgVisibility struct {
	MayHide              bool
	HiddenByPresentation bool
}

func isUncertainMarkup(element *template.MarkupElement) bool {
	return !element.IsIntrinsic ||
		element.HasSpreadAttributes ||
		element.IsConditional ||
		element.TagName == "template"
}

// The tokenizer keeps attribute source text, including numeric and named HTML references.
var possibleCharacterReference = jsre.MustCompile(`&(?:#(?:x[\da-f]|\d)|[a-z])`, "i")
var inlineDisplayNone = jsre.MustCompile(`(?:^|;)\s*display\s*:\s*none\s*(?:!\s*important\s*)?(?:;|$)`, "i")
var inlineVisibility = jsre.MustCompile(`(?:^|;)\s*visibility\s*:([^;]+)`, "gi")
var visibleValue = jsre.MustCompile(`^\s*visible\s*(?:!\s*important\s*)?$`, "i")
var idRefSeparator = jsre.MustCompile(`[\t\n\f\r ]+`, "")

// ARIA 1.3 adds `image` as a synonym of `img`, so either names an SVG that must have an accessible name.
var imageRoles = []string{"img", "image"}

func styleMayHide(element *template.MarkupElement) bool {
	attribute := template.AttributeNamed(element, "style")
	if attribute == nil {
		return false
	}
	style := attribute.Value
	if style.Kind == template.MarkupValueDynamic {
		return true
	}
	text := style.Text
	// Comments can separate CSS tokens. Defer styles whose visibility needs a CSS parser.
	if jskit.IndexOf(text, "/*") >= 0 || inlineDisplayNone.Test(text) {
		return true
	}
	for _, match := range inlineVisibility.All(text) {
		value, matched := match.Group(1)
		if matched && jskit.Trim(value) != "" && !visibleValue.Test(value) {
			return true
		}
	}
	return false
}

func elementVisibility(element *template.MarkupElement, cache map[*template.MarkupElement]*SvgVisibility) *SvgVisibility {
	if known, found := cache[element]; found {
		return known
	}
	visibility := &SvgVisibility{
		MayHide: isUncertainMarkup(element) || template.IsPossiblyHidden(element) || styleMayHide(element),
		HiddenByPresentation: template.IsStaticValue(element, "display", "none") ||
			template.IsStaticValue(element, "visibility", "hidden") ||
			template.IsStaticValue(element, "visibility", "collapse"),
	}
	cache[element] = visibility
	return visibility
}

// SvgAncestorMayHide: mayHide is nil when the TS default parameter applies.
func SvgAncestorMayHide(ancestors []*template.MarkupElement, cache map[*template.MarkupElement]*SvgVisibility, mayHide func(element *template.MarkupElement) bool) bool {
	if mayHide == nil {
		mayHide = func(element *template.MarkupElement) bool { return elementVisibility(element, cache).MayHide }
	}
	inSvg := false
	for _, ancestor := range ancestors {
		visibility := elementVisibility(ancestor, cache)
		if mayHide(ancestor) {
			return true
		}
		inSvg = inSvg || ancestor.TagName == "svg"
		if inSvg && visibility.HiddenByPresentation {
			return true
		}
		// The presentation attribute has no effect on HTML descendants of foreignObject.
		if ancestor.TagName == "foreignobject" {
			inSvg = false
		}
	}
	return false
}

func SvgImageMissingName(element *template.MarkupElement, context *DocumentReferenceContext) []*rule.Finding {
	document, ancestors, documentIds, svgVisibility := context.Document, context.Ancestors, context.DocumentIds, context.SvgVisibility
	if element.TagName != "svg" || isUncertainMarkup(element) {
		return []*rule.Finding{}
	}
	hasImageRole := false
	for _, role := range imageRoles {
		if template.IsStaticValue(element, "role", role) {
			hasImageRole = true
			break
		}
	}
	if !hasImageRole {
		return []*rule.Finding{}
	}
	visibility := elementVisibility(element, svgVisibility)
	if visibility.MayHide || visibility.HiddenByPresentation || SvgAncestorMayHide(ancestors, svgVisibility, nil) {
		return []*rule.Finding{}
	}
	// A title attribute is a name source for an SVG image in axe-core and in browsers that read it as a tooltip.
	if template.MaySupplyName(element, "aria-label") || template.MaySupplyName(element, "title") {
		return []*rule.Finding{}
	}
	innerHtml := template.AttributeNamed(element, "dangerouslysetinnerhtml")
	if template.HasAttribute(element, "v-html") || (innerHtml != nil && innerHtml.Value.Kind == template.MarkupValueDynamic) {
		return []*rule.Finding{}
	}
	if LabelledByMaySupplyName(element, documentIds) {
		return []*rule.Finding{}
	}
	for _, child := range element.Children {
		if child.TagName == "title" && (child.StaticText == nil || jskit.Trim(*child.StaticText) != "") {
			return []*rule.Finding{}
		}
	}
	return []*rule.Finding{
		template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
			"a11y-svg-image-missing-name",
			"This SVG is exposed as an image but has no accessible name. Add a meaningful title or ARIA label.",
		),
	}
}

func idRefTokens(value string) []string {
	// HTML space-separated tokens recognize only ASCII whitespace.
	tokens := []string{}
	seen := map[string]bool{}
	for _, token := range idRefSeparator.Split(value) {
		if token == "" || seen[token] {
			continue
		}
		seen[token] = true
		tokens = append(tokens, token)
	}
	return tokens
}

// A blank aria-labelledby names nothing, and neither does one whose IDs a complete document proves absent; elsewhere the
// target may be rendered by another file.
func LabelledByMaySupplyName(element *template.MarkupElement, documentIds DocumentIds) bool {
	reference := template.AttributeNamed(element, "aria-labelledby")
	if reference == nil {
		return false
	}
	if reference.Value.Kind == template.MarkupValueDynamic {
		return true
	}
	for _, token := range idRefTokens(reference.Value.Text) {
		if documentIds == nil || possibleCharacterReference.Test(token) {
			return true
		}
		if _, found := documentIds[token]; found {
			return true
		}
	}
	return false
}

func InvalidIdReference(element *template.MarkupElement, context *DocumentReferenceContext) []*rule.Finding {
	document, documentIds := context.Document, context.DocumentIds
	findings := []*rule.Finding{}
	if documentIds == nil {
		return findings
	}
	names := []string{"aria-labelledby", "aria-describedby"}
	if element.TagName == "label" {
		names = []string{"for", "aria-labelledby", "aria-describedby"}
	}
	for _, name := range names {
		attribute := template.AttributeNamed(element, name)
		if attribute == nil || attribute.Value.Kind != template.MarkupValueStatic || possibleCharacterReference.Test(attribute.Value.Text) {
			continue
		}
		var tokens []string
		if name == "for" {
			if attribute.Value.Text != "" {
				tokens = []string{attribute.Value.Text}
			}
		} else {
			tokens = idRefTokens(attribute.Value.Text)
		}
		for _, token := range tokens {
			targets := documentIds[token]
			if len(targets) == 1 || (name == "for" && len(targets) == 0) {
				continue
			}
			description := "has no matching ID"
			if len(targets) > 0 {
				description = "matches multiple IDs"
			}
			invalid := template.Finding(document, template.LineColumn{Line: attribute.Line, Column: attribute.Column},
				"a11y-invalid-id-reference",
				name+" refers to \""+token+"\", which "+description+" in this document.",
			)
			if len(targets) > 0 {
				related := make([]any, 0, len(targets))
				for _, target := range targets {
					related = append(related, rule.NewObject().Set("file", document.File).Set("line", target.Line).Set("column", target.Column))
				}
				invalid.Set("related", related)
			}
			findings = append(findings, invalid)
		}
	}
	return findings
}

// IndexCompleteDocumentIds returns nil when the TS returns undefined.
func IndexCompleteDocumentIds(document *template.MarkupDocument, includesOtherTemplates bool) DocumentIds {
	if includesOtherTemplates || len(document.Roots) != 1 {
		return nil
	}
	html := document.Roots[0]
	hasBody := false
	for _, child := range html.Children {
		if child.TagName == "body" {
			hasBody = true
			break
		}
	}
	if html.TagName != "html" || !hasBody {
		return nil
	}
	ids := DocumentIds{}
	for _, element := range template.WalkElements(document.Roots) {
		attribute := template.AttributeNamed(element, "id")
		if isUncertainMarkup(element) || element.TagName == "script" || (attribute != nil && attribute.Value.Kind == template.MarkupValueDynamic) {
			return nil
		}
		if attribute == nil || attribute.Value.Text == "" {
			continue
		}
		id := attribute.Value.Text
		if possibleCharacterReference.Test(id) {
			return nil
		}
		targets, found := ids[id]
		// Two targets prove ambiguity, and bound the evidence attached to every reference.
		if !found {
			ids[id] = []*template.MarkupElement{element}
		} else if len(targets) < maxTargetsPerId {
			ids[id] = append(targets, element)
		}
	}
	return ids
}
