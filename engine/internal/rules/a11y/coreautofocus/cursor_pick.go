package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A suggestion list often keeps a highlight that the arrow keys move, marks the row at that position, and picks it on
// Enter with the function a click on the row calls. The key code may name the position (`selectItem(selectedIndex)`)
// or the entry there (`choose(results[active].id)`), and an editor may reach it through a handle the list exposes.

var positionComparison = regexp.MustCompile(`([A-Za-z_$][\w$.]*)\s*===?\s*([A-Za-z_$][\w$.]*)`)

// The click picks one thing, and may then close the list.
var rowPick = regexp.MustCompile(`^(?:(?:\([^()]*\)|[\w$]+)\s*=>\s*)?\{?\s*(?:this\.)?(?:props\.)?([A-Za-z_$][\w$]*)` +
	`\(\s*([A-Za-z_$][\w$]*)((?:\??\.[\w$]+)*)\s*((?:,[^()]*)?)\)\s*;?\s*(?:(?:on|handle)?(?:[Cc]lose|[Dd]ismiss|[Hh]ide)[\w$]*\(\s*\)\s*;?\s*)?\}?$`)

var exposedHandle = regexp.MustCompile(`\b(?:useImperativeHandle|defineExpose)\(`)

var editorKeyMethod = regexp.MustCompile(`\bonKeyDown\s*(?:=\s*)?\(\s*\{\s*event\b`)

// The most of an Enter branch and of an exposed handle that is read.
const (
	pickReach   = 450
	handleReach = 1200
)

type cursorStepKey struct{ name string }

// cursorStep finds code that moves the position up or down by one place.
func cursorStep(document *template.MarkupDocument, cursor string) *regexp.Regexp {
	return document.Memo(cursorStepKey{cursor}, func() any {
		name := regexp.QuoteMeta(cursor)
		setter := regexp.QuoteMeta("set" + strings.ToUpper(cursor[:1]) + cursor[1:])
		return regexp.MustCompile(`(?:\+\+|--)\s*(?:this\.)?` + name + `\b|\b` + name + `(?:\.value)?\s*(?:\+\+|--|\+=|-=|=[^=;\n]*[\w\])]\s*[+-]\s*1\b)|` +
			`\b` + setter + `\([\s\S]{0,300}?[\w\])]\s*[+-]\s*1\b`)
	}).(*regexp.Regexp)
}

type cursorMovesKey struct{ name string }

func movesByStep(document *template.MarkupDocument, cursor string) bool {
	return document.Memo(cursorMovesKey{cursor}, func() any {
		return cursorStep(document, cursor).MatchString(document.Text)
	}).(bool)
}

// handleServesKeys: an exposed handle that answers Enter, or that moves the highlight as well as picking it.
func handleServesKeys(context *RuleContext, handle, cursor string) bool {
	step := cursorStep(context.Document, cursor)
	return enterKey.MatchString(handle) || step.MatchString(handle) ||
		slices.ContainsFunc(codeWord.FindAllString(handle, -1), func(name string) bool { return step.MatchString(onlyBody(context, name)) })
}

// highlight is a comparison a row makes between its own position and the highlighted one.
type highlight struct{ position, cursor string }

// markedHighlights reads the comparisons of the row's attributes, either side of which may be the highlight.
func markedHighlights(element *template.MarkupElement, document *template.MarkupDocument) []highlight {
	var marks []highlight
	plain := func(side string) string { return strings.TrimSuffix(strings.TrimPrefix(side, "this."), ".value") }
	for _, attribute := range element.Attributes {
		if strings.HasPrefix(attribute.Name, "on") {
			continue
		}
		for _, compared := range positionComparison.FindAllStringSubmatch(template.WrittenValue(document, attribute), -1) {
			left, right := plain(compared[1]), plain(compared[2])
			marks = append(marks, highlight{left, right}, highlight{right, left})
		}
	}
	return slices.DeleteFunc(marks, func(mark highlight) bool { return strings.Contains(mark.cursor, ".") })
}

