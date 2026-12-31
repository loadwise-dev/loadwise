package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A handler can hand its click over to a control the element holds, one the markup often does not show.

var nativeControlTest = regexp.MustCompile(`^\s*([\w$]+)(\??\.target)?\??\.(?:tagName|nodeName)\s*===?\s*['"](INPUT|BUTTON|A)['"]\s*(?:&&[^|]*)?$`)

// The address of the clicked link, which only a link that has one gives.
var readsAddress = regexp.MustCompile(`\.href\b|\.getAttribute\(\s*['"]href['"]\s*\)`)

// One call, or one block that ends the handler.
var wholeAction = regexp.MustCompile(`^\s*(?:\{[^{}]*\}|(?:this\.)?[\w$.?]+\([^;{}]*\))\s*;?\s*$`)

// `onClick={isTask ? handler : undefined}` gives the element the handler or none at all.
var switchedHandler = regexp.MustCompile(`(?s)^!?[\w$.]+\s*\?\s*((?:\([^()]*\)|[\w$]+)\s*=>.*?)\s*:\s*undefined$`)

func writtenHandlerStatements(handler string) []string {
	if switched := switchedHandler.FindStringSubmatch(strings.TrimSpace(handler)); switched != nil {
		handler = switched[1]
	}
	return ownCall(handler)
}

// actsOnlyOnNativeControl accepts a handler that does everything behind `if (target.tagName === "INPUT")`. Enter or
// Space on that control clicks it, and the click arrives here.
func actsOnlyOnNativeControl(element *template.MarkupElement, statements []string, context *RuleContext) bool {
	statement := guardedStatement(statements)
	if statement == "" {
		return false
	}
	condition, action, found := bracketed(statement[strings.Index(statement+"(", "("):], '(', ')')
	if !found || !wholeAction.MatchString(action) || strings.Contains(action, "return") {
		return false
	}
	tested := nativeControlTest.FindStringSubmatch(condition)
	if tested == nil || tested[2] == "" && !namesTarget(tested[1], statements) {
		return false
	}
	return keyboardSendsClick(element, strings.ToLower(tested[3]), readsAddress.MatchString(statement), context)
}

// namesTarget: `document.activeElement` or an element kept elsewhere is not what was clicked.
func namesTarget(name string, statements []string) bool {
	alias := regexp.MustCompile(`^(?:const|let)\s+` + regexp.QuoteMeta(name) + `\s*=\s*[\w$]+\.target\b`)
	return slices.ContainsFunc(statements, alias.MatchString)
}

// keyboardSendsClick: Enter does not click a text field or a link without an address. Controls the element shows
// settle it. For content from elsewhere, a button needs no more proof, a link needs a handler that reads its address,
// and an input needs a file that writes no other kind.
func keyboardSendsClick(element *template.MarkupElement, tag string, addressRead bool, context *RuleContext) bool {
	controls := elementsNamed(element.Children, tag)
	if holdsControl(element, nil, tag, isHiddenPart) {
		return false
	}
	if len(controls) == 0 && tag == "input" {
		controls = inputsOf(context.Document)
	}
	if len(controls) == 0 {
		return tag == "button" || tag == "a" && addressRead
	}
	return !slices.ContainsFunc(controls, func(control *template.MarkupElement) bool {
		return template.HasAttribute(control, "tabindex") && !mayBeTabStop(control) || !clickedByKeys(control)
	})
}

// isHiddenPart: a label passes a pointer on to an input the page hides, and the keyboard never reaches that input.
func isHiddenPart(part *template.MarkupElement, _ []*template.MarkupElement) bool {
	return template.IsPossiblyHidden(part) || template.HasAttribute(part, "inert") || hiddenByStyle(part) || hiddenAtEveryWidth(part)
}

func isOutOfReach(part *template.MarkupElement, path []*template.MarkupElement) bool {
	return !availableControl(part, path) || hiddenAtEveryWidth(part) || part.TagName == "button" && !canDelegateActivation(part, path)
}

// holdsControl looks for a control of this tag that is ruled out itself or stands in a part that is.
func holdsControl(parent *template.MarkupElement, path []*template.MarkupElement, tag string, isRuledOut func(part *template.MarkupElement, path []*template.MarkupElement) bool) bool {
	inside := append(path[:len(path):len(path)], parent)
	return slices.ContainsFunc(parent.Children, func(part *template.MarkupElement) bool {
		if isRuledOut(part, inside) {
			return len(elementsNamed([]*template.MarkupElement{part}, tag)) > 0
		}
		return holdsControl(part, inside, tag, isRuledOut)
	})
}

