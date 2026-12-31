package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const closedDialogHeadingReason = "The heading this one is compared with is inside a dialog that is closed when the page loads, so it is not in the outline until the dialog opens. Check the outline of the page without it."

const ownDialogHeadingReason = "This heading is the first one in a dialog that is closed when the page loads, so it is not read in turn after the heading outside it. Check the outline of the dialog on its own."

var dialogWords = map[string]bool{"modal": true, "dialog": true, "popup": true, "overlay": true, "lightbox": true, "drawer": true}

// Words that name a layer around a dialog. After any other word, as in "dialog-step" or "popupSettings", the name is of
// something else.
var dialogLayerWords = map[string]bool{"container": true, "wrapper": true, "wrap": true, "window": true, "box": true, "backdrop": true,
	"background": true, "bg": true, "mask": true, "layer": true, "root": true}

var fixedPosition = regexp.MustCompile(`(?i)(?:^|;)\s*position\s*:\s*fixed\b`)

// isClosedDialog: a layer of its own, over the page, that is not shown when the page loads.
func isClosedDialog(element *template.MarkupElement, context *RuleContext) bool {
	if element.TagName == "dialog" && element.IsIntrinsic {
		return !template.HasAttribute(element, "open")
	}
	if isBootstrapModal(element) && !displayedByPageStylesheet(element, context) {
		return true
	}
	// The display test is the cheaper proof to fail on.
	hidden := hiddenByPageStylesheet(element, context) || template.HasHiddenInlineStyle(element, false, template.HiddenStyleSelf)
	return hidden && (namesDialog(element) || isLaidOverPage(element, context))
}

func namesDialog(element *template.MarkupElement) bool {
	if role := template.ExplicitRole(element); role == "dialog" || role == "alertdialog" {
		return true
	}
	id, _ := template.StaticAttributeText(element, "id")
	class, _ := template.StaticAttributeText(element, "class")
	return slices.ContainsFunc(append(strings.Fields(class), id), isDialogName)
}

func isDialogName(name string) bool {
	words := classWord.FindAllString(name, -1)
	for len(words) > 0 && dialogLayerWords[strings.ToLower(words[len(words)-1])] {
		words = words[:len(words)-1]
	}
	return len(words) > 0 && dialogWords[strings.ToLower(words[len(words)-1])]
}

// isBootstrapModal: Bootstrap's own stylesheet keeps `.modal` off the screen until its script opens it.
func isBootstrapModal(element *template.MarkupElement) bool {
	if !hasClass(element, "modal") || template.HasAttribute(element, "style") || hasDisplayingClass(element) {
		return false
	}
	return slices.ContainsFunc(template.WalkElements(element.Children), func(inner *template.MarkupElement) bool {
		return hasClass(inner, "modal-dialog")
	})
}

func displayedByPageStylesheet(element *template.MarkupElement, context *RuleContext) bool {
	names := staticSelectorNames(element)
	return slices.ContainsFunc(displayRules(context), func(rule displayRule) bool { return rule.shows && rule.appliesAsWritten(names) })
}

func hasClass(element *template.MarkupElement, name string) bool {
	class, _ := template.StaticAttributeText(element, "class")
	return slices.Contains(strings.Fields(class), name)
}

func isLaidOverPage(element *template.MarkupElement, context *RuleContext) bool {
	if style, _ := template.StaticAttributeText(element, "style"); fixedPosition.MatchString(style) {
		return true
	}
	names := staticSelectorNames(element)
	return slices.ContainsFunc(pageStyles(context), func(styles styleRule) bool {
		return !styles.conditional && fixedPosition.MatchString(styles.body) &&
			slices.ContainsFunc(styles.selectors, func(selector string) bool {
				return slices.Contains(names, strings.TrimSpace(selector))
			})
	})
}

// dialogOutline records what the closed dialogs of one document hold.
type dialogOutline struct {
	context      *RuleContext
	inside       map[template.LineColumn]bool
	firstHeading map[template.LineColumn]bool
}

func (outline *dialogOutline) omit(element *template.MarkupElement) bool {
	if !isClosedDialog(element, outline.context) {
		return false
	}
	headingSeen := false
	for _, inner := range template.WalkElements([]*template.MarkupElement{element}) {
		place := template.LineColumn{Line: inner.Line, Column: inner.Column}
		outline.inside[place] = true
		if !headingSeen && isHeading(inner) {
			headingSeen = true
			outline.firstHeading[place] = true
		}
	}
	return true
}

var headingElement = regexp.MustCompile(`^h[1-6]$`)

func isHeading(element *template.MarkupElement) bool {
	return headingElement.MatchString(element.TagName) || template.ExplicitRole(element) == "heading"
}

// explainHeadingsBehindClosedDialogs marks a skipped level that only a closed dialog gives rise to: a gap between its
// title and the page behind it, or between the page and a heading the dialog holds before.
func explainHeadingsBehindClosedDialogs(context *RuleContext, root *template.MarkupElement, findings []*rule.Finding) {
	if len(findings) == 0 {
		return
	}
	outline := &dialogOutline{context: context, inside: map[template.LineColumn]bool{}, firstHeading: map[template.LineColumn]bool{}}
	remaining := map[template.LineColumn]bool{}
	for _, result := range coreautofocus.SkippedHeadingFindingsOmitting(context.Document, root, outline.omit) {
		remaining[template.LineColumn{Line: result.Line(), Column: result.Column()}] = true
	}
	for _, result := range findings {
		place := template.LineColumn{Line: result.Line(), Column: result.Column()}
		if result.String("contextualReason") != "" {
			continue
		}
		if outline.firstHeading[place] {
			result.Set("contextualReason", ownDialogHeadingReason)
		} else if len(outline.inside) > 0 && !remaining[place] && !outline.inside[place] {
			result.Set("contextualReason", closedDialogHeadingReason)
		}
	}
}
