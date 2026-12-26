package coreautofocus

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var headingTag = jsre.MustCompile(`^h([1-6])$`, "")
var headingAriaLevel = jsre.MustCompile(`^[1-6]$`, "")
var typeDocParameterHeading = regexp.MustCompile(`^<h4>[^<]+</h4>\s*<ul class="tsd-type-parameter-list">`)
var whitespaceRun = jsre.MustCompile(`\s+`, "")

const defaultHeadingLevel = 2

// headingLevel is the TS `number | 'unknown' | undefined`: absent, unknown, or a level in value.
type headingLevel struct {
	present bool
	unknown bool
	value   int
}

var noHeadingLevel = headingLevel{}
var unknownHeadingLevel = headingLevel{present: true, unknown: true}

func knownHeadingLevel(value int) headingLevel {
	return headingLevel{present: true, value: value}
}

// An element with `role="heading"` is a heading at its `aria-level`. A computed role or level could make a heading of
// any level, and a native heading with another role is not a heading at all.
func headingLevelOf(element *template.MarkupElement) headingLevel {
	role := template.AttributeNamed(element, "role")
	if role != nil && role.Value.Kind == template.MarkupValueDynamic {
		return unknownHeadingLevel
	}
	nativeLevel := noHeadingLevel
	if match := headingTag.Exec(element.TagName); match != nil {
		digit, _ := match.Group(1)
		// Number(...) || undefined: the digit is 1-6, so never zero.
		parsed, _ := strconv.Atoi(digit)
		nativeLevel = knownHeadingLevel(parsed)
	}
	activeRole := ""
	if role != nil {
		for _, token := range whitespaceRun.Split(jskit.ToLowerCase(role.Value.Text)) {
			if template.ValidRoleNames.Has(token) {
				activeRole = token
				break
			}
		}
	}
	if activeRole == "" {
		return nativeLevel
	}
	if activeRole != "heading" {
		return noHeadingLevel
	}
	level := template.AttributeNamed(element, "aria-level")
	if level == nil {
		if nativeLevel.present {
			return nativeLevel
		}
		return knownHeadingLevel(defaultHeadingLevel)
	}
	if level.Value.Kind == template.MarkupValueDynamic {
		return unknownHeadingLevel
	}
	levelText := jskit.Trim(level.Value.Text)
	if headingAriaLevel.Test(levelText) {
		parsed, _ := strconv.Atoi(levelText)
		return knownHeadingLevel(parsed)
	}
	return unknownHeadingLevel
}

func describeHeading(element *template.MarkupElement) string {
	if headingTag.Test(element.TagName) {
		return "<" + element.TagName + ">"
	}
	return "<" + element.TagName + ` role="heading">`
}

func hasTypeDocFooter(root *template.MarkupElement) bool {
	if root.TagName != "html" {
		return false
	}
	for _, body := range root.Children {
		if body.TagName != "body" {
			continue
		}
		for _, footer := range body.Children {
			if footer.TagName == "footer" && len(footer.Children) == 1 && isTypeDocCredit(footer.Children[0]) {
				return true
			}
		}
	}
	return false
}

func isTypeDocCredit(credit *template.MarkupElement) bool {
	class, _ := template.StaticAttributeText(credit, "class")
	if credit.TagName != "p" || class != "tsd-generator" || len(credit.Children) != 1 {
		return false
	}
	link := credit.Children[0]
	href, _ := template.StaticAttributeText(link, "href")
	return link.TagName == "a" && href == "https://typedoc.org/" && link.StaticText != nil && *link.StaticText == "TypeDoc"
}

// TypeDoc also renders author-written Markdown. Only its fixed declaration markup belongs to the theme.
func isTypeDocDeclaration(document *template.MarkupDocument, element *template.MarkupElement) bool {
	if element.TagName != "h4" {
		return false
	}
	heading := template.TextFrom(document, element.Line, element.Column)
	before := document.Text[:len(document.Text)-len(heading)]
	// Generated parameter headings are localized. Identify the surrounding
	// panel and parameter list instead of relying on the heading text.
	if strings.HasSuffix(strings.TrimSpace(before), `<section class="tsd-panel">`) {
		return typeDocParameterHeading.MatchString(heading)
	}
	return strings.HasSuffix(before, `<div class="tsd-type-declaration">`) &&
		strings.HasPrefix(heading, `<h4>Type declaration</h4><ul class="tsd-parameters">`)
}

func skippedLevelFinding(document *template.MarkupDocument, element *template.MarkupElement, previousLevel int, conditional bool) *rule.Finding {
	message := describeHeading(element) + " follows a level " + strconv.Itoa(previousLevel) +
		" heading and skips a level, so the outline screen reader users navigate by has a gap. Use level " +
		strconv.Itoa(previousLevel+1) + " and style it as needed."
	if conditional {
		message = "The outline from the level " + strconv.Itoa(previousLevel) + " heading to " + describeHeading(element) +
			" skips a level regardless of which conditional headings render."
	}
	return template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column}, "a11y-heading-level-skipped", message)
}

