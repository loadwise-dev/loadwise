package coreautofocus

import (
	"html"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// DocumentIds is the TS ReadonlyMap<string, readonly MarkupElement[]>; nil is the TS undefined. It is only read by key.
type DocumentIds map[string][]*template.MarkupElement

const maxTargetsPerId = 2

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

// givenContent renders what the caller puts between the tags.
var givenContent = regexp.MustCompile(`\{\s*(?:this\.)?(?:props\.)?children\b|\{@render\b|<slot\b|<ng-content\b`)

type svgCallerContentKey struct{}

type svgCallerContent struct {
	possible        bool
	asciiSingleLine bool
}

// Every givenContent alternative needs one of these literals. Leave the
// boundary and whitespace checks to the individual icon.
func mayRenderCallerContent(text string) bool {
	return strings.Contains(text, "children") || strings.Contains(text, "{@render") ||
		strings.Contains(text, "<slot") || strings.Contains(text, "<ng-content")
}

// takesTitleFromCaller: a wrapper that draws the caller's content gets the caller's <title> with it.
func takesTitleFromCaller(svg *template.MarkupElement, document *template.MarkupDocument) bool {
	// Avoid looking up every icon's column and searching the remaining source
	// when all icons are self-closing or the document never renders caller content.
	const closingTag = "</svg>"
	hints := document.Memo(svgCallerContentKey{}, func() any {
		text := document.Text
		if !strings.Contains(text, closingTag) || !mayRenderCallerContent(text) {
			return svgCallerContent{}
		}
		return svgCallerContent{possible: true, asciiSingleLine: !strings.Contains(text, "\n") && jskit.IsASCII(text)}
	}).(svgCallerContent)
	if !hints.possible {
		return false
	}
	// On minified ASCII pages the UTF-16 column is already a byte position.
	var source string
	if hints.asciiSingleLine && svg.Line == 1 && svg.Column > 0 && svg.Column <= len(document.Text) {
		source = document.Text[svg.Column-1:]
	} else {
		source = template.TextFrom(document, svg.Line, svg.Column)
	}
	// A second opening before the first closing tag rules out both nested icons
	// and content belonging to a later icon. Stop there even if the close is far away.
	opened := false
	for offset := 0; offset < len(source); offset++ {
		if source[offset] != '<' {
			continue
		}
		if strings.HasPrefix(source[offset:], closingTag) {
			return opened && mayRenderCallerContent(source[:offset]) && givenContent.MatchString(source[:offset])
		}
		if strings.HasPrefix(source[offset:], "<svg") {
			if opened {
				return false
			}
			opened = true
		}
	}
	return false
}

func SvgImageMissingName(element *template.MarkupElement, context *DocumentReferenceContext) []*rule.Finding {
	document, ancestors, documentIds, svgVisibility := context.Document, context.Ancestors, context.DocumentIds, context.SvgVisibility
	if element.TagName != "svg" || isUncertainMarkup(element) {
		return []*rule.Finding{}
	}
	// ARIA 1.3 adds image as a synonym of img.
	if role := template.ExplicitRole(element); role != "img" && role != "image" {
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
		if child.TagName == "title" && !child.IsNativePropValue && (child.StaticText == nil || jskit.Trim(*child.StaticText) != "") {
			return []*rule.Finding{}
		}
	}
	if takesTitleFromCaller(element, document) {
		return []*rule.Finding{}
	}
	return []*rule.Finding{
		template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
			"a11y-svg-image-missing-name",
			"This SVG is exposed as an image but has no accessible name. Add a meaningful title or ARIA label.",
		),
	}
}

// Decode exactly once before tokenizing. Defer unknown names and ambiguous attribute
// spellings where the template decoder and HTML entity rules disagree.
func documentIDText(value string) (string, bool) {
	if !strings.Contains(value, "&") || !possibleCharacterReference.Test(value) {
		return value, true
	}
	known := true
	decoded := template.DecodeCharacterReferences(value, func() { known = false })
	return decoded, known && decoded == html.UnescapeString(value)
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
	if documentIds == nil {
		return len(idRefTokens(reference.Value.Text)) > 0
	}
	value, known := documentIDText(reference.Value.Text)
	if !known {
		return true
	}
	for _, token := range idRefTokens(value) {
		if _, found := documentIds[token]; found {
			return true
		}
	}
	return false
}

// relatedTargets lists where the elements sharing one ID sit.
func relatedTargets(file string, targets []*template.MarkupElement) []*rule.Object {
	related := make([]*rule.Object, 0, len(targets))
	for _, target := range targets {
		related = append(related, rule.NewObject().Set("file", file).Set("line", target.Line).Set("column", target.Column))
	}
	return related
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
		if attribute == nil || attribute.Value.Kind != template.MarkupValueStatic {
			continue
		}
		value, known := documentIDText(attribute.Value.Text)
		if !known {
			continue
		}
		var tokens []string
		if name == "for" {
			if value != "" {
				tokens = []string{value}
			}
		} else {
			tokens = idRefTokens(value)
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
				invalid.Set("related", relatedTargets(document.File, targets))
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
	for element := range template.Elements(document.Roots) {
		attribute := template.AttributeNamed(element, "id")
		if isUncertainMarkup(element) || element.TagName == "script" || (attribute != nil && attribute.Value.Kind == template.MarkupValueDynamic) {
			return nil
		}
		if attribute == nil || attribute.Value.Text == "" {
			continue
		}
		id, known := documentIDText(attribute.Value.Text)
		if !known {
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
