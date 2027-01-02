package coreautofocus

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// RuleContext extends FormContext and DocumentReferenceContext, which both carry
// `ancestors`: FormContext is embedded (its Ancestors are the shared field) and the document fields are listed.
type RuleContext struct {
	template.FormContext
	Document      *template.MarkupDocument
	DocumentIds   DocumentIds
	SvgVisibility map[*template.MarkupElement]*SvgVisibility
	// IncludesOtherTemplates: a server template can pull its labels from an include, a parent layout or a partial the
	// file does not show.
	IncludesOtherTemplates bool
	IsJinja                bool
	StaticMediaDocument    bool
	MediaDocumentIds       DocumentIds
	IsStaticHtml           bool
	// FileSystem reads the stylesheets a component imports; nil leaves them unread.
	FileSystem vfs.FS
	// HasStylesheet: a `<style>` element or stylesheet link in the document can override an inline declaration with
	// `!important`.
	HasStylesheet       bool
	HiddenLinkAncestors map[*template.MarkupElement]bool
	SvgLinkScopes       map[*template.MarkupElement]bool
}

// DocumentReference is the RuleContext read as the DocumentReferenceContext it extends in TS; the SvgVisibility cache
// is shared.
func (context *RuleContext) DocumentReference() *DocumentReferenceContext {
	return &DocumentReferenceContext{
		Document:      context.Document,
		Ancestors:     context.Ancestors,
		DocumentIds:   context.DocumentIds,
		SvgVisibility: context.SvgVisibility,
	}
}

// ElementRule is the TS `(element, context) => Finding[]`.
type ElementRule = func(element *template.MarkupElement, context *RuleContext) []*rule.Finding

// Attributes that give the anchor a destination at runtime: Angular `routerLink`, UI-Router `uiSref`/`ui-sref`,
// ng-bootstrap `ngbNavLink`, a router `to`, or a download.
var linkDestinationDirectives = []string{
	"download",
	"routerlink",
	"to",
	"uisref",
	"ui-sref",
	"ngbnavlink",
}
var noOpLinkDestination = jsre.MustCompile(`^javascript:\s*(?:void\s*\(\s*0\s*\)\s*)?;?$`, "i")

func inSvgScope(ancestors []*template.MarkupElement, cache map[*template.MarkupElement]bool) bool {
	inSvg := false
	boundary := len(ancestors) - 1
	for ; boundary >= 0; boundary-- {
		ancestor := ancestors[boundary]
		if known, found := cache[ancestor]; found {
			inSvg = known
			break
		}
		// foreignObject returns to HTML. A nested SVG establishes a new SVG scope.
		tagName := ancestor.TagName
		if tagName == "svg" || jskit.ToLowerCase(tagName) == "foreignobject" {
			inSvg = tagName == "svg"
			break
		}
	}
	start := boundary
	if start < 0 {
		start = 0
	}
	for index := start; index < len(ancestors); index++ {
		cache[ancestors[index]] = inSvg
	}
	return inSvg
}

// linkDestination is nil when the TS returns undefined.
func linkDestination(element *template.MarkupElement, ancestors []*template.MarkupElement, svgLinkScopes map[*template.MarkupElement]bool) *template.MarkupAttributeValue {
	href := template.AttributeNamed(element, "href")
	if href != nil {
		return &href.Value
	}
	xlink := template.AttributeNamed(element, "xlink:href")
	if xlink == nil {
		xlink = template.AttributeNamed(element, "xlinkhref")
	}
	if xlink == nil {
		return nil
	}
	if inSvgScope(ancestors, svgLinkScopes) {
		return &xlink.Value
	}
	return nil
}

func isHiddenLinkAncestor(element *template.MarkupElement, cache map[*template.MarkupElement]bool) bool {
	if known, found := cache[element]; found {
		return known
	}
	hidden := !element.IsIntrinsic || element.TagName == "iframe" || element.TagName == "template" || template.IsPossiblyHidden(element)
	cache[element] = hidden
	return hidden
}

