package coreautofocus

import (
	"fmt"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// closingControl is a control or component that may close an overlay.
type closingControl struct {
	control *template.MarkupElement
	// path leads from the document's root to the control's parent.
	path []*template.MarkupElement
	// hidden are the steps of the path, and the control itself, that may not be shown.
	hidden []*template.MarkupElement
}

// closingAction is what the controls that are written alike do. Rows repeat their controls, so a layer is compared
// with each action once and only then with the places the action stands.
type closingAction struct {
	controls []*closingControl
	// saysClose: a label says that the control closes something.
	saysClose bool
	// namesClosing: the click handler has a word for closing.
	namesClosing bool
	// click is the click handler, and clickCode where that handler can change a state.
	click, clickCode string
	// reachable: the controls are native ones that Tab reaches and a plain click activates.
	reachable bool
	// closesItself: an overlay component that is told how to close.
	closesItself bool
	// reported are the handlers a component is given to call.
	reported []writtenHandler
	clicked  writtenHandler
}

// writtenHandler is a handler with what it calls and the function it names.
type writtenHandler struct{ code, calls, body string }

// closingControls finds the actions a backdrop has to be compared with. A page can hold a thousand backdrops, and most
// of its controls share no word with what one of them does.
type closingControls struct {
	// always are the actions that close something whatever the backdrop does, because they say so.
	always []*closingAction
	byWord map[string][]*closingAction
	known  map[string]*closingAction
}

type closingControlsKey struct{}

var codeWord = regexp.MustCompile(`\w+`)

func closingControlsOf(context *RuleContext) *closingControls {
	return context.Document.Memo(closingControlsKey{}, func() any {
		found := &closingControls{byWord: map[string][]*closingAction{}, known: map[string]*closingAction{}}
		var collect func(elements, path, hidden []*template.MarkupElement)
		collect = func(elements, path, hidden []*template.MarkupElement) {
			for _, element := range elements {
				unshown := hidden
				if !isShownWith(element, context.Document) {
					unshown = append(hidden[:len(hidden):len(hidden)], element)
				}
				found.add(&closingControl{control: element, path: path, hidden: unshown}, context)
				if len(element.Children) > 0 {
					collect(element.Children, append(path[:len(path):len(path)], element), unshown)
				}
			}
		}
		collect(context.Document.Roots, nil, nil)
		return found
	}).(*closingControls)
}

func (controls *closingControls) add(candidate *closingControl, context *RuleContext) {
	control := candidate.control
	if control.IsIntrinsic && !TabbableControls[control.TagName] && control.TagName != "a" {
		return
	}
	reachable := isReachableCloser(control, candidate.path, context.Document)
	written := closingSource(control, reachable, context.Document)
	if written == "" {
		return
	}
	if known := controls.known[written]; known != nil {
		known.controls = append(known.controls, candidate)
		return
	}
	action := closingActionOf(candidate, reachable, context)
	controls.known[written] = action
	if saysItCloses(control, context.Document) {
		controls.always = append(controls.always, action)
		return
	}
	for word := range closingWords(control, context) {
		controls.byWord[word] = append(controls.byWord[word], action)
	}
}

// closingSource tells apart the controls that a layer has to be compared with separately, "" for one without a handler
// or label.
func closingSource(control *template.MarkupElement, reachable bool, document *template.MarkupDocument) string {
	var written strings.Builder
	for _, attribute := range control.Attributes {
		switch {
		case attribute.Name == "aria-label" || attribute.Name == "title":
			written.WriteString("\x00" + attribute.Name + "\x00" + attribute.Value.Text + handlerSource(document, attribute))
		case strings.HasPrefix(attribute.Name, "on") || closerPassedOn.MatchString(attribute.Name):
			guarded := guardedVueClick.MatchString(template.TextFrom(document, attribute.Line, attribute.Column))
			fmt.Fprintf(&written, "\x00%s\x00%t\x00%s", attribute.Name, guarded, handlerSource(document, attribute))
		}
	}
	if written.Len() == 0 {
		return ""
	}
	return fmt.Sprint(control.TagName, control.IsIntrinsic, reachable, written.String())
}

func closingActionOf(candidate *closingControl, reachable bool, context *RuleContext) *closingAction {
	control, document := candidate.control, context.Document
	click := handlerSource(document, template.AttributeNamed(control, "onclick"))
	action := &closingAction{controls: []*closingControl{candidate}, reachable: reachable, saysClose: closesByName(control, document), namesClosing: closingWord.MatchString(click),
		click: click, clickCode: click, clicked: writtenHandlerOf(click, context)}
	if identifier.MatchString(click) {
		action.clickCode = declarationStarts(click, document)
	}
	if control.IsIntrinsic {
		return action
	}
	isOverlay := overlayComponent.MatchString(control.TagName)
	for _, attribute := range control.Attributes {
		closes := closerPassedOn.MatchString(attribute.Name)
		action.closesItself = action.closesItself || isOverlay && closes
		if (closes || strings.HasPrefix(attribute.Name, "on")) &&
			!guardedVueClick.MatchString(template.TextFrom(document, attribute.Line, attribute.Column)) {
			action.reported = append(action.reported, writtenHandlerOf(handlerSource(document, attribute), context))
		}
	}
	return action
}

func writtenHandlerOf(code string, context *RuleContext) writtenHandler {
	code = strings.TrimSpace(code)
	return writtenHandler{code: code, calls: handlerCalls(code), body: namedBody(context, code)}
}

// saysItCloses covers what receivesCloser and closesSame accept without looking at the backdrop.
func saysItCloses(control *template.MarkupElement, document *template.MarkupDocument) bool {
	if closesByName(control, document) || closingWord.MatchString(handlerSource(document, template.AttributeNamed(control, "onclick"))) {
		return true
	}
	return !control.IsIntrinsic && overlayComponent.MatchString(control.TagName) &&
		slices.ContainsFunc(control.Attributes, func(attribute *template.MarkupAttribute) bool { return closerPassedOn.MatchString(attribute.Name) })
}

// closingWords are the words of everything the control's handlers run, as far as repeats and closesSame read it.
func closingWords(control *template.MarkupElement, context *RuleContext) map[string]bool {
	words := map[string]bool{}
	read := func(code string) {
		for _, word := range codeWord.FindAllString(code, -1) {
			words[word] = true
		}
	}
	for _, attribute := range control.Attributes {
		if !strings.HasPrefix(attribute.Name, "on") && !closerPassedOn.MatchString(attribute.Name) {
			continue
		}
		handler := handlerSource(context.Document, attribute)
		read(handler)
		read(namedBody(context, strings.TrimSpace(handler)))
		if attribute.Name == "onclick" && identifier.MatchString(handler) {
			read(declarationStarts(handler, context.Document))
		}
	}
	return words
}

type declarationStartsKey struct{ name string }

// declarationStarts is the first statement of every declaration of the name, which is the part closesSame searches.
func declarationStarts(name string, document *template.MarkupDocument) string {
	return document.Memo(declarationStartsKey{name}, func() any {
		declared := regexp.MustCompile(`\b(?:const|let|function)\s+` + regexp.QuoteMeta(name) + `\b[^;}]*`)
		return strings.Join(declared.FindAllString(document.Text, -1), "\n")
	}).(string)
}

// candidates are the controls that can close what the layer closes. The caller still compares each with the layer.
func (controls *closingControls) candidates(layer closing) []*closingAction {
	found := slices.Clone(controls.always)
	seen := map[string]bool{}
	for _, name := range layer.names() {
		// Each part of a name stands in the code wherever the name does.
		word := codeWord.FindString(name)
		if word != "" && !seen[word] {
			seen[word] = true
			found = append(found, controls.byWord[word]...)
		}
	}
	return found
}

// names are the names of which at least one stands in every handler that closes the same thing.
func (layer closing) names() []string {
	names := append(slices.Clone(layer.calls), layer.handler, layer.handlerCalls)
	for _, state := range layer.states {
		names = append(names, state, "set"+state, "toggle"+state)
	}
	return names
}

// isShownBeside reports that nothing but the layer itself can keep the control out of the page.
func (candidate *closingControl) isShownBeside(layer *template.MarkupElement) bool {
	return !slices.ContainsFunc(candidate.hidden, func(step *template.MarkupElement) bool { return step != layer })
}

// touches says which handlers of an action mention a name or change a state.
type touches struct{ click, clicked, reported bool }

type touchesKey struct{ what string }

// touching compares every action with one name or state, once per document: a thousand layers often switch off the
// same state.
func (controls *closingControls) touching(what string, document *template.MarkupDocument, found func(code string) bool) map[*closingAction]touches {
	return document.Memo(touchesKey{what}, func() any {
		touching := map[*closingAction]touches{}
		runs := func(written writtenHandler) bool { return found(written.code) || found(written.body) }
		for _, action := range controls.known {
			touched := touches{click: found(action.clickCode), clicked: runs(action.clicked), reported: slices.ContainsFunc(action.reported, runs)}
			if touched != (touches{}) {
				touching[action] = touched
			}
		}
		return touching
	}).(map[*closingAction]touches)
}

// comparedLayer is a layer's click with the actions that touch what it closes.
type comparedLayer struct {
	closing
	clearing map[*closingAction]touches
	running  []map[*closingAction]touches
}

func (controls *closingControls) compared(layer closing, document *template.MarkupDocument) comparedLayer {
	compared := comparedLayer{closing: layer}
	if layer.clears != nil {
		compared.clearing = controls.touching(layer.clears.String(), document, layer.clears.MatchString)
	}
	if layer.state != nil {
		compared.running = append(compared.running, controls.touching(layer.state.String(), document, layer.state.MatchString))
	}
	for _, name := range layer.calls {
		compared.running = append(compared.running, controls.touching(name, document, func(code string) bool { return runsName(code, name) }))
	}
	return compared
}

var quotedText = regexp.MustCompile(`'[^'\n]*'|"[^"\n]*"`)

// runsName leaves out a name that only stands in a string: `emit('did-dismiss')` reports a dismissal and causes none.
func runsName(code, name string) bool {
	return mentionsName(code, name) && mentionsName(quotedText.ReplaceAllString(code, "''"), name)
}

// repeats reports that another handler is the layer's own.
func (layer comparedLayer) repeats(written writtenHandler) bool {
	return written.code != "" && (written.code == layer.handler || written.calls != "" && written.calls == layer.handlerCalls)
}

// closesSame reports that the action says it closes, repeats the layer's handler, or changes the state the layer
// clears, itself or through a function the file declares.
func (action *closingAction) closesSame(layer comparedLayer) bool {
	return action.saysClose || action.click != "" && layer.handler != "" &&
		(action.clicked.code == layer.handler || action.namesClosing || layer.clearing[action].click)
}

// closes accepts a component that is told how to close or that runs what the layer runs, and a reachable control that
// closes the same thing.
func (action *closingAction) closes(layer comparedLayer) bool {
	if action.closesItself || slices.ContainsFunc(action.reported, layer.repeats) ||
		action.reachable && (action.closesSame(layer) || layer.repeats(action.clicked)) {
		return true
	}
	return slices.ContainsFunc(layer.running, func(touching map[*closingAction]touches) bool {
		touched := touching[action]
		return touched.reported || action.reachable && touched.clicked
	})
}
