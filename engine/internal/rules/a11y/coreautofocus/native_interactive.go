package coreautofocus

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func isUncertainInteractiveMarkup(element *template.MarkupElement, allowsRenderedAsWritten bool) bool {
	return !element.IsIntrinsic ||
		element.HasSpreadAttributes ||
		(element.IsConditional && !(allowsRenderedAsWritten && element.RendersAsWritten)) ||
		element.TagName == "iframe" || element.TagName == "slot" || element.TagName == "template"
}

// Whether a button has a name does not depend on whether it renders, so a JSX branch or list item that renders as
// written is as certain as unconditional markup; only a template a component may fill in stays open.
func isUncertainNamingMarkup(element *template.MarkupElement) bool {
	return isUncertainInteractiveMarkup(element, true)
}

func mayHideNamedMarkup(element *template.MarkupElement, svgVisibility map[*template.MarkupElement]*SvgVisibility) bool {
	if !element.RendersAsWritten {
		return elementVisibility(element, svgVisibility).MayHide
	}
	// isUncertainNamingMarkup already covers components, spreads and templates.
	return template.IsPossiblyHidden(element) || styleMayHide(element)
}

func isOutsideButtonNamingTree(element *template.MarkupElement) bool {
	_, hasInert := template.StaticAttributeText(element, "inert")
	_, hasPopover := template.StaticAttributeText(element, "popover")
	return hasInert || hasPopover || (element.TagName == "dialog" && !template.HasAttribute(element, "open"))
}

func hidesDetailsBranch(ancestor *template.MarkupElement, branch *template.MarkupElement) bool {
	if ancestor.TagName != "details" || template.HasAttribute(ancestor, "open") {
		return false
	}
	return !template.IsFirstSummary(ancestor, branch)
}

// Library and template attributes that render a button's text at runtime: PrimeNG `label`, Thymeleaf, AngularJS,
// Knockout and Fluent bindings. A label the rule cannot read is still a label.
var nameSupplyingAttributes = []string{
	"label",
	"th:text",
	"th:utext",
	"data-th-text",
	"data-th-utext",
	"ng-bind",
	"ng-bind-html",
	"ng-bind-template",
	"data-ng-bind",
	"data-ng-bind-html",
	"data-ng-bind-template",
	"data-bind",
	"data-l10n-id",
	"@attach",
}

// Custom Vue directives (`v-t`, `v-safe-html`), Svelte actions and `data-i18n*` keys can fill the element as well.
var nameSupplyingPrefixes = []string{"v-", "use:", "data-i18n"}

// The native `translate` attribute only takes these values; anything else is an ngx-translate key.
var nativeTranslateValues = map[string]bool{"": true, "yes": true, "no": true}

func mayRenderNameFromAttribute(element *template.MarkupElement) bool {
	for _, name := range nameSupplyingAttributes {
		if template.MaySupplyName(element, name) {
			return true
		}
	}
	for _, attribute := range element.Attributes {
		for _, prefix := range nameSupplyingPrefixes {
			if strings.HasPrefix(attribute.Name, prefix) {
				return true
			}
		}
	}
	translate := template.AttributeNamed(element, "translate")
	return translate != nil &&
		(translate.Value.Kind == template.MarkupValueDynamic || !nativeTranslateValues[jskit.ToLowerCase(jskit.Trim(translate.Value.Text))])
}

func maySupplyOwnName(element *template.MarkupElement, documentIds DocumentIds) bool {
	if template.MaySupplyName(element, "aria-label") || template.MaySupplyName(element, "title") ||
		LabelledByMaySupplyName(element, documentIds) {
		return true
	}
	for _, name := range append([]string{"children", "dangerouslysetinnerhtml"}, template.ContentSettingAttributes...) {
		if template.HasAttribute(element, name) {
			return true
		}
	}
	return mayRenderNameFromAttribute(element)
}