// An inert subtree receives no pointer or keyboard activation. A modal dialog escapes
// its ancestors' inertness, and a component may render its children elsewhere.
func staticallyInertAction(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if _, inert := template.StaticAttributeText(element, "inert"); inert {
		return true
	}
	for _, ancestor := range slices.Backward(ancestors) {
		if !ancestor.IsIntrinsic {
			break
		}
		if _, inert := template.StaticAttributeText(ancestor, "inert"); inert {
			return true
		}
		if ancestor.TagName == "dialog" {
			break
		}
	}
	return false
}

// PlaceholderLinkAction is an ElementRule (const arrow function in TS).
func PlaceholderLinkAction(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors, includesOtherTemplates := context.Document, context.Ancestors, context.IncludesOtherTemplates
	hiddenLinkAncestors, svgLinkScopes := context.HiddenLinkAncestors, context.SvgLinkScopes
	if element.TagName != "a" || !element.IsIntrinsic || element.HasSpreadAttributes || includesOtherTemplates {
		return []*rule.Finding{}
	}
	handler := template.AttributeNamed(element, "onclick")
	if !handlerMayActivate(handler) {
		return []*rule.Finding{}
	}
	for _, name := range linkDestinationDirectives {
		if template.HasAttribute(element, name) {
			return []*rule.Finding{}
		}
	}
	if template.IsPossiblyHidden(element) || staticallyInertAction(element, ancestors) {
		return []*rule.Finding{}
	}
	for _, ancestor := range ancestors {
		if isHiddenLinkAncestor(ancestor, hiddenLinkAncestors) {
			return []*rule.Finding{}
		}
	}
	destination := linkDestination(element, ancestors, svgLinkScopes)
	if destination != nil && destination.Kind == template.MarkupValueDynamic {
		return []*rule.Finding{}
	}
	href := ""
	if destination != nil {
		href = jskit.Trim(destination.Text)
	}
	if href != "" && !noOpLinkDestination.Test(href) && !(href == "#" && template.ExplicitRole(element) == "button") {
		return []*rule.Finding{}
	}
	result := template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
		"a11y-placeholder-link-action",
		"This anchor has a click handler but no usable destination. Use a native button for an action or give the link a real destination for navigation.",
	)
	if actsAsButton(element, document) {
		result.Set("contextualReason", "The anchor already has the button role, a Tab stop and a handler for the Space key, so it is announced and works as a button.")
	} else if destination == nil && actsAsWidget(element, document) {
		result.Set("contextualReason", operableWidgetReason)
	}
	return []*rule.Finding{result}
}

// actsAsButton accepts an anchor without an href that spells out everything a button does.
func actsAsButton(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return template.ExplicitRole(element) == "button" && IsKnownTabStop(element, nil) &&
		slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
			if !template.KeyboardHandlerNames.Has(attribute.Name) {
				return false
			}
			written := template.TextFrom(document, attribute.Line, attribute.Column)
			name, _, _ := strings.Cut(written[:min(len(written), longestTag)], "=")
			return spaceKey.MatchString(name + " " + keyHandlerCode(document, handlerSource(document, attribute)))
		})
}

// A button answers Space as well as Enter. A handler for Enter alone is still a problem worth showing.
var spaceKey = regexp.MustCompile(`['"\x60] ['"\x60]|(?i:\bspace(?:bar)?\b)|\b(?:keyCode|which)\s*===?\s*32\b`)

func checkedStateMayBeHidden(element *template.MarkupElement) bool {
	return template.IsPossiblyHidden(element) || template.HasAttribute(element, "inert")
}

