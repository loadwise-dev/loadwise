package corerules

import (
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const unitID = "R-a11y-core-rules"

type RuleContext = coreautofocus.RuleContext

// ElementRule is declared in coreautofocus: func(element, context) []Finding.
type ElementRule = coreautofocus.ElementRule

// The two kinds of MarkupAttributeValue, spelled as in the TypeScript union.
const (
	staticValueKind  = template.MarkupValueStatic
	dynamicValueKind = template.MarkupValueDynamic
)

const minimumZoomLimit = 2

var unlabelledInputTypes = map[string]bool{"hidden": true, "submit": true, "button": true, "reset": true, "image": true}
var labelledControlTags = map[string]bool{"input": true, "select": true, "textarea": true}

// The input types HTML gives no placeholder; a missing or unknown type is a text field and takes one.
var inputTypesWithoutPlaceholder = map[string]bool{
	"checkbox": true, "color": true, "date": true, "datetime-local": true, "file": true,
	"month": true, "radio": true, "range": true, "time": true, "week": true,
}

var plainHtmlFile = jsre.MustCompile(`\.html?$`, "i")

// "Learn more" and "more info" usually end a sentence whose words give the link its context, so they stay unreported.
var genericLinkTexts = map[string]bool{
	"click here": true,
	"click":      true,
	"tap here":   true,
	"here":       true,
	"read more":  true,
	"more":       true,
	"link":       true,
	"this link":  true,
}

// Common personal-data field names, normalized by isPersonalDataName.
var personalDataNames = map[string]bool{
	"email":         true,
	"emailaddress":  true,
	"phone":         true,
	"phonenumber":   true,
	"tel":           true,
	"telephone":     true,
	"givenname":     true,
	"familyname":    true,
	"firstname":     true,
	"lastname":      true,
	"streetaddress": true,
	"addressline1":  true,
	"addressline2":  true,
	"postalcode":    true,
	"zip":           true,
	"zipcode":       true,
}

const creditCardNamePrefix = "cc-" // creditCardName is /^cc-/
var personalDataInputTypes = map[string]bool{"email": true, "tel": true}
var textLikeInputTypes = map[string]bool{"": true, "text": true, "email": true, "tel": true}

// JSX `onChange`, Vue `@input`, Svelte `on:input` and Angular `(change)` all normalize to these names.
var valueChangeHandlers = []string{"onchange", "oninput"}

// A link needs a destination to be a link; an `<a id>` or `<a name>` is an anchor target, not something users browse.
var linkDestinationAttributes = []string{"href", "routerlink", "to"}

var htmlScript = jsre.MustCompile(`<script(?=[\s/>])`, "i")

var submitButtonId = jsre.MustCompile(`^submit[-_]?(?:button|btn)$`, "i")
var whitespaceRun = jsre.MustCompile(`\s+`, "g")
var viewportSeparator = jsre.MustCompile(`[,;]`, "")
var positiveIntegerText = jsre.MustCompile(`^\+?\d+$`, "")
var personalDataSeparators = jsre.MustCompile(`[_\s-]`, "g")
var controlSuffix = jsre.MustCompile(`[-_]?control$`, "i")
var testPageName = jsre.MustCompile(`(?:^|\/)(?:test(?:[-_.][\w.-]+)?|[\w.-]+[-_.]test)\.html?$`, "i")
var vendoredAssetPath = jsre.MustCompile(`(?:^|\/)assets\/libs?\/`, "i")
var angularLocalizeOn = jsre.MustCompile(`"localize"\s*:\s*(?:true|\[)`, "")
var inviteName = jsre.MustCompile(`invit(?:e|ation)`, "i")
var passwordInput = jsre.MustCompile(`type\s*=\s*\{?["']password["']`, "i")
var styleOverrides = jsre.MustCompile(`[&\\]|\/\*|(?:^|;)\s*(?:display|all)\s*:`, "i")

// Build-time placeholders (`%lang%`, `%VITE_APP_LANG%`, `__LANG__`, `$LANG`) and template expressions (`${locale}`,
// `[[lang]]`, `#{lang}`) are replaced before the browser reads the page. These characters are not typos of a language
// tag, so a value holding one is left alone; `en_US` or `en us` is still reported.
var languagePlaceholder = jsre.MustCompile(`[%${}[\]<>#@.]|^__`, "")

// finding builds the finding at the position of an element or attribute.
func finding(document *template.MarkupDocument, line int, column int, ruleID string, message string) *rule.Finding {
	return template.Finding(document, template.LineColumn{Line: line, Column: column}, ruleID, message)
}

func hasStaticAriaHidden(element *template.MarkupElement) bool {
	return template.IsStaticValue(element, "aria-hidden", "true")
}

// precedingBranch is `ancestors[index + 1] ?? element`.
func precedingBranch(ancestors []*template.MarkupElement, index int, element *template.MarkupElement) *template.MarkupElement {
	if index+1 < len(ancestors) {
		return ancestors[index+1]
	}
	return element
}

func ariaHiddenFocus(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors := context.Document, context.Ancestors
	if !coreautofocus.IsKnownTabStop(element, ancestors) || template.MayPreventTabFocus(element, nil) {
		return nil
	}
	if !hasStaticAriaHidden(element) && !someElement(ancestors, hasStaticAriaHidden) {
		return nil
	}
	for index, ancestor := range ancestors {
		if template.MayPreventTabFocus(ancestor, precedingBranch(ancestors, index, element)) && !explicitlyDisplayedModal(ancestor) {
			return nil
		}
	}
	if isTakenOffPage(element, context) || undisplayedByStyleObject(element, context) {
		return nil
	}
	result := finding(
		document,
		element.Line,
		element.Column,
		"a11y-aria-hidden-focus",
		"Keyboard users can tab to this control while aria-hidden removes it from the accessibility tree. Keep an interactive control exposed, or make hidden content inert.",
	)
	if reason := closedModalReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := scriptToggledReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := deliberateFocusReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := unprovenDisplayReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	}
	return []*rule.Finding{result}
}

// someElement is `elements.some(test)`.
func someElement(elements []*template.MarkupElement, test func(element *template.MarkupElement) bool) bool {
	for _, element := range elements {
		if test(element) {
			return true
		}
	}
	return false
}

// An element's own `hidden`, or its own or an ancestor's inline display:none, takes it out of the accessibility tree in
// every dialect. Only a stylesheet in the same document can override them: any rule beats `hidden`, and only an
// `!important` one beats an inline declaration.
func isHiddenByOwnMarkup(element *template.MarkupElement, context *RuleContext) bool {
	hasStylesheet := context.HasStylesheet
	return (!hasStylesheet && isVisuallyHiddenInStaticHtml(element)) ||
		template.HasHiddenInlineStyle(element, hasStylesheet, template.HiddenStyleSelf) ||
		someElement(context.Ancestors, func(ancestor *template.MarkupElement) bool {
			return template.HasHiddenInlineStyle(ancestor, hasStylesheet, template.HiddenStyleDescendants)
		})
}

