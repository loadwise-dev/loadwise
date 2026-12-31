package coreautofocus

import (
	"cmp"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// The other checks for a control with the same call compare source text and refuse every condition, spread and value
// they cannot match word for word. This one reads handlers and conditions from their syntax trees: the control counts
// when all that it asks for already holds whenever the click does something.

const (
	innerControlReason  = "A named control inside the element makes the same call, so the keyboard already has the action."
	nearControlReason   = "A named control beside the element makes the same call whenever the element shows, so the keyboard already has the action."
	listedControlReason = "A named control in a list beside or inside the element makes the same call. Check that the list is never empty while the element shows."
	// The two that follow do not claim a name.
	unnamedControlReason = "A control without a name makes the same call, so the keyboard already has the action. The missing name is a finding of its own on that control."
	unreadControlReason  = "A component that the keyboard operates makes the same call, but this file does not show what it is called. Check that it has an accessible name."
)

// callingControl is a button, checkbox or switch a keyboard user can operate, with one reading of its handler.
type callingControl struct {
	control *template.MarkupElement
	path    []*template.MarkupElement
	action  *clickAction
	offset  int
	naming  controlNaming
}

// How many controls with the same call are looked at on either side of the element. A page can repeat one a thousand
// times, and the control that stands for the element is near it.
const mostControlsAside = 10

// nearest are the controls around an offset, from a list in the order of the document.
func nearest(controls []*callingControl, offset int) []*callingControl {
	next, _ := slices.BinarySearchFunc(controls, offset, func(control *callingControl, at int) int { return control.offset - at })
	return controls[max(next-mostControlsAside, 0):min(next+mostControlsAside, len(controls))]
}

type callingControlsKey struct{}

// reasonFor says what the control offers in place of the element's click.
func (candidate *callingControl) reasonFor(element *template.MarkupElement, inside []*template.MarkupElement) string {
	switch {
	case isDroppedItem(candidate.control) && slices.ContainsFunc(candidate.path[sharedSteps(candidate.path, inside):], isMenuRoot):
		return menuItemReason
	case candidate.naming == lacksReportedName:
		return unnamedControlReason
	case candidate.naming == drawsOwnContent:
		return unreadControlReason
	case slices.Contains(candidate.path, element):
		return innerControlReason
	}
	return nearControlReason
}

// Directives with a click action of their own beside the handler: `<li routerLink="/cart" (click)="closeMenu()">` also
// leaves the page, which a button that closes the menu does not.
var clickDirectives = []string{"routerlink", "uisref", "ui-sref", "ngbnavlink", "data-toggle", "data-bs-toggle", "hx-get", "hx-post"}

// sameCallControl says which control makes the click's own calls, "" when none is proven.
func sameCallControl(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	click := template.AttributeNamed(element, "onclick")
	// A cover with a text of its own may offer something else than what lies under it.
	saysItself := (fillsContainer(element) || coversScreen(element)) && holdsText(element, document)
	// With `.self` the click only counts on the element's own area, and a control still offers what it does there.
	if !answersEveryClick(click, document) && !onlyOwnArea(click, document) || hasAnyAttribute(element, clickDirectives) {
		return ""
	}
	actions := clickActionsOf(element, wholeHandler(document, click), "", context)
	if len(actions) == 0 {
		return ""
	}
	controls := callingControls(context)
	offset := offsetOf(element, document)
	inside := append(slices.Clone(context.Ancestors), element)
	withoutName, inList := "", ""
	for _, action := range actions {
		// What each control still asks for beyond the click, to find one for either answer.
		lacking := map[string]string{}
		candidates := slices.Clone(nearest(controls[action.calls], offset))
		for _, calls := range flippedCalls(action, element, context) {
			candidates = append(candidates, nearest(controls[calls], offset)...)
		}
		for _, candidate := range candidates {
			if saysItself && !slices.Contains(candidate.path, element) {
				continue
			}
			missing, stands := candidate.standsFor(element, inside, action, context)
			if !stands || len(missing) > 1 {
				continue
			}
			reason := candidate.reasonFor(element, inside)
			listed, named, complete := candidate.standsInList(inside, document), candidate.naming == hasName, len(missing) == 0
			switch {
			case listed && named && complete:
				inList = listedControlReason
			case !listed && !named && complete:
				withoutName = reason
			case !listed && named && complete:
				return reason
			}
			if listed || !named || complete {
				continue
			}
			switch lacking[oppositeTerm(missing[0])] {
			case "":
			case reason:
				return reason
			default:
				return nearControlReason
			}
			lacking[missing[0]] = reason
		}
	}
	return cmp.Or(withoutName, inList)
}

// standsInList reports a control that a template repeats for entries the element is not repeated for. The list may be empty.
func (candidate *callingControl) standsInList(inside []*template.MarkupElement, document *template.MarkupDocument) bool {
	if isScriptFile(document.File) {
		return false
	}
	steps := append(slices.Clone(candidate.path), candidate.control)
	return slices.ContainsFunc(steps[sharedSteps(steps, inside):], func(step *template.MarkupElement) bool {
		return repeatDirective.MatchString(writtenOpeningTag(step, document))
	})
}

func onlyOwnArea(click *template.MarkupAttribute, document *template.MarkupDocument) bool {
	return selfModifier.MatchString(template.TextFrom(document, click.Line, click.Column)) &&
		!slices.ContainsFunc(clickModifiers(click, document), func(modifier string) bool {
			return modifier != "self" && !slices.Contains(harmlessModifiers, modifier)
		})
}

var setsAnswer = regexp.MustCompile(`([(,=])(true|false)(\)|$)`)

// flippedCalls: while `open` holds, `setOpen(!open)` is what `setOpen(false)` is, so a button that opens and closes a
// panel closes it like the click does.
func flippedCalls(click *clickAction, element *template.MarkupElement, context *RuleContext) []string {
	answer := setsAnswer.FindStringSubmatch(click.calls)
	if answer == nil {
		return nil
	}
	var calls []string
	for _, term := range append(slices.Clone(click.asks), termsAround(element, context)...) {
		flag, negated := strings.CutPrefix(term, "!")
		if reference.MatchString(flag) && negated == (answer[2] == "true") {
			calls = append(calls, setsAnswer.ReplaceAllString(click.calls, "${1}!"+strings.ReplaceAll(flag, "$", "$$")+"${3}"))
		}
	}
	return calls
}

// standsFor reports a control that can do what the click does, and the terms it asks for that the click does not.
func (candidate *callingControl) standsFor(element *template.MarkupElement, inside []*template.MarkupElement, click *clickAction, context *RuleContext) ([]string, bool) {
	document := context.Document
	holdsControl := slices.Contains(candidate.path, element)
	runsTwice := holdsControl && !click.skipsButtons && !candidate.keepsClickFrom(element, document)
	// A template reads the state again for the second run, where a JSX handler still holds the old one.
	readsAgain := !isScriptFile(document.File) && givesOpposite.MatchString(click.calls)
	if runsTwice && (readsAgain || click.flips || candidate.action.flips || candidate.action.followed) {
		return nil, false
	}
	around := inside
	if !holdsControl {
		around = inside[:len(inside)-1]
	}
	shared := sharedSteps(candidate.path, around)
	if !letsControlShow(candidate, element, shared, context) {
		return nil, false
	}
	own, other := renderedParts(element, candidate.control, context.Ancestors, candidate.path, context)
	// In a script an entry of a list may hide any name; a template says which ones it binds.
	inOtherLoop := other.inLoop && (isScriptFile(document.File) || slices.ContainsFunc(other.loopNames, func(name string) bool { return usesName(click.calls, name) }))
	if !other.known || inOtherLoop || slices.ContainsFunc(own.loopNames, func(name string) bool { return usesName(click.calls, name) }) {
		return nil, false
	}
	holds := append(slices.Clone(click.asks), own.terms...)
	needed := append(slices.Clone(other.terms), candidate.action.asks...)
	isMissing := func(term string) bool { return !slices.Contains(holds, term) }
	if slices.ContainsFunc(needed, isMissing) {
		holds = append(holds, calleeAsks(element, click, context)...)
	}
	return slices.DeleteFunc(needed, func(term string) bool { return !isMissing(term) }), true
}

// keepsClickFrom reports that a click on the control never reaches the element around it.
func (candidate *callingControl) keepsClickFrom(element *template.MarkupElement, document *template.MarkupDocument) bool {
	between := candidate.path[slices.Index(candidate.path, element)+1:]
	return candidate.action.stops || keepsClick(candidate.control, document) || onlyOwnArea(template.AttributeNamed(element, "onclick"), document) ||
		slices.ContainsFunc(between, func(step *template.MarkupElement) bool { return keepsClick(step, document) })
}

// Components that only lay out what they are given. Any other one may keep its content closed or leave it out.
var layoutComponent = regexp.MustCompile(`^(?:(?:motion|m)\.\w+|Box|Flex|Stack|[HV]Stack|Group|Row|Col|Grid|GridItem|Center|Space|Paper|Card(?:Header|Content|Body|Footer|Actions|Title)?|Table(?:Row|Cell|Head)?|ButtonGroup|Fragment|el-(?:row|col|card|space|table-column)|a-(?:row|col|card|space)|v-(?:row|col|card|card-actions|card-title|toolbar))$`)

// letsControlShow reads every part between the shared one and the control.
func letsControlShow(candidate *callingControl, element *template.MarkupElement, shared int, context *RuleContext) bool {
	steps := append(slices.Clone(candidate.path), candidate.control)
	for index := min(shared, len(candidate.path)); index < len(candidate.path); index++ {
		step := steps[index]
		// The layer behind a dialog shows only while the dialog does.
		if step.TagName == "dialog" && isEmptyLayer(element, context.Document) {
			continue
		}
		if isMenuRoot(step) && isDroppedItem(candidate.control) {
			return letsMenuItemShow(candidate, index, context)
		}
		if !step.IsIntrinsic && !tooltipName.MatchString(step.TagName) && !layoutComponent.MatchString(step.TagName) && !showsSlot(step, steps[index+1], context) ||
			hasAnyAttribute(step, []string{"popover", "x-data"}) || !staysVisible(step, context) {
			return false
		}
	}
	return true
}

// staysVisible is isShownWith for a part whose computed style says nothing about being shown.
func staysVisible(part *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	classes, _ := template.StaticAttributeText(part, "class")
	if hiddenAtSomeWidth.MatchString(classes) {
		return false
	}
	style := template.AttributeNamed(part, "style")
	if style == nil || style.Value.Kind != template.MarkupValueDynamic {
		return isShownWith(part, document)
	}
	if !setsPlainStyle(strings.TrimSpace(template.WrittenValue(document, style)), context) {
		return false
	}
	return isShownWith(withoutComputedStyle(part), document)
}

func withoutComputedStyle(part *template.MarkupElement) *template.MarkupElement {
	unstyled := *part
	unstyled.Attributes = slices.DeleteFunc(slices.Clone(part.Attributes), func(attribute *template.MarkupAttribute) bool {
		return attribute.Name == "style" && attribute.Value.Kind == template.MarkupValueDynamic
	})
	return &unstyled
}

// setsPlainStyle accepts a style that is written out, here or in the variable it names, and hides nothing.
func setsPlainStyle(style string, context *RuleContext) bool {
	if identifier.MatchString(style) {
		declared := codeOf(context).variables[style]
		value := valueOf(declared)
		if value == nil || !ast.IsVarConst(declared[0]) || !isWrittenObject(value) {
			return false
		}
		style = "{" + ast.GetSourceFileOfNode(value).Text()[value.Pos():value.End()]
	}
	return strings.HasPrefix(style, "{") && !strings.Contains(style, "...") && !hidingStyle.MatchString(style)
}

// isWrittenObject also accepts a choice such as `today ? { color } : undefined`.
func isWrittenObject(value *ast.Node) bool {
	value = bareExpression(value)
	if ast.IsConditionalExpression(value) {
		either := value.AsConditionalExpression()
		return isWrittenObject(either.WhenTrue) && isWrittenObject(either.WhenFalse)
	}
	return ast.IsObjectLiteralExpression(value) || isNothing(value)
}

// callingControls groups the document's named controls by what they call.
func callingControls(context *RuleContext) map[string][]*callingControl {
	document := context.Document
	return document.Memo(callingControlsKey{}, func() any {
		found := map[string][]*callingControl{}
		var collect func(elements, path []*template.MarkupElement)
		collect = func(elements, path []*template.MarkupElement) {
			for _, element := range elements {
				for _, control := range controlReadings(element, path, context) {
					found[control.action.calls] = append(found[control.action.calls], control)
				}
				collect(element.Children, append(path[:len(path):len(path)], element))
			}
		}
		collect(document.Roots, nil)
		return found
	}).(map[string][]*callingControl)
}

var choiceEvents = []string{"oncheckedchange", "onchange", "onupdate:model-value", "onupdate:modelvalue", "onupdate:checked"}
var runsOnce = regexp.MustCompile(`^[^\s=>]*[.|]once\b`)
var choiceStates = []string{"checked", "modelvalue", "model-value"}

// Semantic UI draws its Menu.Item as a link without an address, which Tab does not reach.
var semanticMenu = regexp.MustCompile(`from\s+['"]semantic-ui-react(?:/[^'"]*)?['"]`)

func controlReadings(control *template.MarkupElement, path []*template.MarkupElement, context *RuleContext) []*callingControl {
	document := context.Document
	isChoice := isChoiceComponent(control) || isBubblingChoice(control)
	isMenuItem := (strings.HasSuffix(control.TagName, "Menu.Item") || isDroppedItem(control) && slices.ContainsFunc(path, isMenuRoot)) &&
		!semanticMenu.MatchString(document.Text)
	if !isChoice && !isMenuItem && !isButtonOrLink(control) || !isOperable(control, path, context) {
		return nil
	}
	naming := namingOf(control, path, context)
	if naming == showsNoName {
		return nil
	}
	events, state := []string{"onclick", "onpress"}, ""
	if isButton(control) && !control.IsIntrinsic {
		events = append(events, buttonEvents...)
	}
	if isChoice {
		events = append(events, choiceEvents...)
	}
	// Choosing a radio button never turns it off, so it does not report the opposite of what it shows.
	if isChoice && !strings.Contains(strings.ToLower(control.TagName), "radio") && !template.IsStaticValue(control, "type", "radio") {
		for _, name := range choiceStates {
			if shown := template.AttributeNamed(control, name); shown != nil && shown.Value.Kind == template.MarkupValueDynamic {
				state = strings.TrimSpace(strings.Trim(template.WrittenValue(document, shown), "{}"))
			}
		}
	}
	var readings []*callingControl
	for _, name := range events {
		attribute := template.AttributeNamed(control, name)
		if attribute == nil || attribute.CapturePhase || runsOnce.MatchString(template.TextFrom(document, attribute.Line, attribute.Column)) || !answersEveryClick(attribute, document) || spreadMayChange(control, attribute, document) {
			continue
		}
		reported := state
		if !slices.Contains(choiceEvents, name) {
			reported = ""
		}
		for _, action := range clickActionsOf(control, wholeHandler(document, attribute), reported, context) {
			withDisabled := *action
			asked, readable := enabledTerms(control, document)
			if !readable {
				continue
			}
			withDisabled.asks = append(slices.Clone(action.asks), asked...)
			// Stopping a change event leaves the click on its way.
			withDisabled.stops = action.stops && !slices.Contains(choiceEvents, name)
			readings = append(readings, &callingControl{control: control, path: path, action: &withDisabled, offset: offsetOf(control, document), naming: naming})
		}
	}
	return readings
}

var quotedLines = regexp.MustCompile(`^[^\s=>]+\s*=\s*(?:"([^"]*)"|'([^']*)')`)

// wholeHandler is handlerSource that also reads a quoted handler written over several lines.
func wholeHandler(document *template.MarkupDocument, attribute *template.MarkupAttribute) string {
	if handler := handlerSource(document, attribute); handler != "" {
		return handler
	}
	quoted := quotedLines.FindStringSubmatch(template.TextFrom(document, attribute.Line, attribute.Column))
	if quoted == nil {
		return ""
	}
	return quoted[1] + quoted[2]
}

// enabledTerms is what has to hold for the control not to be disabled.
func enabledTerms(control *template.MarkupElement, document *template.MarkupDocument) ([]string, bool) {
	var terms []string
	for _, name := range []string{"disabled", "isdisabled"} {
		disabled := template.AttributeNamed(control, name)
		if disabled == nil {
			continue
		}
		if disabled.Value.Kind != template.MarkupValueDynamic {
			return nil, false
		}
		written := strings.TrimSpace(template.WrittenValue(document, disabled))
		asked, parsed := conditionTerms(strings.TrimSuffix(strings.TrimPrefix(written, "{"), "}"), false)
		if !parsed {
			return nil, false
		}
		terms = append(terms, asked...)
	}
	asked, readable := tabStopTerms(control, document)
	return append(terms, asked...), readable
}

var chosenTabindex = regexp.MustCompile(`^(.+?)\?(-?\d+):(-?\d+)$`)

// tabStopTerms is what has to hold for Tab to reach the control: `!off` for `tabIndex={off ? -1 : 0}`.
func tabStopTerms(control *template.MarkupElement, document *template.MarkupDocument) ([]string, bool) {
	tabindex := template.AttributeNamed(control, "tabindex")
	if tabindex == nil {
		return nil, true
	}
	written := strings.Trim(template.WrittenValue(document, tabindex), "{} ")
	if !strings.Contains(written+tabindex.Value.Text, "-") {
		return nil, true
	}
	chosen := chosenTabindex.FindStringSubmatch(compact(written))
	if chosen == nil || strings.HasPrefix(chosen[2], "-") == strings.HasPrefix(chosen[3], "-") {
		return nil, false
	}
	return conditionTerms(chosen[1], strings.HasPrefix(chosen[3], "-"))
}

// A plain name is what the owner hands over, which can hold anything, such as `disabled`.
var openSpread = regexp.MustCompile(`\{\.\.\.\s*[\w$]+\s*\}|\{\.\.\.[^{}]*\{[^{}]*\b(?:tabIndex|disabled|hidden|inert|style|className)\b|\sv-bind="(?:\$attrs|\$props|props|attrs)"`)

// spreadMayChange reports a spread that can replace the handler behind which it stands or take the control away.
func spreadMayChange(control *template.MarkupElement, handler *template.MarkupAttribute, document *template.MarkupDocument) bool {
	if !control.HasSpreadAttributes {
		return false
	}
	if openSpread.MatchString(writtenOpeningTag(control, document)) {
		return true
	}
	// Vue runs the spread's listeners beside the written one.
	if !isScriptFile(document.File) {
		return !hasFileSuffix(document.File, ".vue")
	}
	after := template.TextFrom(document, handler.Line, handler.Column)
	tag := template.TextFrom(document, control.Line, control.Column)
	end := contentStart(tag)
	start := len(tag) - len(after)
	return end == 0 || start < 0 || start > end || strings.Contains(tag[start:end], "{...")
}

var changedElement = []string{"as", "component", "aschild", "as-child", "render", "is"}
var rendersControl = regexp.MustCompile(`<(?:button|a|input)\b|<[\w.]*(?:Button|Btn|Link|Pressable|Slot|Checkbox|Switch|Radio|Comp|Component|Tag|Element|Root)\b|\bstyled\b|\brole=|createElement|\bcva\(`)

type drawnControlKey struct{ component string }

// isOperable: the keyboard reaches the control when enabledTerms hold, and it is not drawn as something else.
func isOperable(control *template.MarkupElement, path []*template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	inForm := control.TagName == "button" && slices.ContainsFunc(path, func(step *template.MarkupElement) bool { return step.TagName == "form" })
	if submitsForm(control, inForm) || hasAnyAttribute(control, changedElement) || disabledByFieldset(path) || !staysVisible(control, context) ||
		saysDisabled(control, document) || template.HasAttribute(control, "readonly") {
		return false
	}
	source := drawnSource(control, context)
	return control.IsIntrinsic || source == "" || rendersControl.MatchString(source)
}

// saysDisabled leaves out a computed aria-disabled, which does not keep a control from being activated.
func saysDisabled(control *template.MarkupElement, document *template.MarkupDocument) bool {
	disabled := template.AttributeNamed(control, "aria-disabled")
	if disabled == nil {
		return false
	}
	if disabled.Value.Kind == template.MarkupValueDynamic {
		return strings.Trim(template.WrittenValue(document, disabled), "{} ") == "true"
	}
	return !template.IsStaticValue(control, "aria-disabled", "false")
}

// drawnSource is the code of the component that draws the control, "" for a native tag or a component not found.
func drawnSource(control *template.MarkupElement, context *RuleContext) string {
	if control.IsIntrinsic {
		return ""
	}
	return context.Document.Memo(drawnControlKey{control.TagName}, func() any { return componentSource(control.TagName, context) }).(string)
}

// `v-t` is the directive of vue-i18n that writes a translation into the element.
var nativeNames = []string{"aria-label", "aria-labelledby", "title", "v-text", "v-t"}

// What a component draws or hands on as the name of its control. On a native tag these mean nothing.
var componentNames = append([]string{"arialabel", "label", "tooltip", "text", "accessibilitylabel"}, nativeNames...)

// saysWhatItDoes looks for a name in the attributes, in the text inside or in a label for the control.
func saysWhatItDoes(control *template.MarkupElement, path []*template.MarkupElement, document *template.MarkupDocument) bool {
	naming := componentNames
	if control.IsIntrinsic {
		naming = nativeNames
	}
	if slices.ContainsFunc(naming, func(name string) bool { return template.MaySupplyName(control, name) }) ||
		slices.ContainsFunc(path, func(step *template.MarkupElement) bool { return step.TagName == "label" || step.TagName == "Label" }) {
		return true
	}
	if id := template.AttributeNamed(control, "id"); id != nil && labelsFor(document)[labelTarget(id, document)] {
		return true
	}
	return holdsText(control, document)
}

func labelTarget(attribute *template.MarkupAttribute, document *template.MarkupDocument) string {
	return strings.Trim(template.WrittenValue(document, attribute), "{} ")
}

type labelsForKey struct{}

// labelsFor are the ids, as written, that the labels of the document name.
func labelsFor(document *template.MarkupDocument) map[string]bool {
	return document.Memo(labelsForKey{}, func() any {
		targets := map[string]bool{}
		for _, element := range template.WalkElements(document.Roots) {
			for _, name := range []string{"for", "htmlfor"} {
				if target := template.AttributeNamed(element, name); target != nil {
					targets[labelTarget(target, document)] = true
				}
			}
		}
		return targets
	}).(map[string]bool)
}