// RoleMissingChecked is an ElementRule.
func RoleMissingChecked(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors := context.Document, context.Ancestors
	if !element.IsIntrinsic || element.HasSpreadAttributes {
		return []*rule.Finding{}
	}
	role := template.ExplicitRole(element)
	if role != "checkbox" && role != "switch" && role != "radio" {
		return []*rule.Finding{}
	}
	checkedAttribute := template.AttributeNamed(element, "aria-checked")
	if checkedAttribute != nil && (checkedAttribute.Value.Kind == template.MarkupValueDynamic || jskit.Trim(checkedAttribute.Value.Text) != "") {
		return []*rule.Finding{}
	}
	if checkedStateMayBeHidden(element) {
		return []*rule.Finding{}
	}
	for _, ancestor := range ancestors {
		if checkedStateMayBeHidden(ancestor) {
			return []*rule.Finding{}
		}
	}
	nativeType := "checkbox"
	if role == "radio" {
		nativeType = "radio"
	}
	typeAttribute := template.AttributeNamed(element, "type")
	if element.TagName == "input" && ((typeAttribute != nil && typeAttribute.Value.Kind == template.MarkupValueDynamic) || template.IsStaticValue(element, "type", nativeType)) {
		return []*rule.Finding{}
	}
	return []*rule.Finding{
		template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
			"a11y-aria-role-missing-checked",
			"The explicit "+role+" role has no aria-checked state. Expose the control's actual checked state or use a native "+nativeType+".",
		),
	}
}

// Elements with no built-in keyboard behaviour; a click handler on one needs a role and a key handler.
var nonInteractiveTags = map[string]bool{
	"div":     true,
	"span":    true,
	"strong":  true,
	"code":    true,
	"p":       true,
	"li":      true,
	"ul":      true,
	"ol":      true,
	"section": true,
	"article": true,
	"header":  true,
	"footer":  true,
	"main":    true,
	"nav":     true,
	"aside":   true,
	"td":      true,
	"tr":      true,
	"img":     true,
	"svg":     true,
	"h1":      true,
	"h2":      true,
	"h3":      true,
	"h4":      true,
	"h5":      true,
	"h6":      true,
}

var nonnegativeTabindex = jsre.MustCompile(`^[\t\n\f\r ]*(?:\+?\d+|-0+)[\t\n\f\r ]*$`, "")

func hasNonnegativeTabindex(text string) bool {
	return nonnegativeTabindex.Test(text)
}

// mayBeTabStop: a non-negative or computed tabindex can put the element in the Tab order.
func mayBeTabStop(element *template.MarkupElement) bool {
	tabindex := template.AttributeNamed(element, "tabindex")
	return tabindex != nil && (tabindex.Value.Kind != template.MarkupValueStatic || hasNonnegativeTabindex(tabindex.Value.Text))
}

// TabbableControls is the TS const Set(['button', 'select', 'textarea', 'input']); membership only.
var TabbableControls = map[string]bool{"button": true, "select": true, "textarea": true, "input": true}
var nonRenderedTags = map[string]bool{
	"base":     true,
	"head":     true,
	"link":     true,
	"meta":     true,
	"noscript": true,
	"param":    true,
	"script":   true,
	"source":   true,
	"style":    true,
	"title":    true,
	"track":    true,
}

func isEditingHost(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	editableText, found := template.StaticAttributeText(element, "contenteditable")
	if !found {
		return false
	}
	editable := jskit.ToLowerCase(editableText)
	if editable != "" && editable != "true" && editable != "plaintext-only" {
		return false
	}
	// Nested editable regions are not separate Tab stops unless they have a tabindex.
	var parent *template.MarkupElement
	for index := len(ancestors) - 1; index >= 0; index-- {
		if template.HasAttribute(ancestors[index], "contenteditable") {
			parent = ancestors[index]
			break
		}
	}
	return parent == nil || template.IsStaticValue(parent, "contenteditable", "false")
}