func isImageWithoutAlt(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if element.TagName == "input" && template.IsStaticValue(element, "type", "image") {
		alt := template.AttributeNamed(element, "alt")
		if alt == nil {
			return true
		}
		if alt.Value.Kind != staticValueKind {
			return false
		}
		if document.StandaloneHtml {
			return !hasNonblankName(alt.Value.Text)
		}
		return jskit.Trim(alt.Value.Text) == ""
	}
	isLinkedArea := element.TagName == "area" && template.HasAttribute(element, "href")
	return (element.TagName == "img" || isLinkedArea) && !template.HasAttribute(element, "alt")
}

func hiddenControl(element *template.MarkupElement, context *RuleContext) bool {
	hidden := template.AttributeNamed(element, "hidden")
	return hidden != nil && (!context.HasStylesheet || hidden.Value.Kind == dynamicValueKind)
}

// isUndisplayedFilePicker: a file input that `hidden` or a utility class takes off the page is opened by another control,
// and is not in the accessibility tree to be named. A class that shows it again at some breakpoint or state does not count.
func isUndisplayedFilePicker(element *template.MarkupElement) bool {
	if typeText, _ := template.StaticAttributeText(element, "type"); element.TagName != "input" || jskit.ToLowerCase(typeText) != "file" {
		return false
	}
	if _, hidden := template.StaticAttributeText(element, "hidden"); hidden {
		return true
	}
	classText, _ := template.StaticAttributeText(element, "class")
	return template.HasHidingClass(classText)
}

// Upload forms can submit metadata alongside a file selected by a separate
// visible control. A hidden class alone on a regular form is insufficient.
func hiddenUploadField(element *template.MarkupElement, context *RuleContext) bool {
	if element.TagName != "input" {
		return false
	}
	if !template.IsStaticValue(element, "type", "file") &&
		(!template.HasAttribute(element, "value") || !template.HasAttribute(element, "name")) {
		return false
	}
	for _, ancestor := range context.Ancestors {
		if ancestor.TagName == "form" && template.IsNotDisplayed(ancestor, context.Document, context.FileSystem) {
			return someElement(ancestor.Children, func(child *template.MarkupElement) bool {
				return child.TagName == "input" && template.IsStaticValue(child, "type", "file")
			})
		}
	}
	return false
}

// isTakenOffPage: a class removes the element from the page. In a plain or server-rendered page a script commonly
// removes such a class, so those are left as written.
func isTakenOffPage(element *template.MarkupElement, context *RuleContext) bool {
	return !context.StaticMediaDocument && template.IsNotDisplayed(element, context.Document, context.FileSystem)
}

func hiddenImageAncestor(element *template.MarkupElement, context *RuleContext) bool {
	ancestors, hasStylesheet := context.Ancestors, context.HasStylesheet
	// A linked area or focusable image can still receive keyboard focus under aria-hidden.
	isImageInput := element.TagName == "input"
	skipAriaHidden := isImageInput || !coreautofocus.IsKnownTabStop(element, ancestors)
	return someElement(ancestors, func(ancestor *template.MarkupElement) bool {
		if template.HasAttribute(ancestor, "v-show") || (skipAriaHidden && template.IsHiddenFromAssistiveTechnology(ancestor)) {
			return true
		}
		if isImageInput {
			return hiddenControl(ancestor, context)
		}
		hidden := template.AttributeNamed(ancestor, "hidden")
		return (hidden != nil && hidden.Value.Kind == dynamicValueKind) ||
			(!hasStylesheet && isVisuallyHiddenInStaticHtml(ancestor))
	})
}

func imgMissingAlt(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors, mediaDocumentIds := context.Document, context.Ancestors, context.MediaDocumentIds
	if !element.IsIntrinsic || element.HasSpreadAttributes || !isImageWithoutAlt(element, document) {
		return nil
	}
	if template.IsHiddenFromAssistiveTechnology(element) || isHiddenByOwnMarkup(element, context) {
		return nil
	}
	if template.MaySupplyName(element, "aria-label") || coreautofocus.LabelledByMaySupplyName(element, mediaDocumentIds) {
		return nil
	}
	if element.TagName == "img" && template.MaySupplyName(element, "title") {
		return nil
	}
	if hiddenImageAncestor(element, context) {
		return nil
	}
	if element.TagName == "input" {
		if hiddenControl(element, context) {
			return nil
		}
		id := template.AttributeNamed(element, "id")
		if template.MaySupplyName(element, "title") ||
			someElement(ancestors, func(ancestor *template.MarkupElement) bool {
				return !ancestor.IsIntrinsic || ancestor.TagName == "label"
			}) ||
			(id != nil && (template.LabelMayTargetId(id, context.FormContext) || labelledInSameTemplate(id, context))) {
			return nil
		}
		return []*rule.Finding{
			finding(
				document,
				element.Line,
				element.Column,
				"a11y-img-missing-alt",
				"<input type=\"image\"> has no action name. Add alt text that describes what submitting the button does, such as alt=\"Search\".",
			),
		}
	}
	if template.IsPresentationalRole(element) && !coreautofocus.IsKnownTabStop(element, ancestors) {
		return nil
	}
	message := "<img> has no alt attribute, so screen readers announce its file name or nothing. Add alt text that says what it shows, or alt=\"\" when it is purely decorative."
	if element.TagName == "area" {
		message = "This image-map link has no alternative text. Add alt text that describes its destination."
	}
	result := finding(document, element.Line, element.Column, "a11y-img-missing-alt", message)
	if element.TagName == "img" && isNotebookPlot(document, element, ancestors) {
		result.Set("contextualReason", "This image is a notebook cell output in a generated demo. Check the cell that produced it before editing the HTML.")
	} else if declaresAsset(context) {
		result.Set("contextualReason", "The surrounding custom element loads this file as an asset and does not show it as page content.")
	} else if reason := suppliedByParentReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if element.TagName == "img" && altWrittenWithSource(element, context) {
		result.Set("contextualReason", scriptWrittenAltReason)
	} else if isInsideNamedButton(element, context) {
		result.Set("contextualReason", namedButtonImageReason)
	} else if altPassedByCallers(element, context) {
		result.Set("contextualReason", fallthroughAltReason)
	}
	return []*rule.Finding{result}
}

// Angular Material projects menu items into an overlay outside the form.
// The parser omits template references, so check the menu's own export.
var materialMenuExport = regexp.MustCompile(`^<mat-menu\b(?:[^<>"']|"[^"]*"|'[^']*')*\s+#[\w$-]+\s*=\s*(?:"matMenu"|'matMenu')(?:\s|>)`)