// keyPick is what the keyboard hands the function: the position itself, or a property of a list's entry there.
type keyPick struct {
	byPosition     bool
	list, property string
	// further is what follows the first argument, which can ask for something else than the click does.
	further string
}

var passedEvent = regexp.MustCompile(`^,\s*(?:e|ev|evt|event|\$event)$`)

// furtherArguments writes the arguments after the first alike, without the event.
func furtherArguments(written string) string {
	written = strings.TrimSuffix(strings.Join(strings.Fields(written), ""), ",")
	return passedEvent.ReplaceAllString(written, "")
}

const restOfCall = `\s*((?:,[^()]*)?)\)`

var heldAt = `([A-Za-z_$][\w$]*)\s*=\s*([\w$]+(?:\??\.[\w$]+)*)\[\s*`

// picksAt lists the calls of the function that take the highlighted position or the entry that stands there.
func picksAt(code, function, cursor string) []keyPick {
	if !strings.Contains(code, function) || !strings.Contains(code, cursor) {
		return nil
	}
	at := `(?:this\.)?` + regexp.QuoteMeta(cursor) + `(?:\.value)?\s*`
	call := `(?:^|[^\w$])` + regexp.QuoteMeta(function) + `(?:\?\.)?\(\s*`
	var picks []keyPick
	for _, found := range regexp.MustCompile(call+at+restOfCall).FindAllStringSubmatch(code, -1) {
		picks = append(picks, keyPick{byPosition: true, further: furtherArguments(found[1])})
	}
	direct := regexp.MustCompile(call + `([\w$]+(?:\??\.[\w$]+)*)\[\s*` + at + `\]!?((?:\??\.[\w$]+)*)` + restOfCall)
	for _, found := range direct.FindAllStringSubmatch(code, -1) {
		picks = append(picks, keyPick{list: listName(found[1]), property: found[2], further: furtherArguments(found[3])})
	}
	heldEntries := regexp.MustCompile(heldAt+at+`\]`).FindAllStringSubmatch(code, -1)
	if len(heldEntries) == 0 {
		return picks
	}
	passed := regexp.MustCompile(call + `([\w$]+)((?:\??\.[\w$]+)*)` + restOfCall)
	firstCall := map[string][]string{}
	for _, match := range passed.FindAllStringSubmatch(code, -1) {
		if firstCall[match[1]] == nil {
			firstCall[match[1]] = match
		}
	}
	for _, held := range heldEntries {
		if match := firstCall[held[1]]; match != nil {
			picks = append(picks, keyPick{list: listName(held[2]), property: match[2], further: furtherArguments(match[3])})
		}
	}
	return picks
}

type picksKey struct{ code, function, cursor string }

// picksThrough also follows the functions the code names, such as an `enterHandler` or an exposed method. Every row
// of a file asks for the same few calls.
func picksThrough(context *RuleContext, code, function, cursor string) []keyPick {
	return context.Document.Memo(picksKey{code, function, cursor}, func() any {
		picks := picksAt(code, function, cursor)
		for _, name := range codeWord.FindAllString(code, -1) {
			if name != function && declaredCounts(context)[name] == 1 {
				picks = append(picks, picksAt(handlerBody(context, name), function, cursor)...)
			}
		}
		return picks
	}).([]keyPick)
}

type pickCodeKey struct{}

type pickCode struct {
	code      string
	component int
	exposed   bool
}

// enterBranches is the code a key handler runs on a plain Enter.
func enterBranches(body string) []string {
	var branches []string
	for _, enter := range enterKey.FindAllStringIndex(body, -1) {
		if requiredModifier.MatchString(body[strings.LastIndexAny(body[:enter[0]], ";{}")+1 : enter[0]]) {
			continue
		}
		after := body[enter[1]:min(len(body), enter[1]+pickReach)]
		if end := anotherKey.FindStringIndex(after); end != nil {
			after = after[:end[0]]
		}
		if modified := requiredModifier.FindStringIndex(after); modified != nil {
			after = after[:modified[0]]
		}
		branches = append(branches, after)
	}
	return branches
}