// IsKnownTabStop: ancestors is nil when the TS default [] applies.
func IsKnownTabStop(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	tabindex := template.AttributeNamed(element, "tabindex")
	if tabindex != nil && (tabindex.Value.Kind != template.MarkupValueStatic || !hasNonnegativeTabindex(tabindex.Value.Text)) {
		return false
	}
	if tabindex != nil && !TabbableControls[element.TagName] {
		return element.IsIntrinsic && !nonRenderedTags[element.TagName]
	}
	if element.TagName == "summary" {
		var parent *template.MarkupElement
		if len(ancestors) > 0 {
			parent = ancestors[len(ancestors)-1]
		}
		return template.IsFirstSummary(parent, element)
	}
	if element.TagName == "audio" || element.TagName == "video" {
		_, found := template.StaticAttributeText(element, "controls")
		return found
	}
	if element.TagName == "a" || element.TagName == "area" {
		_, found := template.StaticAttributeText(element, "href")
		return found
	}
	if !TabbableControls[element.TagName] {
		return isEditingHost(element, ancestors)
	}
	if template.HasAttribute(element, "disabled") {
		return false
	}
	if element.TagName != "input" {
		return true
	}
	typeAttribute := template.AttributeNamed(element, "type")
	if typeAttribute == nil {
		return true
	}
	if typeAttribute.Value.Kind != template.MarkupValueStatic {
		return false
	}
	normalized := jskit.ToLowerCase(jskit.Trim(typeAttribute.Value.Text))
	return normalized != "hidden" && normalized != "radio"
}

func disabledByFieldset(ancestors []*template.MarkupElement) bool {
	for index, ancestor := range ancestors {
		if ancestor.TagName != "fieldset" || !template.HasAttribute(ancestor, "disabled") {
			continue
		}
		// Only descendants of the fieldset's first direct legend are exempt.
		var branch *template.MarkupElement
		if index+1 < len(ancestors) {
			branch = ancestors[index+1]
		}
		if branch == nil || branch.TagName != "legend" {
			return true
		}
		var firstLegend *template.MarkupElement
		for _, child := range ancestor.Children {
			if child.TagName == "legend" {
				firstLegend = child
				break
			}
		}
		if firstLegend != branch {
			return true
		}
	}
	return false
}

func canDelegateActivation(child *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if !availableControl(child, ancestors) {
		return false
	}
	tabindex := template.AttributeNamed(child, "tabindex")
	return tabindex == nil || (tabindex.Value.Kind == template.MarkupValueStatic && hasNonnegativeTabindex(tabindex.Value.Text))
}

func availableControl(child *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if child == nil ||
		template.IsPossiblyHidden(child) ||
		styleMayHide(child) ||
		template.HasAttribute(child, "inert") ||
		template.HasAttribute(child, "disabled") ||
		(template.HasAttribute(child, "aria-disabled") && !template.IsStaticValue(child, "aria-disabled", "false")) ||
		disabledByFieldset(ancestors) {
		return false
	}
	return true
}

var dashedLetter = jsre.MustCompile(`-([a-z])`, "g")

// A Vue field wrapper can forward a click to its nested editor without taking an action of its own.
func delegatesFocus(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	clickAttribute := template.AttributeNamed(element, "onclick")
	if clickAttribute == nil || clickAttribute.Value.Kind != template.MarkupValueDynamic || clickAttribute.Value.FocusTarget == "" {
		return false
	}
	click := clickAttribute.Value
	for _, child := range element.Children {
		ref, found := template.StaticAttributeText(child, "ref")
		if !found {
			continue
		}
		camelRef := dashedLetter.Replace(ref, func(match *jsre.Match) string {
			letter, _ := match.Group(1)
			return jskit.ToUpperCase(letter)
		})
		if camelRef != click.FocusTarget || child.HasSpreadAttributes || child.IsConditional {
			continue
		}
		valueAttribute := template.AttributeNamed(child, "value")
		if valueAttribute == nil || !valueAttribute.TwoWayBinding {
			continue
		}
		if hasKeyHandler(child) && canDelegateActivation(child, ancestors) {
			return true
		}
	}
	return false
}