// Only a button with its own click handler that the source shows inside a form (or tied to one by its form attribute)
// is reported: outside a form the default submit type does nothing, and a typeless button without a handler is usually
// the form's submit button on purpose. A handler that always cancels the default action keeps the form from submitting.
func buttonMissingType(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors := context.Document, context.Ancestors
	if element.TagName != "button" || !element.IsIntrinsic || element.HasSpreadAttributes {
		return nil
	}
	click := template.AttributeNamed(element, "onclick")
	wrongType, submits := typeReadAsSubmit(element)
	if !submits || click == nil || click.PreventsDefault {
		return nil
	}
	// A computed disabled state may be temporary, including on an enclosing fieldset.
	if _, written := template.StaticAttributeText(element, "disabled"); written || alwaysDisabled(element, document) ||
		disabledByFieldset(element, ancestors) {
		return nil
	}
	// An explicit empty form ID prevents association even inside a form.
	if formID, written := template.StaticAttributeText(element, "form"); written && formID == "" {
		return nil
	}
	var form *template.MarkupElement
	for _, ancestor := range ancestors {
		if ancestor.TagName == "form" {
			form = ancestor
		}
	}
	if !template.HasAttribute(element, "form") {
		if form == nil {
			return nil
		}
		parent := ancestors[len(ancestors)-1]
		if parent.TagName == "mat-menu" && template.HasAttribute(element, "mat-menu-item") &&
			strings.HasPrefix(template.TextFrom(document, click.Line, click.Column), "(click)") &&
			materialMenuExport.MatchString(template.TextFrom(document, parent.Line, parent.Column)) {
			return nil
		}
	}
	if form != nil && !template.HasAttribute(element, "form") && closesItsDialog(element, form, document) || isUniAppPage(context) {
		return nil
	}
	result := missingTypeFinding(element, form, click, context)
	if wrongType != "" {
		result.Set("message", wrongTypeMessage(result.String("message"), wrongType))
	}
	return []*rule.Finding{result}
}

// missingTypeFinding is the finding for a button that submits its form unasked, worded as if it had no type at all.
func missingTypeFinding(element, form *template.MarkupElement, click *template.MarkupAttribute, context *RuleContext) *rule.Finding {
	document := context.Document
	result := finding(
		document,
		element.Line,
		element.Column,
		"a11y-button-missing-type",
		"This <button> has a click handler but no type, so a click also submits its form. Add type=\"button\" when the handler is all it should do, or type=\"submit\" when it should submit.",
	)
	if handlerCancelsSubmit(click, context) {
		result.Set("contextualReason", "The function the button calls cancels the default action, so the click does not submit the form.")
		return result
	}
	if reason := buttonTypeReason(click, context); reason != "" {
		result.Set("contextualReason", reason)
		return result
	}
	if !template.HasAttribute(element, "form") {
		defaultClick := enterRunsClick(form, click, document)
		if reason := submitEffectReason(element, form, click, context, defaultClick); reason != "" {
			result.Set("contextualReason", reason)
			return result
		}
		if defaultClick {
			result.Set("message", enterRunsClickMessage)
		}
		if runsTwice(form, click, document) {
			result.Set("message", runsTwiceMessage)
		}
	}
	buttonId, _ := template.StaticAttributeText(element, "id")
	if form != nil &&
		template.HasAttribute(form, "formgroup") &&
		!template.HasAttribute(form, "action") &&
		!template.HasAttribute(element, "form") &&
		!template.HasAttribute(element, "formaction") &&
		!template.HasAttribute(form, "onsubmit") &&
		!template.HasAttribute(form, "onngsubmit") &&
		submitButtonId.Test(buttonId) {
		result.Set("contextualReason", "The button ID suggests it is intended to submit this form. Confirm the default action.")
	}
	return result
}

func invalidAttributeFinding(document *template.MarkupDocument, attribute *template.MarkupAttribute) *rule.Finding {
	suggestion, _ := template.ClosestAttributeName(attribute.Name)
	hint := ""
	if suggestion != "" {
		hint = " Did you mean \"" + suggestion + "\"?"
	}
	return finding(
		document,
		attribute.Line,
		attribute.Column,
		"a11y-invalid-aria",
		"\""+attribute.Name+"\" is not a WAI-ARIA attribute, so assistive technology ignores it."+hint,
	)
}

func invalidRoleFinding(element *template.MarkupElement, context *RuleContext, attribute *template.MarkupAttribute, role string) *rule.Finding {
	document := context.Document
	hint := ""
	if document.StandaloneHtml && exportedEmailRole(element, context, attribute.Value.Text) {
		hint = " This layout appears to come from an email builder. Check whether to remove the invalid role in the source template before exporting again."
	} else if suggestion, _ := template.SuggestedRoleName(jskit.ToLowerCase(role)); suggestion != "" {
		hint = " Did you mean \"" + suggestion + "\"?"
	}
	result := finding(
		document,
		attribute.Line,
		attribute.Column,
		"a11y-invalid-aria",
		"\""+role+"\" is not a WAI-ARIA role, so assistive technology ignores it."+hint,
	)
	// The workaround groups split text. A separate label indicates that the
	// author also expects a named role, which "text" does not provide.
	label := template.AttributeNamed(element, "aria-label")
	named := label != nil && (label.Value.Kind == dynamicValueKind || jskit.Trim(label.Value.Text) != "")
	if !named && jskit.ToLowerCase(role) == "text" && (len(element.Children) > 0 || holdsComputedText(element, document)) {
		result.Set("contextualReason", "Safari and VoiceOver do read role=\"text\", which is used to keep split text read as one phrase.")
	}
	return result
}

// A role attribute is a fallback list, so it only fails when no token in it is a real role. ok is false where the
// TypeScript returns undefined.
func invalidRoleToken(attribute *template.MarkupAttribute) (token string, ok bool) {
	_, invalid := template.ResolveRole(attribute)
	return invalid, invalid != ""
}

func invalidAria(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document := context.Document
	if !element.IsIntrinsic {
		return nil
	}
	var findings []*rule.Finding
	for _, attribute := range element.Attributes {
		if strings.HasPrefix(attribute.Name, "aria-") && !template.ValidAttributeNames.Has(attribute.Name) {
			findings = append(findings, invalidAttributeFinding(document, attribute))
		}
		if attribute.Name != "role" {
			continue
		}
		if invalidRole, found := invalidRoleToken(attribute); found {
			findings = append(findings, invalidRoleFinding(element, context, attribute, invalidRole))
		}
	}
	return findings
}

func needsFormLabel(element *template.MarkupElement) bool {
	if !element.IsIntrinsic || !labelledControlTags[element.TagName] {
		return false
	}
	if element.TagName != "input" {
		return true
	}
	inputType := template.AttributeNamed(element, "type")
	if inputType == nil {
		return true
	}
	// A computed type could be hidden or a button, so it stays unreported.
	return inputType.Value.Kind == staticValueKind && !unlabelledInputTypes[jskit.ToLowerCase(jskit.Trim(inputType.Value.Text))]
}

// appliesPlaceholder: the browser shows and exposes a placeholder on this control.
func appliesPlaceholder(element *template.MarkupElement) bool {
	if element.TagName == "textarea" {
		return true
	}
	inputType, _ := template.StaticAttributeText(element, "type")
	return element.TagName == "input" && !inputTypesWithoutPlaceholder[jskit.ToLowerCase(jskit.Trim(inputType))]
}

