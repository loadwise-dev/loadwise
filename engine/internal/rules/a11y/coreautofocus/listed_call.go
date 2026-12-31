package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A logo that calls `setTab('home')` repeats the button for that tab when the tabs are drawn from an array written in
// the file: `tabs.map((tab) => <button onClick={() => setTab(tab.id)}>`.

const listedCallReason = "The list of buttons beside the element is drawn from an array in this file, and the button for this value makes the same call."

var callWithValue = regexp.MustCompile(`^((?:[\w$]+\.)*[\w$]+)\(('[^'\\]*'|"[^"\\]*"|\d+)\)$`)
var callWithEntry = regexp.MustCompile(`^((?:[\w$]+\.)*[\w$]+)\(([\w$]+)(?:\.([\w$]+))?\)$`)

// listedControl is a control in a list whose call takes something of the entry.
type listedControl struct {
	*callingControl
	entry, property string
}

type listedControlsKey struct{}

// listedControls groups the controls that are handed one name or one property by the function they call.
func listedControls(context *RuleContext) map[string][]listedControl {
	return context.Document.Memo(listedControlsKey{}, func() any {
		found := map[string][]listedControl{}
		for calls, controls := range callingControls(context) {
			called := callWithEntry.FindStringSubmatch(calls)
			if called == nil {
				continue
			}
			for _, control := range controls {
				found[called[1]] = append(found[called[1]], listedControl{control, called[2], called[3]})
			}
		}
		return found
	}).(map[string][]listedControl)
}

func repeatsListedCall(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	click := template.AttributeNamed(element, "onclick")
	if !isScriptFile(document.File) || !answersEveryClick(click, document) {
		return false
	}
	return slices.ContainsFunc(clickActionsOf(element, wholeHandler(document, click), "", context), func(action *clickAction) bool {
		called := callWithValue.FindStringSubmatch(action.calls)
		return called != nil && slices.ContainsFunc(listedControls(context)[called[1]], func(control listedControl) bool {
			return control.showsFor(called[2], element, action, context)
		})
	})
}

// showsFor: the control stands in a list that always shows and has an entry with this value.
func (control listedControl) showsFor(value string, element *template.MarkupElement, click *clickAction, context *RuleContext) bool {
	inside := append(slices.Clone(context.Ancestors), element)
	if control.naming != hasName || slices.Contains(control.path, element) || !letsControlShow(control.callingControl, element, sharedSteps(control.path, inside), context) {
		return false
	}
	own, other := renderedParts(element, control.control, context.Ancestors, control.path, context)
	if !other.known || !other.inLoop || own.inLoop {
		return false
	}
	holds := append(slices.Clone(click.asks), own.terms...)
	if slices.ContainsFunc(append(slices.Clone(other.terms), control.action.asks...), func(term string) bool { return !slices.Contains(holds, term) }) {
		return false
	}
	nodes := jsxNodes(context)
	return listHolds(nodes[control.offset], nodes[offsetOf(element, context.Document)], control, value, codeOf(context))
}

// listHolds finds the only loop around the control and looks the value up in the array it draws. A second loop around it
// may have nothing to draw, so the list has to stand in the function that draws the element.
func listHolds(node, element *ast.Node, control listedControl, value string, code *componentCode) bool {
	if node == nil || element == nil {
		return false
	}
	callback := ast.FindAncestor(node.Parent, ast.IsFunctionLike)
	if callback == nil || callback.Parent == nil || len(callback.Parameters()) == 0 || declaredIdentifier(callback.Parameters()[0]) != control.entry {
		return false
	}
	loop := callback.Parent
	if !ast.IsCallExpression(loop) || calledName(loop) != "map" || tsx.Arguments(loop)[0] != callback || !ast.IsIdentifier(calledOn(loop)) ||
		ast.FindAncestor(loop, ast.IsFunctionLike) != ast.FindAncestor(element, ast.IsFunctionLike) {
		return false
	}
	name := calledOn(loop).Text()
	declared := code.variables[name]
	list := valueOf(declared)
	if list == nil || !ast.IsVarConst(declared[0]) || !ast.IsArrayLiteralExpression(list) || losesEntries(ast.GetSourceFileOfNode(node).Text(), name) {
		return false
	}
	return slices.ContainsFunc(list.Elements(), func(entry *ast.Node) bool {
		return writesSameValue(entryValue(bareExpression(entry), control.property), value)
	})
}

// losesEntries: a constant array can still be changed in place.
func losesEntries(source, name string) bool {
	return regexp.MustCompile(`(?:^|[^\w$.])` + regexp.QuoteMeta(name) + `\s*(?:\.\s*(?:splice|shift|pop|fill|copyWithin)\(|\.length\s*=[^=]|\[[^\]]*\](?:\.[\w$]+)?\s*=[^=])`).MatchString(source)
}

// entryValue is the entry itself or the property of it that the control uses.
func entryValue(entry *ast.Node, property string) *ast.Node {
	if property == "" || !ast.IsObjectLiteralExpression(entry) {
		if property == "" {
			return entry
		}
		return nil
	}
	if slices.ContainsFunc(entry.Properties(), ast.IsSpreadAssignment) {
		return nil
	}
	for _, written := range entry.Properties() {
		if ast.IsPropertyAssignment(written) && declaredIdentifier(written) == property {
			return bareExpression(written.Initializer())
		}
	}
	return nil
}

func writesSameValue(entry *ast.Node, value string) bool {
	switch {
	case entry == nil:
		return false
	case ast.IsStringLiteralLike(entry):
		return strings.ContainsAny(value[:1], `'"`) && entry.Text() == value[1:len(value)-1]
	}
	return entry.Kind == ast.KindNumericLiteral && entry.Text() == value
}