// headingWalk is the TS HeadingWalk; the optional levels carry a "has" flag beside the value.
type headingWalk struct {
	document                 *template.MarkupDocument
	typeDoc                  bool
	findings                 []*rule.Finding
	hasPreviousLevel         bool
	previousLevel            int
	hasHighestReachableLevel bool
	highestReachableLevel    int
	// omit names subtrees to leave out of the outline; nil leaves none out.
	omit func(*template.MarkupElement) bool
}

// Only report a gap that no combination of optional headings can bridge.
// Each optional heading can extend the reachable outline by at most one level, in source order.
func trackHeading(walk *headingWalk, element *template.MarkupElement, level headingLevel, isUncertain bool) {
	if level.unknown {
		walk.hasPreviousLevel = false
		return
	}
	if isUncertain {
		if walk.hasPreviousLevel {
			reachable := walk.previousLevel
			if walk.hasHighestReachableLevel {
				reachable = walk.highestReachableLevel
			}
			walk.hasHighestReachableLevel = true
			if level.value == reachable+1 {
				walk.highestReachableLevel = level.value
			} else {
				walk.highestReachableLevel = reachable
			}
		}
		return
	}
	if walk.hasPreviousLevel {
		reachable := walk.previousLevel
		if walk.hasHighestReachableLevel {
			reachable = walk.highestReachableLevel
		}
		if level.value > reachable+1 {
			finding := skippedLevelFinding(walk.document, element, walk.previousLevel, walk.hasHighestReachableLevel)
			if walk.typeDoc && isTypeDocDeclaration(walk.document, element) {
				finding.Set("contextualReason", "TypeDoc generates this declaration heading. Review the documentation theme before editing the generated page.")
			}
			walk.findings = append(walk.findings, finding)
		}
	}
	walk.hasPreviousLevel = true
	walk.previousLevel = level.value
	walk.hasHighestReachableLevel = false
}

// ARIA makes the children of these roles presentational, so a heading inside one may be missing from the outline.
var presentationalChildrenRoles = map[string]bool{
	"button": true, "checkbox": true, "img": true, "menuitemcheckbox": true, "menuitemradio": true, "meter": true,
	"option": true, "progressbar": true, "radio": true, "scrollbar": true, "separator": true, "slider": true,
	"switch": true, "tab": true,
}

func hidesChildHeadings(element *template.MarkupElement) bool {
	role := template.AttributeNamed(element, "role")
	if role == nil {
		return element.IsIntrinsic && element.TagName == "button"
	}
	if role.Value.Kind == template.MarkupValueDynamic {
		return false
	}
	for _, token := range whitespaceRun.Split(jskit.ToLowerCase(role.Value.Text)) {
		if template.ValidRoleNames.Has(token) {
			return presentationalChildrenRoles[token]
		}
	}
	return false
}

// A certainly hidden element and everything in it are outside the outline, so they are skipped altogether.
func walkHeadings(walk *headingWalk, element *template.MarkupElement, isUncertain bool) {
	if element.TagName == "template" || element.TagName == "noscript" || element.TagName == "iframe" {
		return
	}
	// Components decide whether to render their children. A spread can change an element's role or hide its subtree.
	if template.IsOpaqueWrapper(element) || element.HasSpreadAttributes || isRegisteredVueComponent(walk.document, element) {
		walk.hasPreviousLevel = false
		return
	}
	if template.IsCertainlyHidden(element) || walk.omit != nil && walk.omit(element) {
		return
	}
	isUncertainHere := isUncertain || element.IsConditional || template.IsPossiblyHidden(element)
	level := headingLevelOf(element)
	if level.present {
		trackHeading(walk, element, level, isUncertainHere)
	}
	// Never reported, but authors do count these levels, so a heading after one is not a new gap.
	isUncertainHere = isUncertainHere || hidesChildHeadings(element)
	for _, child := range element.Children {
		walkHeadings(walk, child, isUncertainHere)
	}
}

// Each root is its own page or component; headings in different roots are not ordered against each other.
func SkippedHeadingFindings(document *template.MarkupDocument, root *template.MarkupElement) []*rule.Finding {
	return SkippedHeadingFindingsOmitting(document, root, nil)
}

// SkippedHeadingFindingsOmitting is SkippedHeadingFindings for the outline without the subtrees that omit names.
func SkippedHeadingFindingsOmitting(document *template.MarkupDocument, root *template.MarkupElement,
	omit func(*template.MarkupElement) bool) []*rule.Finding {
	walk := &headingWalk{document: document, findings: []*rule.Finding{}, omit: omit}
	walk.typeDoc = document.StandaloneHtml && hasTypeDocFooter(root)
	walkHeadings(walk, root, false)
	return walk.findings
}