func requireLabelContent(context *RuleContext) bool {
	return context.DocumentIds != nil && context.StaticMediaDocument
}

func hasLabelFromContext(element *template.MarkupElement, context *RuleContext) bool {
	ancestors := context.Ancestors
	id := template.AttributeNamed(element, "id")
	// A control in a `<slot>`'s fallback content is labelled by whichever parent fills or wraps the slot.
	if someElement(ancestors, func(ancestor *template.MarkupElement) bool {
		if template.IsOpaqueWrapper(ancestor) || ancestor.TagName == "slot" {
			return true
		}
		if ancestor.TagName != "label" || (requireLabelContent(context) && template.IsEmptyLabel(ancestor)) {
			return false
		}
		// An explicit for replaces the implicit association with a nested control.
		target, explicit := template.StaticAttributeText(ancestor, "for")
		if !explicit || ancestor.HasSpreadAttributes {
			return true
		}
		return id != nil && (id.Value.Kind == template.MarkupValueDynamic ||
			template.DecodeCharacterReferences(target, nil) == template.DecodeCharacterReferences(id.Value.Text, nil))
	}) {
		return true
	}
	if id == nil {
		return false
	}
	// A fragment may receive a label from its parent. A complete static page can rule that out for an exposed control.
	if !context.FormContext.HasStaticLabelFor &&
		(context.DocumentIds == nil ||
			!context.StaticMediaDocument ||
			template.MayPreventTabFocus(element, nil) ||
			coreautofocus.SvgAncestorMayHide(ancestors, context.SvgVisibility, func(candidate *template.MarkupElement) bool {
				return template.MayPreventTabFocus(candidate, nil)
			})) {
		return true
	}
	return template.LabelMayTargetId(id, context.FormContext) || labelledInSameTemplate(id, context)
}

func missingFormLabel(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	if !needsFormLabel(element) || element.HasSpreadAttributes {
		return nil
	}
	// A control the user and assistive technology never reach needs no label: a honeypot, a file input behind a button.
	if hiddenControl(element, context) ||
		template.IsHiddenFromAssistiveTechnology(element) ||
		template.MayBePresentationalControl(element, context.Ancestors) ||
		isHiddenByOwnMarkup(element, context) ||
		isUndisplayedFilePicker(element) ||
		hiddenUploadField(element, context) {
		return nil
	}
	// An aria-hidden ancestor alone does not take an otherwise tabbable control out of keyboard navigation.
	if context.StaticMediaDocument {
		hidesControl := isHiddenInStaticHtml
		if coreautofocus.IsKnownTabStop(element, nil) {
			hidesControl = isVisuallyHiddenInStaticHtml
		}
		if someElement(context.Ancestors, hidesControl) {
			return nil
		}
	}
	if context.IncludesOtherTemplates {
		return nil
	}
	// A blank aria-label or title, or an aria-labelledby that names nothing, leaves the control unlabelled.
	if template.MaySupplyName(element, "aria-label") || template.MaySupplyName(element, "title") ||
		coreautofocus.LabelledByMaySupplyName(element, context.DocumentIds) {
		return nil
	}
	if hasLabelFromContext(element, context) || isTakenOffPage(element, context) {
		return nil
	}
	// Browsers expose a placeholder as the name, so the problem is that the hint vanishes, not that nothing is announced.
	problem := "has no label, so screen readers announce it without saying what to enter"
	if appliesPlaceholder(element) && template.MaySupplyName(element, "placeholder") {
		problem = "relies on its placeholder as its only label, which disappears while typing and is not a reliable name"
	}
	result := finding(
		context.Document,
		element.Line,
		element.Column,
		"a11y-missing-form-label",
		"<"+element.TagName+"> "+problem+". Wrap it in a <label>, point a <label for> at its id, or add aria-label.",
	)
	if template.IsHiddenFilePicker(element, context.Document) {
		result.Set("contextualReason", "Scoped CSS hides this file input. Check that its visible trigger has an accessible name.")
	} else if mirrorsSwitch(element, context) {
		result.Set("contextualReason", "This transparent checkbox appears to submit the parent switch’s state. Verify that the switch is named and the checkbox is not announced separately.")
	} else if triggeredScopedPicker(element, context.Document) {
		result.Set("contextualReason", "Scoped CSS appears to hide this file input. Check whether another style shows it and whether the trigger has an accessible name.")
	} else if styledFilePicker(element, context.Document) {
		result.Set("contextualReason", "Local styles appear to hide this file input. Check whether its separate trigger has an accessible name.")
	} else if element.TagName == "input" && template.IsStaticValue(element, "type", "file") &&
		template.HasHiddenInlineStyle(element, false, template.HiddenStyleSelf) {
		result.Set("contextualReason", "Inline styles hide this file input. Check whether a stylesheet makes it visible and whether its trigger has an accessible name.")
	} else if reason := hiddenStandInReason(element, context.Document); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := formLabelProxyReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := editorSourceReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if isInUnusedHiddenForm(context) {
		result.Set("contextualReason", hiddenFormReason)
	} else if reason := hiddenFieldStaysHiddenReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := unusableFieldReason(element, context.Document); reason != "" {
		result.Set("contextualReason", reason)
	} else if labelledByCallers(element, context) {
		result.Set("contextualReason", callerLabelReason)
	} else if labelledByFallthrough(element, context) {
		result.Set("contextualReason", fallthroughLabelReason)
	} else if labelledByIncluders(element, context) {
		result.Set("contextualReason", fragmentLabelReason)
	}
	return []*rule.Finding{result}
}