// Icon-font classes: Font Awesome (`fa`, its `fas`/`far`/`fab`/`fal`/`fad`/`fat` styles and `fa-*`), Bootstrap
// Icons, Material Design Icons, Glyphicons and any class with `icon` as a whole segment, not `lexicon` or `fare`.
var iconClassToken = jsre.MustCompile(`^(?:fa[bdlrst]?|fa-.+|bi|bi-.+|mdi|mdi-.+|glyphicon.*|(?:.*[-_])?icons?(?:[-_].*)?)$`, "i")
var classSeparator = jsre.MustCompile(`\s+`, "")

// An icon font draws its glyph with CSS, which gives a button no text: `<i class="fa fa-trash">` or an empty
// `<span class="icon">`. Any other empty span stays open, since CSS generated content can supply a name.
func isEmptyIconElement(element *template.MarkupElement, documentIds DocumentIds) bool {
	if isUncertainNamingMarkup(element) || !element.HasOnlyElementChildren || len(element.Children) > 0 {
		return false
	}
	if maySupplyOwnName(element, documentIds) {
		return false
	}
	if element.TagName == "i" {
		return true
	}
	classes, found := template.StaticAttributeText(element, "class")
	if element.TagName != "span" || !found || classes == "" {
		return false
	}
	for _, token := range classSeparator.Split(classes) {
		if iconClassToken.Test(token) {
			return true
		}
	}
	return false
}

// `alt=""` marks an image as decorative, so it adds nothing to the button's name.
func isDecorativeImage(element *template.MarkupElement, documentIds DocumentIds) bool {
	if element.TagName != "img" || isUncertainNamingMarkup(element) {
		return false
	}
	alt, found := template.StaticAttributeText(element, "alt")
	return found && jskit.Trim(alt) == "" && !maySupplyOwnName(element, documentIds)
}