var shownFromWidth = regexp.MustCompile(`^(?:sm|md|lg|xl|2xl):(?:block|flex|grid|inline|inline-block|inline-flex|table|table-cell|contents|visible)$`)

// hiddenAtEveryWidth leaves out `hidden md:flex`, which only small screens hide.
func hiddenAtEveryWidth(element *template.MarkupElement) bool {
	if !hiddenByClass(element) {
		return false
	}
	for class := range layerClasses(element) {
		if shownFromWidth.MatchString(class) {
			return false
		}
	}
	return true
}

type inputsKey struct{}

// inputsOf lists the inputs of the file once, however many rows ask.
func inputsOf(document *template.MarkupDocument) []*template.MarkupElement {
	return document.Memo(inputsKey{}, func() any { return elementsNamed(document.Roots, "input") }).([]*template.MarkupElement)
}

func elementsNamed(elements []*template.MarkupElement, tag string) []*template.MarkupElement {
	return slices.DeleteFunc(slices.Clone(template.WalkElements(elements)), func(element *template.MarkupElement) bool {
		return element.TagName != tag
	})
}

var clickedInputTypes = []string{"checkbox", "radio", "button", "submit", "reset", "image", "file"}

func clickedByKeys(control *template.MarkupElement) bool {
	switch control.TagName {
	case "a":
		return template.HasAttribute(control, "href")
	case "input":
		kind, _ := template.StaticAttributeText(control, "type")
		return slices.Contains(clickedInputTypes, strings.ToLower(kind))
	}
	return true
}

var foundControl = regexp.MustCompile(`^(?:const|let)\s+([\w$]+)\s*=\s*[\w$]+\.currentTarget\.querySelector<HTMLButtonElement>\(\s*(?:'[^']*'|"[^"]*")\s*\)$`)

// clicksFoundControl accepts a handler that, apart from guards, only looks up a button inside the element and clicks
// it. The type the lookup is written with says what it finds. The buttons the element shows must all be in reach, as
// the selector is not matched to one of them.
func clicksFoundControl(element *template.MarkupElement, statements []string, context *RuleContext) bool {
	statements = slices.DeleteFunc(slices.Clone(statements), func(statement string) bool {
		return statement == "}" || earlyReturn.MatchString(statement) && bracketsBalance(statement)
	})
	if len(statements) != 2 {
		return false
	}
	found := foundControl.FindStringSubmatch(strings.TrimSuffix(statements[0], ";"))
	if found == nil {
		return false
	}
	if holdsControl(element, context.Ancestors, "button", isOutOfReach) {
		return false
	}
	name := regexp.QuoteMeta(found[1])
	return template.DynamicPattern(`^(?:if\s*\(\s*` + name + `\b[^;{}|]*\)\s*)?` + name + `\??\.click\(\s*\);?$`).MatchString(statements[1])
}

var itemCall = regexp.MustCompile(`^([\w$]+)\(\s*([\w$]+(?:\.[\w$]+)*)\s*\)$`)
var selectionModel = regexp.MustCompile(`(?i)select|check`)
var togglingName = regexp.MustCompile(`(?i)toggle`)
var boundValue = regexp.MustCompile(`\s(?::|v-bind:)value\s*=\s*"\s*([\w$.]+)\s*"`)
var checkedModel = regexp.MustCompile(`\sv-model\s*=\s*"\s*([\w$.]+)\s*"`)

// repeatsListCheckbox accepts `toggleSelect(file.name)` around a Vue checkbox that adds `file.name` to the selection.
// `selectItem(item.id)` may open one item beside a list of checked ones, so the call must toggle, and both must speak
// of selecting or both of checking.
func repeatsListCheckbox(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	call := itemCall.FindStringSubmatch(handler)
	if call == nil || !selectsRow(handler) || !togglingName.MatchString(call[1]) {
		return false
	}
	kept := strings.ToLower(selectionModel.FindString(call[1]))
	return rendersInside(element, context.Ancestors, document, func(control *template.MarkupElement, path []*template.MarkupElement) bool {
		if control.TagName != "input" || !template.IsStaticValue(control, "type", "checkbox") || !canDelegateActivation(control, path) {
			return false
		}
		// Read as written: the parser names `v-model` and `:value` by what they bind.
		tag := ownTag(control, document)
		value, model := boundValue.FindStringSubmatch(tag), checkedModel.FindStringSubmatch(tag)
		return value != nil && value[1] == call[2] && model != nil &&
			kept != "" && strings.ToLower(selectionModel.FindString(model[1])) == kept
	})
}