// isAbsolutePath is node:path isAbsolute: a leading separator, and on Windows a drive prefix too.
func isAbsolutePath(file string) bool {
	if strings.HasPrefix(file, "/") {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	if strings.HasPrefix(file, "\\") {
		return true
	}
	return len(file) >= 3 && file[1] == ':' && (file[2] == '/' || file[2] == '\\') &&
		((file[0] >= 'a' && file[0] <= 'z') || (file[0] >= 'A' && file[0] <= 'Z'))
}

// markHtmlFixture reads the workspace through fileSystem; a nil fileSystem scopes the file name by its slashes alone.
func markHtmlFixture(fileSystem vfs.FS, document *template.MarkupDocument, result *rule.Finding) {
	if !plainHtmlFile.Test(document.File) {
		return
	}
	scopedPath := scopedDocumentPath(fileSystem, document.File)
	if reason := unservedPageReason(fileSystem, document.File, scopedPath); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := savedHtmlFixtureReason(fileSystem, document, scopedPath); reason != "" {
		result.Set("contextualReason", reason)
	}
}

// scopedDocumentPath is the file below its workspace, so ancestor folders do not classify it.
func scopedDocumentPath(fileSystem vfs.FS, file string) string {
	if isAbsolutePath(file) && fileSystem != nil {
		return sharedmisc.WorkspaceScopedPath(fileSystem, file, nil)
	}
	return strings.ReplaceAll(file, "\\", "/")
}

// unservedPageReason says why the page is likely not one that visitors open, or "" when nothing does.
func unservedPageReason(fileSystem vfs.FS, file string, scopedPath string) string {
	if reason := reportcontext.MarkupSpecimenReason(fileSystem, file, scopedPath); reason != "" {
		return reason
	}
	switch kind := sharedmisc.TestPathKindOf(scopedPath); {
	case kind == sharedmisc.TestPathFixture || kind == sharedmisc.TestPathTestDirectory || testPageName.Test(scopedPath):
		return "HTML fixture for tests; verify whether this document is served to users."
	case kind == sharedmisc.TestPathE2E:
		return "Page for end-to-end tests; verify whether this document is served to users."
	case maintanalysis.IsVendoredSourcePath(scopedPath) || vendoredAssetPath.Test(scopedPath):
		return "Third-party page copied into the project; its markup is its authors' to change."
	case purgeInputPath.MatchString(scopedPath) && !documentationPath.MatchString(scopedPath):
		return "The folder says this page is input for a tool that removes unused styles. Check whether anyone opens it."
	}
	return ""
}

// A localized Angular build (`i18n` locales with `localize` on) sets the root page's lang itself.
func isLocalizedAngularIndex(fileSystem vfs.FS, file string) bool {
	if fileSystem == nil || !isAbsolutePath(file) {
		return false
	}
	page := tspath.NormalizePath(file)
	for directory := tspath.GetDirectoryPath(page); ; {
		if text, ok := fileSystem.ReadFile(tspath.CombinePaths(directory, "angular.json")); ok {
			indexName := strings.TrimPrefix(page, directory+"/")
			return strings.Contains(text, `"i18n"`) && angularLocalizeOn.Test(text) && strings.Contains(text, `"`+indexName+`"`)
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			return false
		}
		directory = parent
	}
}

// htmlMissingLang is an ElementRule over fileSystem, which markHtmlFixture reads the workspace through.
func htmlMissingLang(fileSystem vfs.FS) ElementRule {
	return func(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
		document := context.Document
		if element.TagName != "html" || !element.IsIntrinsic || element.HasSpreadAttributes {
			return nil
		}
		lang, written := template.StaticAttributeText(element, "lang")
		// JSX literals are decoded by the parser. Expression strings retain their ampersands.
		blank := jskit.Trim(lang) == "" || document.StandaloneHtml && strings.Contains(lang, "&") && !hasNonblankName(lang)
		if (written && blank) || !template.HasAttribute(element, "lang") && !mergesRootLanguage(document) {
			result := finding(
				document,
				element.Line,
				element.Column,
				"a11y-html-missing-lang",
				"The <html> element has no lang, so screen readers guess the language and may read the page with the wrong pronunciation. Add lang with the page language, such as lang=\"en\".",
			)
			markHtmlFixture(fileSystem, document, result)
			if result.String("contextualReason") == "" && emptyAlternateLayout(document, element) {
				result.Set("contextualReason", "This layout returns an empty body. Another document in the file specifies a language. Check whether this branch ever renders content.")
			}
			if result.String("contextualReason") == "" && document.StandaloneHtml {
				if isWordExport(document) {
					result.Set("contextualReason", "This looks like a Word export with a language on the body. Check whether the source document should be updated instead.")
				} else if isNotebookDemo(document) && notebookOnlyBody(document, element) {
					result.Set("contextualReason", "This appears to be a generated notebook demo. Check the export template before editing the page language.")
				}
			}
			if result.String("contextualReason") == "" && document.StandaloneHtml && emptyRedirectPage(document, element) {
				result.Set("contextualReason", "This empty page redirects immediately. Check the language on the destination page.")
			}
			if result.String("contextualReason") == "" && document.StandaloneHtml && emptyBackgroundPage(document) {
				result.Set("contextualReason", "This looks like an empty background document. Check whether it ever displays content that needs a language.")
			}
			if result.String("contextualReason") == "" && document.StandaloneHtml {
				if reason := machineDocumentLangReason(fileSystem, document); reason != "" {
					result.Set("contextualReason", reason)
				}
			}
			if result.String("contextualReason") == "" && quasarSetsLanguage(fileSystem, document) {
				result.Set("contextualReason", quasarLanguageReason)
			}
			if result.String("contextualReason") == "" && isLocalizedAngularIndex(fileSystem, document.File) {
				result.Set("contextualReason", "Angular's localize build writes lang into this page for each locale.")
			}
			if result.String("contextualReason") == "" && inlineScriptSetsDocumentLanguage(document, element) {
				result.Set("contextualReason", inlineScriptLanguageReason)
			}
			if result.String("contextualReason") == "" && document.StandaloneHtml {
				if reason := unreadDocumentReason(fileSystem, document); reason != "" {
					result.Set("contextualReason", reason)
				}
			}
			if result.String("contextualReason") == "" && document.StandaloneHtml {
				if reason := languageFromElsewhereReason(fileSystem, document); reason != "" {
					result.Set("contextualReason", reason)
				}
			}
			if result.String("contextualReason") == "" && document.StandaloneHtml {
				if reason := startupLanguageReason(fileSystem, document); reason != "" {
					result.Set("contextualReason", reason)
				}
			}
			return []*rule.Finding{result}
		}
		return nil
	}
}

func htmlInvalidLang(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document := context.Document
	if element.TagName != "html" || !element.IsIntrinsic || element.HasSpreadAttributes {
		return nil
	}
	for _, attribute := range element.Attributes {
		if attribute.Name == "lang" && attribute.Value.Kind == dynamicValueKind {
			return nil
		}
	}
	lang, written := template.StaticAttributeText(element, "lang")
	// Decode literal HTML once. Leave unresolved references and template expressions alone.
	if document.StandaloneHtml {
		lang = template.DecodeCharacterReferences(lang, nil)
	}
	if !written || jskit.Trim(lang) == "" || strings.Contains(lang, "&") || languagePlaceholder.Test(lang) ||
		template.WellFormedLanguageTag(lang) {
		return nil
	}
	return []*rule.Finding{
		finding(
			document,
			element.Line,
			element.Column,
			"a11y-html-invalid-lang",
			"The <html> lang value is not a well-formed BCP 47 language tag. Set it to the actual page language, such as en-US.",
		),
	}
}

func isHiddenInStaticHtml(element *template.MarkupElement) bool {
	return hasStaticAriaHidden(element) || isVisuallyHiddenInStaticHtml(element)
}

func styleMayOverrideHidden(element *template.MarkupElement) bool {
	if !template.HasAttribute(element, "style") {
		return false
	}
	style, written := template.StaticAttributeText(element, "style")
	return !written || styleOverrides.Test(style)
}

func isVisuallyHiddenInStaticHtml(element *template.MarkupElement) bool {
	hidden, written := template.StaticAttributeText(element, "hidden")
	// Hidden Until Found can be revealed without script. An entity in the raw attribute can encode that keyword.
	return written &&
		!strings.Contains(hidden, "&") &&
		jskit.ToLowerCase(jskit.Trim(hidden)) != "until-found" &&
		!styleMayOverrideHidden(element)
}

func iframeMissingTitle(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors := context.Document, context.Ancestors
	documentIds, mediaDocumentIds, staticMediaDocument := context.DocumentIds, context.MediaDocumentIds, context.StaticMediaDocument
	if element.TagName != "iframe" || !element.IsIntrinsic || element.HasSpreadAttributes {
		return nil
	}
	// A stylesheet's !important rules can override normal inline declarations, except in hidden <noscript> trackers.
	hiddenInNoscript := someElement(ancestors, func(ancestor *template.MarkupElement) bool {
		return ancestor.TagName == "noscript"
	}) && template.HasHiddenInlineStyle(element, false, template.HiddenStyleSelf)
	if template.MaySupplyName(element, "title") ||
		template.MaySupplyName(element, "aria-label") ||
		coreautofocus.LabelledByMaySupplyName(element, mediaDocumentIds) ||
		template.IsHiddenFromAssistiveTechnology(element) ||
		(staticMediaDocument && documentIds != nil && (isHiddenInStaticHtml(element) || someElement(ancestors, isHiddenInStaticHtml))) ||
		isHiddenByOwnMarkup(element, context) ||
		hiddenInNoscript {
		return nil
	}
	result := finding(
		document,
		element.Line,
		element.Column,
		"a11y-iframe-missing-title",
		"This <iframe> has no title, so screen readers cannot tell users what it contains. Add a title that describes the embedded content.",
	)
	if reason := suppliedByParentReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if frameIsNeverShown(element, document) {
		result.Set("contextualReason", undisplayedFrameReason)
	}
	return []*rule.Finding{result}
}

func positiveTabindex(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document := context.Document
	tabindex := template.AttributeNamed(element, "tabindex")
	if !element.IsIntrinsic || tabindex == nil || tabindex.Value.Kind != staticValueKind {
		return nil
	}
	text := jskit.Trim(tabindex.Value.Text)
	if !positiveIntegerText.Test(text) {
		return nil
	}
	if parsed, ok := jskit.ParseInt(text, 10); ok && parsed <= 0 {
		return nil
	}
	result := finding(
		document,
		tabindex.Line,
		tabindex.Column,
		"a11y-positive-tabindex",
		"tabindex=\""+text+"\" moves this element ahead of the natural keyboard order, so Tab jumps around the page. Use tabIndex 0 or -1 and order the elements in the markup instead.",
	)
	if reason := copiedViewerReason(document); reason != "" {
		result.Set("contextualReason", reason)
	} else if element.TagName == "input" && context.MediaDocumentIds != nil {
		// A complete page with no scripts or inline handlers cannot switch this input to a visible type.
		if inputType, _ := template.StaticAttributeText(element, "type"); strings.EqualFold(inputType, "hidden") {
			result.Set("contextualReason", "This hidden input cannot receive focus, so its tabindex does not affect the keyboard order.")
		}
	}
	return []*rule.Finding{result}
}

func viewportDirectives(content string) map[string]string {
	directives := map[string]string{}
	for _, part := range viewportSeparator.Split(content) {
		pieces := strings.Split(part, "=")
		if len(pieces) > 1 {
			directives[jskit.ToLowerCase(jskit.Trim(pieces[0]))] = jskit.ToLowerCase(jskit.Trim(strings.Join(pieces[1:], "=")))
		}
	}
	return directives
}

// zoomRestriction returns the restricting directive; ok is false where the TypeScript returns undefined.
func zoomRestriction(directives map[string]string) (restriction string, ok bool) {
	if userScalable, present := directives["user-scalable"]; present &&
		(userScalable == "no" || userScalable == "0" || userScalable == "false") {
		return "user-scalable=" + userScalable, true
	}
	maximumScaleText, present := directives["maximum-scale"]
	if present {
		// NaN fails every comparison, so an unparsable value restricts nothing.
		if maximumScale, parsed := jskit.ParseFloat(maximumScaleText); parsed && maximumScale < minimumZoomLimit {
			return "maximum-scale=" + maximumScaleText, true
		}
	}
	return "", false
}

func viewportContent(element *template.MarkupElement, document *template.MarkupDocument) (string, bool) {
	if element.TagName != "meta" || !element.IsIntrinsic {
		return "", false
	}
	name, _ := template.StaticAttributeText(element, "name")
	if document.StandaloneHtml {
		name = template.DecodeCharacterReferences(name, nil)
	}
	if jskit.ToLowerCase(jskit.Trim(name)) != "viewport" {
		return "", false
	}
	content, written := template.StaticAttributeText(element, "content")
	// HTML resolves references before parsing directives. A reference's semicolon is not a separator.
	if document.StandaloneHtml {
		content = template.DecodeCharacterReferences(content, nil)
	}
	return content, written
}

func viewportZoomDisabled(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document := context.Document
	content, written := viewportContent(element, document)
	if !written {
		return nil
	}
	restriction, restricted := zoomRestriction(viewportDirectives(content))
	if !restricted {
		return nil
	}
	advice := "Remove it, or allow a maximum-scale of at least 2."
	if strings.HasPrefix(restriction, "user-scalable") {
		// No maximum-scale brings back the zoom that user-scalable turns off.
		advice = "Remove it, and keep any maximum-scale at 2 or more."
	}
	result := finding(
		document,
		element.Line,
		element.Column,
		"a11y-viewport-zoom-disabled",
		"The viewport meta tag sets "+restriction+", which can limit pinch zoom in the document where it is rendered. "+advice,
	)
	if reason := framedPageReason(context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := replacedViewportReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if opensInElectron(context) {
		result.Set("contextualReason", electronPageReason)
	} else if opensInMacApp(context) {
		result.Set("contextualReason", macAppPageReason)
	}
	return []*rule.Finding{result}
}

// isLinkTextTrailingPunctuation is linkTextTrailingPunctuation, /[\s.,;:!?>→»…-]/, for one UTF-16 code unit: an
// astral character ends in a low surrogate, which no member of the class matches.
func isLinkTextTrailingPunctuation(character rune) bool {
	if jskit.IsWhitespace(character) {
		return true
	}
	switch character {
	case '.', ',', ';', ':', '!', '?', '>', '→', '»', '…', '-':
		return true
	}
	return false
}

// Text after the last word that does not change what the link says: "Read more?" and "click here!" are generic too.
func normalizedLinkText(text string) string {
	normalized := jskit.ToLowerCase(jskit.Trim(whitespaceRun.Replace(text, func(match *jsre.Match) string { return " " })))
	runes := []rune(normalized)
	end := len(runes)
	for end > 0 && runes[end-1] < 0x10000 && isLinkTextTrailingPunctuation(runes[end-1]) {
		end--
	}
	return string(runes[:end])
}

func linkTextNotDescriptive(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	document, ancestors, documentIds := context.Document, context.Ancestors, context.DocumentIds
	if element.TagName != "a" || !element.IsIntrinsic || element.HasSpreadAttributes {
		return nil
	}
	if element.StaticText == nil ||
		template.MaySupplyName(element, "aria-label") ||
		coreautofocus.LabelledByMaySupplyName(element, documentIds) {
		return nil
	}
	for _, name := range template.ContentSettingAttributes {
		if template.HasAttribute(element, name) {
			return nil
		}
	}
	hasDestination := false
	for _, name := range linkDestinationAttributes {
		if template.HasAttribute(element, name) {
			hasDestination = true
			break
		}
	}
	if !hasDestination {
		return nil
	}
	if template.IsPossiblyHidden(element) || someElement(ancestors, template.IsPossiblyHidden) {
		return nil
	}
	text := normalizedLinkText(*element.StaticText)
	if !genericLinkTexts[text] {
		return nil
	}
	result := finding(
		document,
		element.Line,
		element.Column,
		"a11y-link-text-not-descriptive",
		"The link text \""+text+"\" says nothing about where the link goes, and screen reader users often browse a list of links out of context. Use text that names the destination, or add an aria-label.",
	)
	if isIndexEntry(element, document) {
		result.Set("contextualReason", indexedNameReason)
	}
	return []*rule.Finding{result}
}

// `cc-number` keeps its hyphen; every other name is compared without separators so `given_name` and `givenName` match.
func isPersonalDataName(rawName string) bool {
	name := jskit.ToLowerCase(jskit.Trim(rawName))
	if strings.HasPrefix(name, creditCardNamePrefix) {
		return true
	}
	return personalDataNames[personalDataSeparators.Replace(name, func(match *jsre.Match) string { return "" })]
}

// A `name` that says nothing about the data must not hide an `id` that does, so either one may match.
func hasPersonalDataName(element *template.MarkupElement) bool {
	id, hasId := template.StaticAttributeText(element, "id")
	name, _ := template.StaticAttributeText(element, "name")
	if isPersonalDataName(name) || isPersonalDataName(id) {
		return true
	}
	if !hasId {
		return false
	}
	// A suffixed id such as emailControl needs an independent match from the Angular form binding.
	field := jskit.ToLowerCase(controlSuffix.Replace(id, func(match *jsre.Match) string { return "" }))
	if field == "" || !isPersonalDataName(field) {
		return false
	}
	if formControlName, present := template.StaticAttributeText(element, "formcontrolname"); present && jskit.ToLowerCase(formControlName) == field {
		return true
	}
	for _, attribute := range element.Attributes {
		if attribute.Value.Kind == dynamicValueKind && jskit.ToLowerCase(attribute.Value.BoundField) == field {
			return true
		}
	}
	return false
}

// A computed value that the field writes back as the user types (`value={email} onChange={…}`, `v-model`,
// `bind:value`) is form state that usually starts empty, not existing data.
func isControlledValue(element *template.MarkupElement, value *template.MarkupAttribute) bool {
	if value.TwoWayBinding {
		return true
	}
	for _, name := range valueChangeHandlers {
		if template.HasAttribute(element, name) {
			return true
		}
	}
	return false
}

// A blank value is an empty field to fill in; another computed value may hold existing data.
func hasExistingValue(element *template.MarkupElement) bool {
	for _, name := range []string{"value", "defaultvalue"} {
		attribute := template.AttributeNamed(element, name)
		if attribute == nil {
			continue
		}
		if attribute.Value.Kind == staticValueKind {
			if jskit.Trim(attribute.Value.Text) != "" {
				return true
			}
			continue
		}
		if name == "defaultvalue" || !isControlledValue(element, attribute) {
			return true
		}
	}
	return false
}

// A member of a `config` or `settings` object, such as an administrator's contact address.
var settingMember = jsre.MustCompile(`^\s*[\w$.]*(?:[Cc]onfig|[Ss]ettings)\??\.[\w$]+\s*$`, "")

// isBoundToSetting: the field edits a stored setting, not the visitor's own details.
func isBoundToSetting(element *template.MarkupElement, document *template.MarkupDocument) bool {
	value := template.AttributeNamed(element, "value")
	return value != nil && value.TwoWayBinding &&
		settingMember.Test(template.WrittenValue(document, value))
}

func isPersonalDataInput(element *template.MarkupElement) bool {
	inputType := template.AttributeNamed(element, "type")
	if inputType != nil && inputType.Value.Kind == dynamicValueKind {
		return false
	}
	typeText := ""
	if inputType != nil && inputType.Value.Kind == staticValueKind {
		typeText = jskit.ToLowerCase(jskit.Trim(inputType.Value.Text))
	}
	if personalDataInputTypes[typeText] {
		return true
	}
	if !textLikeInputTypes[typeText] {
		return false
	}
	return hasPersonalDataName(element)
}

// Only an earlier legend that definitely renders can disqualify a direct
// legend from the first-legend exception. A component could itself render one.
func fieldsetDisablesBranch(fieldset, branch *template.MarkupElement) bool {
	if !branch.IsIntrinsic || branch.TagName == "template" || branch.TagName == "ng-container" {
		return false
	}
	if branch.TagName != "legend" {
		return true
	}
	for _, child := range fieldset.Children {
		if child == branch {
			return false
		}
		if child.IsIntrinsic && child.TagName == "legend" && !child.IsConditional {
			return true
		}
	}
	return false
}

func disabledByFieldset(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	branch := element
	for _, ancestor := range slices.Backward(ancestors) {
		if ancestor.IsIntrinsic && ancestor.TagName == "fieldset" && isAlwaysDisabled(ancestor) && fieldsetDisablesBranch(ancestor, branch) {
			return true
		}
		branch = ancestor
	}
	return false
}

func inputMissingAutocomplete(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	if element.TagName != "input" || !element.IsIntrinsic || element.HasSpreadAttributes {
		return nil
	}
	autocomplete := template.AttributeNamed(element, "autocomplete")
	if autocomplete != nil && (autocomplete.Value.Kind == dynamicValueKind || jskit.Trim(autocomplete.Value.Text) != "") ||
		template.HasAttribute(element, "hidden") {
		return nil
	}
	if template.HasAttribute(element, "disabled") || template.HasAttribute(element, "readonly") {
		return nil
	}
	// A field that already holds a value edits existing data, such as a settings or admin form, not the visitor's own details.
	if hasExistingValue(element) {
		return nil
	}
	if !isPersonalDataInput(element) || template.FormMayDisableAutocomplete(element, context.FormContext) ||
		disabledByFieldset(element, context.Ancestors) || isBoundToSetting(element, context.Document) {
		return nil
	}
	result := finding(
		context.Document,
		element.Line,
		element.Column,
		"a11y-input-missing-autocomplete",
		"This input asks for personal data but has no autocomplete, so browsers and assistive technology cannot fill it in for people who find typing hard. Add autocomplete with the matching token, such as autocomplete=\"email\".",
	)
	if template.IsMessageAddress(element) || editsRecipientList(element, context.Ancestors) {
		result.Set("contextualReason", "The field appears to address a message. Check whether it asks for the visitor’s own email.")
	} else if isInvitationAddress(element, context) || sendsInvitation(element, context) {
		result.Set("contextualReason", "The field appears to invite somebody else. Check whether it asks for the visitor’s own email.")
	} else if reason := addressAction(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if reason := angularAddressPurpose(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if editsMockProfile(element, context.Document) {
		result.Set("contextualReason", "This test form uses a mock profile. Check whether it expects a visitor’s own information.")
	} else if editsOtherContact(element, context) {
		result.Set("contextualReason", "This form appears to edit another person’s contact details. Check whose information the field expects before enabling autocomplete.")
	} else if reason := somebodyElsesFieldReason(element, context); reason != "" {
		result.Set("contextualReason", reason)
	} else if !asksVisitor(element, context) {
		result.Set("contextualReason", "Nothing near the field says it asks for the visitor's own details. Check whose information it expects before enabling autocomplete.")
	}
	return []*rule.Finding{result}
}

// isInvitationAddress: an email field that invites says so in its own attributes or file name. A page that also asks for
// a password is somebody accepting an invitation, so the address there is their own.
func isInvitationAddress(element *template.MarkupElement, context *RuleContext) bool {
	if typeText, _ := template.StaticAttributeText(element, "type"); jskit.ToLowerCase(typeText) != "email" {
		return false
	}
	if passwordInput.Test(context.Document.Text) {
		return false
	}
	if inviteName.Test(context.Document.File[strings.LastIndexAny(context.Document.File, `/\`)+1:]) {
		return true
	}
	for _, attribute := range element.Attributes {
		if inviteName.Test(attribute.Value.Text) || inviteName.Test(attribute.Value.ValueField) {
			return true
		}
	}
	return false
}

// newElementRules lists the rules in the order they run for every element.
func newElementRules(fileSystem vfs.FS) []ElementRule {
	return []ElementRule{
		dataTableMissingHeaders,
		imgMissingAlt,
		coreautofocus.ButtonMissingName,
		buttonMissingType,
		coreautofocus.NestedInteractive,
		clickableNonInteractive,
		invalidAria,
		func(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
			return coreautofocus.InvalidIdReference(element, context.DocumentReference())
		},
		func(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
			return coreautofocus.SvgImageMissingName(element, context.DocumentReference())
		},
		missingFormLabel,
		htmlMissingLang(fileSystem),
		htmlInvalidLang,
		iframeMissingTitle,
		ariaHiddenFocus,
		positiveTabindex,
		viewportZoomDisabled,
		linkTextNotDescriptive,
		mediaAutoplay,
		coreautofocus.VideoCaptionsReview,
		inputMissingAutocomplete,
		coreautofocus.PlaceholderLinkAction,
		coreautofocus.RoleMissingChecked,
	}
}

// `context.ancestors` is this same stack, so one array serves every element instead of a copy per element.
func checkElement(element *template.MarkupElement, context *RuleContext, elementRules []ElementRule, stack *[]*template.MarkupElement, findings *[]*rule.Finding) {
	if !context.IsJinja || (!element.HasSpreadAttributes && !hasServerTemplateMarkerName(element)) {
		for _, elementRule := range elementRules {
			for _, result := range elementRule(element, context) {
				explainTemplateMarkup(result, element, context)
				explainElementState(result, element, context)
				explainActionLabel(result, element, context)
				explainUnexposedElement(result, element, context)
				*findings = append(*findings, result)
			}
		}
	}
	*stack = append(*stack, element)
	context.Ancestors = *stack
	for _, child := range element.Children {
		checkElement(child, context, elementRules, stack, findings)
	}
	*stack = (*stack)[:len(*stack)-1]
	context.Ancestors = *stack
}

func hasServerTemplateMarkerName(element *template.MarkupElement) bool {
	for _, attribute := range element.Attributes {
		if template.ServerTemplateMarker.Test(attribute.Name) {
			return true
		}
	}
	return false
}

// An Angular template's `{{ }}` is an interpolation the element model already reads, not a server include.
func includesOtherTemplates(document *template.MarkupDocument) bool {
	return document.StandaloneHtml &&
		(plainHtmlFile.Test(document.File) || template.JinjaHtmlFile.Test(document.File)) &&
		template.ServerTemplateMarker.Test(document.Text)
}

// CheckMarkupInFileSystem runs the markup rules on a document, reading the workspace of an absolute HTML file through
// the file system, so callers with a context pass context.FS().
func CheckMarkupInFileSystem(fileSystem vfs.FS, document *template.MarkupDocument) []*rule.Finding {
	var stack []*template.MarkupElement
	hasIncludedTemplates := includesOtherTemplates(document)
	var documentIds coreautofocus.DocumentIds
	if plainHtmlFile.Test(document.File) {
		documentIds = coreautofocus.IndexCompleteDocumentIds(document, hasIncludedTemplates)
	}
	context := &RuleContext{FileSystem: fileSystem}
	context.Document = document
	context.DocumentIds = documentIds
	context.SvgVisibility = map[*template.MarkupElement]*coreautofocus.SvgVisibility{}
	context.Ancestors = stack
	context.IncludesOtherTemplates = hasIncludedTemplates
	context.IsJinja = template.JinjaHtmlFile.Test(document.File)
	if documentIds != nil && !coreautofocus.HasInlineEventHandlers(document) {
		context.MediaDocumentIds = documentIds
	}
	context.IsStaticHtml = plainHtmlFile.Test(document.File) && !strings.Contains(document.Text, "<script>") && !htmlScript.Test(document.Text)
	context.HasStylesheet = coreautofocus.HasDocumentStylesheet(document)
	context.StaticMediaDocument = document.StandaloneHtml &&
		plainHtmlFile.Test(document.File) &&
		!hasIncludedTemplates &&
		!coreautofocus.HasPageScriptingOrStyles(document)
	context.FormContext = template.FormAndLabelTargets(document, requireLabelContent(context))
	context.HiddenLinkAncestors = map[*template.MarkupElement]bool{}
	context.SvgLinkScopes = map[*template.MarkupElement]bool{}
	elementRules := newElementRules(fileSystem)
	var findings []*rule.Finding
	for _, root := range document.Roots {
		checkElement(root, context, elementRules, &stack, &findings)
	}
	// Markup in a Svelte `{#if}` / `{#await}` or an Angular `@if` / `@switch` branch is conditional, so the heading walk
	// starts over at it instead of comparing exclusive branches.
	if !context.IncludesOtherTemplates {
		for _, root := range document.Roots {
			headings := coreautofocus.SkippedHeadingFindings(document, root)
			explainHeadingsBehindClosedDialogs(context, root, headings)
			findings = append(findings, headings...)
		}
	}
	bitmapTemplate := len(findings) > 0 && (document.ImageResponse || isBitmapTemplate(fileSystem, document.File))
	for _, result := range findings {
		if bitmapTemplate {
			result.Set("contextualReason", "This component is rendered to an image, so its markup never reaches a screen reader.")
		}
		if result.String("contextualReason") == "" {
			markHtmlFixture(fileSystem, document, result)
		}
		markPageAudience(context, result)
		markCopiedPage(context, result)
		markUnservedPage(context, result)
	}
	return findings
}