// Basic SVG shapes draw an icon without providing text. Leave titles,
// referenced symbols and components to the browser's naming algorithm.
func isSilentSVG(element *template.MarkupElement, documentIds DocumentIds) bool {
	if isUncertainNamingMarkup(element) || !element.HasOnlyElementChildren || maySupplyOwnName(element, documentIds) {
		return false
	}
	for _, child := range element.Children {
		switch child.TagName {
		case "g", "defs", "mask":
			if !isSilentSVG(child, documentIds) {
				return false
			}
		case "clipPath", "clippath", "linearGradient", "lineargradient", "radialGradient", "radialgradient":
			// JSX keeps the capital of these names, and a name with one does not count as intrinsic.
			definition := *child
			definition.IsIntrinsic = true
			if !isSilentSVG(&definition, documentIds) {
				return false
			}
		case "path", "circle", "ellipse", "line", "polygon", "polyline", "rect", "stop":
			if len(child.Children) != 0 || isUncertainNamingMarkup(child) || maySupplyOwnName(child, documentIds) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// ButtonMissingName is an ElementRule.
func ButtonMissingName(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors, includesOtherTemplates, svgVisibility := context.Document, context.Ancestors, context.IncludesOtherTemplates, context.SvgVisibility
	if element.TagName != "button" || !element.HasOnlyElementChildren || includesOtherTemplates {
		return []*rule.Finding{}
	}
	if isUncertainNamingMarkup(element) ||
		mayHideNamedMarkup(element, svgVisibility) ||
		isOutsideButtonNamingTree(element) ||
		template.MayBePresentationalControl(element, ancestors) {
		return []*rule.Finding{}
	}
	if SvgAncestorMayHide(ancestors, svgVisibility, func(ancestor *template.MarkupElement) bool {
		return mayHideNamedMarkup(ancestor, svgVisibility)
	}) {
		return []*rule.Finding{}
	}
	for index, ancestor := range ancestors {
		branch := element
		if index+1 < len(ancestors) {
			branch = ancestors[index+1]
		}
		if isUncertainNamingMarkup(ancestor) ||
			isOutsideButtonNamingTree(ancestor) ||
			hidesDetailsBranch(ancestor, branch) ||
			ancestor.TagName == "label" {
			return []*rule.Finding{}
		}
	}
	if maySupplyOwnName(element, context.DocumentIds) {
		return []*rule.Finding{}
	}
	id := template.AttributeNamed(element, "id")
	if id != nil && template.LabelMayTargetId(id, context.FormContext) {
		return []*rule.Finding{}
	}
	// Markup inside a Svelte block is conditional down to every descendant, yet renders as written with its button.
	isSilentChild := func(child *template.MarkupElement) bool {
		return child.IsNativePropValue ||
			(!isUncertainNamingMarkup(child) && template.IsCertainlyHidden(child)) ||
			(child.TagName == "svg" && isSilentSVG(child, context.DocumentIds)) ||
			isEmptyIconElement(child, context.DocumentIds) ||
			isDecorativeImage(child, context.DocumentIds)
	}
	for _, child := range element.Children {
		if !isSilentChild(child) {
			return []*rule.Finding{}
		}
	}
	if !context.StaticMediaDocument && template.IsNotDisplayed(element, document, context.FileSystem) {
		return []*rule.Finding{}
	}
	result := template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
		"a11y-button-missing-name",
		"This button has no accessible name. Add text or a label that describes its action.",
	)
	if reason := buttonNamedElsewhere(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if buttonHasTranslation(element, context) {
		result.Set("contextualReason", "A translation exists for this empty button. Verify that localization supplies its accessible name when rendered.")
	}
	return []*rule.Finding{result}
}

type buttonCatalogKey struct{ namespace string }

var localizedButtonKey = regexp.MustCompile(`^([\w-]+)\.[\w.-]+$`)

// data-localize alone supplies no name. Require a plain text entry in the
// template's sibling catalog, shared by all candidate buttons in the document.
func buttonHasTranslation(element *template.MarkupElement, context *RuleContext) bool {
	key, _ := template.StaticAttributeText(element, "data-localize")
	document := context.Document
	if key == "" || len(element.Children) != 0 || !document.StandaloneHtml || context.FileSystem == nil {
		return false
	}
	match := localizedButtonKey.FindStringSubmatch(key)
	directory := tspath.GetDirectoryPath(tspath.NormalizePath(document.File))
	if match == nil || !tspath.IsRootedDiskPath(directory) || tspath.GetBaseFileName(directory) != "templates" {
		return false
	}
	entries := document.Memo(buttonCatalogKey{match[1]}, func() any {
		file := tspath.CombinePaths(tspath.GetDirectoryPath(directory), "localization", match[1]+".properties")
		catalog, _ := context.FileSystem.ReadFile(file)
		labels := make(map[string]bool)
		for line := range strings.SplitSeq(catalog, "\n") {
			name, value, _ := strings.Cut(line, "=")
			text := strings.TrimSpace(value)
			labels[strings.TrimSpace(name)] = text != "" && !strings.ContainsAny(text, "<>{}\\")
		}
		return labels
	}).(map[string]bool)
	return entries[key]
}

func isNativeAction(element *template.MarkupElement) bool {
	if element.TagName == "button" {
		return true
	}
	if element.TagName != "a" {
		return false
	}
	href, _ := template.StaticAttributeText(element, "href")
	return jskit.Trim(href) != ""
}

// NestedInteractive is an ElementRule.
func NestedInteractive(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors, includesOtherTemplates := context.Document, context.Ancestors, context.IncludesOtherTemplates
	if !isNativeAction(element) {
		return []*rule.Finding{}
	}
	if includesOtherTemplates || isUncertainInteractiveMarkup(element, false) || template.IsPossiblyHidden(element) {
		return []*rule.Finding{}
	}
	for _, ancestor := range ancestors {
		if isUncertainInteractiveMarkup(ancestor, false) || template.IsPossiblyHidden(ancestor) {
			return []*rule.Finding{}
		}
	}
	var outer *template.MarkupElement
	for index := len(ancestors) - 1; index >= 0; index-- {
		if isNativeAction(ancestors[index]) {
			outer = ancestors[index]
			break
		}
	}
	if outer == nil {
		return []*rule.Finding{}
	}
	related := rule.NewObject().Set("file", document.File).Set("line", outer.Line).Set("column", outer.Column)
	return []*rule.Finding{
		template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
			"a11y-nested-interactive",
			"A <"+element.TagName+"> is nested inside a <"+outer.TagName+">. Separate the controls so each action has its own focus and activation behavior.",
		).Set("related", []*rule.Object{related}),
	}
}