// FocusRepeatsClick already requires a single input or textarea. Verify its type and keyboard reachability here.
func nestedFocusTarget(wrapper *template.MarkupElement, ancestors []*template.MarkupElement) *template.MarkupElement {
	path := []*template.MarkupElement{}
	var search func(element *template.MarkupElement) *template.MarkupElement
	search = func(element *template.MarkupElement) *template.MarkupElement {
		path = append(path, element)
		for _, child := range element.Children {
			if child.TagName == "input" || child.TagName == "textarea" {
				return child
			}
			if found := search(child); found != nil {
				return found
			}
		}
		path = path[:len(path)-1]
		return nil
	}
	target := search(wrapper)
	if target == nil || target.IsConditional || disabledAsWritten(target) {
		return nil
	}
	between := path[1:]
	for _, element := range between {
		if element.HasSpreadAttributes || element.IsConditional {
			return nil
		}
	}
	for _, element := range between {
		if template.IsPossiblyHidden(element) || styleMayHide(element) || template.HasAttribute(element, "inert") {
			return nil
		}
	}
	// The click value already depends on the flag that disables the field, so only the other blockers apply.
	enabled := *target
	enabled.Attributes = nil
	for _, attribute := range target.Attributes {
		if attribute.Name != "disabled" {
			enabled.Attributes = append(enabled.Attributes, attribute)
		}
	}
	delegateAncestors := append(append([]*template.MarkupElement{}, ancestors...), path...)
	if isTextField(&enabled, delegateAncestors) {
		return target
	}
	return nil
}

var clickKeyLintRules = jsre.MustCompile(`click-events-have-key-events|interactive-supports-focus|no-static-element-interactions|no-noninteractive-element-interactions|useKeyWithClickEvents|noStaticElementInteractions|noNoninteractiveElementInteractions`, "")
var lintDirective = jsre.MustCompile(`^\s*(?:\/\/|\/\*+|<!--|\{\s*\/\*)\s*(?:(?:eslint|oxlint)-(disable-next-line|disable|enable)\b(.*)|biome-ignore\s+(.*))`, "")
var lintDirectiveMention = jsre.MustCompile(`(?:eslint|oxlint)-(?:disable|enable)|biome-ignore`, "")
var lintEnableEnd = jsre.MustCompile(`^(?:\*\/|--!?>|\}|\s)*$`, "")

// opensComment leaves out a glob such as "image/*".
func opensComment(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " \t{"), "/*")
}

// continuesComment reports that the lines end inside a block comment.
func continuesComment(before []string) bool {
	for index := len(before) - 1; index >= 0; index-- {
		if strings.Contains(before[index], "*/") {
			return false
		}
		if strings.Contains(before[index], "/*") {
			return true
		}
	}
	return false
}

// An eslint, oxlint or biome comment above the element that names one of the click-without-key rules: someone
// already weighed this exact pattern, but the source cannot show whether the keyboard path they relied on exists.
func suppressedByLintDirective(document *template.MarkupDocument, elementLine int) bool {
	mentions := document.Memo(lintMentionKey{}, func() any { return lintDirectiveMention.Test(document.Text) }).(bool)
	if !mentions {
		return false
	}
	lines := template.Lines(document)
	if elementLine-1 < len(lines) {
		lines = lines[:max(elementLine-1, 0)]
	}
	rangeOpen := false
	nextLineSuppressed := false
	for index, line := range lines {
		// A comment can name its rules on the lines that follow.
		if opensComment(line) {
			for next := index + 1; next < min(len(lines), index+1+longestComment) && !strings.Contains(line, "*/"); next++ {
				line = strings.TrimSuffix(line, "\r") + " " + lines[next]
			}
		} else if nextLineSuppressed && continuesComment(lines[:index]) {
			continue
		}
		directive := lintDirective.Exec(strings.TrimSuffix(line, "\r"))
		if directive == nil {
			nextLineSuppressed = false
			continue
		}
		kind, _ := directive.Group(1)
		rules, _ := directive.Group(2)
		biomeRules, _ := directive.Group(3)
		names := biomeRules
		if kind != "" {
			names = rules
		}
		if kind == "enable" {
			rangeOpen = rangeOpen && !(lintEnableEnd.Test(names) || clickKeyLintRules.Test(names))
		} else if !clickKeyLintRules.Test(names) {
			continue
		} else if kind == "disable" {
			rangeOpen = true
		} else {
			nextLineSuppressed = true
		}
	}
	return rangeOpen || nextLineSuppressed
}