// pickCodes are the Enter branches of the handlers that get key events, and the handles the component exposes.
func pickCodes(context *RuleContext) []pickCode {
	document := context.Document
	return document.Memo(pickCodeKey{}, func() any {
		var found []pickCode
		text := withoutComments(document.Text)
		var listeners []string
		for _, listener := range keyListenerName.FindAllStringSubmatch(text, -1) {
			listeners = append(listeners, listener[1])
		}
		// An editor hands its keys to a Vue suggestion list by calling this method on it, with the event in an object.
		if strings.HasSuffix(document.File, ".vue") && editorKeyMethod.MatchString(text) {
			listeners = append(listeners, "onKeyDown")
		}
		slices.Sort(listeners)
		for _, name := range slices.Compact(listeners) {
			body := onlyBody(context, name)
			if !strings.Contains(body, "ArrowDown") {
				continue
			}
			component := componentAt(document, strings.Index(document.Text, body))
			for _, branch := range enterBranches(comment.ReplaceAllString(body, "")) {
				found = append(found, pickCode{code: branch, component: component})
			}
		}
		found = append(found, modifierPickCodes(context, text)...)
		for _, exposed := range exposedHandle.FindAllStringIndex(text, -1) {
			handle := enclosedArguments(text[exposed[1]:min(len(text), exposed[1]+handleReach)])
			found = append(found, pickCode{handle, componentAt(document, exposed[0]), true})
		}
		return found
	}).([]pickCode)
}

// rowChoice is what a click on a row picks: an entry of a looped list, or the row's position in it.
type rowChoice struct {
	item, property, further, list, position string
}

// sameAsKeys reports that the keyboard hands the function what the click hands it.
func (row rowChoice) sameAsKeys(made keyPick, mark highlight, exposed bool) bool {
	switch {
	case made.further != row.further:
		return false
	case made.byPosition:
		return row.item == mark.position && row.property == ""
	case made.property != row.property:
		return false
	case row.list != "":
		return made.list == listName(row.list) && row.position == mark.position
	}
	// Grouped rows take their entry out of the loop's one; only a handle made for the keys is trusted then.
	return exposed
}

// pickedByCursor reports a row whose pick the component also makes for the highlighted position from the keyboard.
func pickedByCursor(element *template.MarkupElement, handler string, context *RuleContext) bool {
	pick := rowPick.FindStringSubmatch(strings.TrimSpace(handler))
	if pick == nil {
		return false
	}
	document := context.Document
	marks := markedHighlights(element, document)
	if len(marks) == 0 || len(pickCodes(context)) == 0 {
		return false
	}
	function, row := pick[1], rowChoice{item: pick[2], property: pick[3], further: furtherArguments(pick[4])}
	row.list, row.position = loopOver(row.item, template.AttributeNamed(element, "onclick"), element, context)
	component := componentAt(document, len(document.Text)-len(template.TextFrom(document, element.Line, element.Column)))
	return slices.ContainsFunc(marks, func(mark highlight) bool {
		return movesByStep(document, mark.cursor) && keysPick(context, component, function, row, mark)
	})
}

func keysPick(context *RuleContext, component int, function string, row rowChoice, mark highlight) bool {
	return slices.ContainsFunc(pickCodes(context), func(key pickCode) bool {
		if key.component != component || key.exposed && !handleServesKeys(context, key.code, mark.cursor) {
			return false
		}
		return slices.ContainsFunc(picksThrough(context, key.code, function, mark.cursor), func(made keyPick) bool {
			return row.sameAsKeys(made, mark, key.exposed)
		})
	})
}