const lintDirectiveReason = "A lint directive above this element disables the matching click-without-key rule; confirm the keyboard path it relies on."

type lintMentionKey struct{}

var negativeTabindex = jsre.MustCompile(`^-\d+$`, "")

func customButtonFindings(element *template.MarkupElement, document *template.MarkupDocument, ancestors []*template.MarkupElement, hasKeyHandler bool) []*rule.Finding {
	if template.ExplicitRole(element) != "button" {
		return []*rule.Finding{}
	}
	for _, ancestor := range ancestors {
		if !ancestor.IsIntrinsic || ancestor.HasSpreadAttributes {
			return []*rule.Finding{}
		}
	}
	focus := template.AttributeNamed(element, "tabindex")
	if focus != nil && focus.Value.Kind == template.MarkupValueDynamic {
		return []*rule.Finding{}
	}
	// Only an explicit false overrides an editable parent. An invalid token
	// (including a padded " false ") inherits the parent's editing state.
	for _, attribute := range element.Attributes {
		if attribute.Name == "contenteditable" &&
			(attribute.Value.Kind != template.MarkupValueStatic || jskit.ToLowerCase(attribute.Value.Text) != "false") {
			return []*rule.Finding{}
		}
	}
	hasTabStop := focus != nil && focus.Value.Kind == template.MarkupValueStatic && hasNonnegativeTabindex(focus.Value.Text)
	// A negative tabindex may be intentional for a roving focus pattern.
	if !hasTabStop && focus != nil && focus.Value.Kind == template.MarkupValueStatic && negativeTabindex.Test(jskit.Trim(focus.Value.Text)) {
		return []*rule.Finding{}
	}
	if hasTabStop && hasKeyHandler {
		return []*rule.Finding{}
	}
	missing := ""
	if !hasTabStop {
		missing = "a Tab stop"
	}
	if !hasKeyHandler {
		if missing != "" {
			missing += " and "
		}
		missing += "a keyboard activation handler"
	}
	return []*rule.Finding{
		template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
			"a11y-clickable-non-interactive",
			"This custom button has a click handler, but its markup does not show "+missing+". Check for delegated handling. Prefer a native button, or support focus and activation with Enter and Space.",
		),
	}
}

// delegatedActivationReview returns nil where the TS returns undefined.
func delegatedActivationReview(element *template.MarkupElement, document *template.MarkupDocument, ancestors []*template.MarkupElement) []*rule.Finding {
	reviewFor := func(message string, contextualReason string) []*rule.Finding {
		review := template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column}, "a11y-clickable-non-interactive", message)
		review.Set("contextualReason", contextualReason)
		return []*rule.Finding{review}
	}
	if delegatesFocus(element, ancestors) {
		return reviewFor(
			"Verify that the nested editor can receive keyboard focus without clicking the wrapper.",
			"The wrapper only calls focus on a matching editor ref with a keyboard handler.",
		)
	}
	if element.FocusRepeatsClick && nestedFocusTarget(element, ancestors) != nil {
		return reviewFor(
			"Verify that the nested text field receives keyboard focus and starts editing without clicking the wrapper.",
			"The wrapper and its only text field set the same state when clicked or focused.",
		)
	}
	if canDelegateActivation(element.RepeatedStateChild, ancestors) {
		return reviewFor(
			"Verify that activating the child with a keyboard also clears the wrapper’s visual state.",
			"The wrapper and its only child both clear the same state used for styling.",
		)
	}
	return nil
}

// Native HTML preserves inline handler text. An empty handler or one that only
// cancels a browser event neither defines nor repeats a click action.
var inactiveHandler = regexp.MustCompile(`^\s*(?:event\.(?:preventDefault|stopPropagation|stopImmediatePropagation)\(\s*\)\s*;?\s*)*(?:return\s+false\s*;?\s*)?$`)

func handlerMayActivate(attribute *template.MarkupAttribute) bool {
	return attribute != nil && !attribute.NonActivating &&
		(attribute.Value.Kind == template.MarkupValueDynamic || !inactiveHandler.MatchString(jskit.Trim(attribute.Value.Text)))
}

func hasKeyHandler(element *template.MarkupElement) bool {
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return template.KeyboardHandlerNames.Has(attribute.Name) && handlerMayActivate(attribute)
	})
}

// ClickableNonInteractive is an ElementRule.
func ClickableNonInteractive(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors := context.Document, context.Ancestors
	if !element.IsIntrinsic || !nonInteractiveTags[element.TagName] || element.HasSpreadAttributes {
		return []*rule.Finding{}
	}
	clicks := []*template.MarkupAttribute{}
	for _, attribute := range element.Attributes {
		if attribute.Name == "onclick" && handlerMayActivate(attribute) {
			clicks = append(clicks, attribute)
		}
	}
	if len(clicks) == 0 {
		return []*rule.Finding{}
	}
	if template.IsPossiblyHidden(element) || staticallyInertAction(element, ancestors) {
		return []*rule.Finding{}
	}
	for _, ancestor := range ancestors {
		if template.IsPossiblyHidden(ancestor) {
			return []*rule.Finding{}
		}
	}
	keyHandler := hasKeyHandler(element)
	if template.AttributeNamed(element, "role") != nil {
		findings := customButtonFindings(element, document, ancestors, hasActivationKeys(element, document))
		if len(findings) == 1 && len(clicks) == 1 && !clicks[0].CapturePhase &&
			IsKnownTabStop(element, ancestors) && focusesSelf(clicks[0]) {
			findings[0].Set("contextualReason", "The handler only focuses the button itself, which Tab already does.")
		} else if len(findings) == 1 {
			if reason := customButtonAlternative(element, context); reason != "" {
				findings[0].Set("contextualReason", reason)
			}
		}
		return findings
	}
	if keyHandler {
		return []*rule.Finding{}
	}
	if review := delegatedActivationReview(element, document, ancestors); review != nil {
		return review
	}
	plain := template.Finding(document, template.LineColumn{Line: element.Line, Column: element.Column},
		"a11y-clickable-non-interactive",
		"A click handler on <"+element.TagName+"> cannot be reached or activated with a keyboard or announced by a screen reader. Use a <button>, or add a role, tabIndex and a key handler.",
	)
	if mayBeTabStop(element) {
		plain.Set("message", "A <"+element.TagName+"> with a click handler can take focus, but no key handler activates it and screen readers do not announce it as a control. Use a <button>, or add a role and a key handler.")
	}
	allCapture := true
	for _, click := range clicks {
		if !click.CapturePhase {
			allCapture = false
			break
		}
	}
	if allCapture {
		plain.Set("contextualReason", "The handler runs in the capture phase, which observes clicks on the descendants rather than activating the wrapper itself.")
	} else if len(clicks) == 1 && repeatsButtonToggle(element, ancestors, clicks[0]) {
		plain.Set("contextualReason", "The wrapper skips button clicks and repeats the same toggle as a nested keyboard-accessible button.")
	} else if len(clicks) == 1 && repeatsChildKeys(element, context, clicks[0]) {
		plain.Set("contextualReason", "Whenever the row enables its click action, its child becomes a focusable button that runs the same action on Enter or Space.")
	} else if suppressedByLintDirective(document, element.Line) {
		plain.Set("contextualReason", lintDirectiveReason)
	} else if reason := otherKeyboardPath(element, context); reason != "" {
		plain.Set("contextualReason", reason)
	} else if reason := rowAlreadyOffers(element, context); reason != "" {
		plain.Set("contextualReason", reason)
	} else if reason := redundantClick(element, context); reason != "" {
		plain.Set("contextualReason", reason)
	} else if reason := unprovenClick(element, context); reason != "" {
		plain.Set("contextualReason", reason)
	} else if reason := otherControlDoesIt(element, context); reason != "" {
		plain.Set("contextualReason", reason)
	}
	return []*rule.Finding{plain}
}
