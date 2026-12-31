package coreautofocus

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestParameterPropExactDollarNames(t *testing.T) {
	for _, name := range []string{"$onSelect", "onSelect$", "onSelect"} {
		if !isParameterProp(name, "function Row({"+name+"}) {}") ||
			!isParameterProp(name, "const { "+name+" } = props;") ||
			!isParameterProp(name, "props."+name+"()") ||
			isParameterProp(name, "props."+name+"$()") ||
			isParameterProp(name, "({ $"+name+" })") {
			t.Errorf("wrong prop match for %q", name)
		}
	}
}

func TestClosingTagEndNeedsDelimiter(t *testing.T) {
	const complete = "<div><div></div></div>"
	if closingTagEnd(complete+"more", "div") != len(complete) || closingTagEnd("<div>text</div", "div") != 0 {
		t.Error("expected only the complete outer closing tag")
	}
}

func TestFocusTargetRequiresTextInput(t *testing.T) {
	wrapper := element("div")
	for kind, want := range map[string]bool{"hidden": false, "checkbox": false, "text": true, "email": true} {
		wrapper.Children = []*template.MarkupElement{element("input", staticAttribute("type", kind))}
		if got := nestedFocusTarget(wrapper, nil) != nil; got != want {
			t.Errorf("focus target %s = %v, want %v", kind, got, want)
		}
	}
}

func TestMixedCaseTemplateSuffixes(t *testing.T) {
	if !isScriptFile("Row.TsX") || !hasFileSuffix("Row.VUE", ".vue") || !hasFileSuffix("Row.SveLte", ".svelte") ||
		isScriptFile("Row.ts.map") || hasFileSuffix("ts", ".ts") {
		t.Error("mixed-case suffix matching lost a file boundary")
	}
}

func TestOverlayAndStoppedClicksStayInTheirBranch(t *testing.T) {
	wrapper := element("div", &template.MarkupAttribute{Name: "onclick", HandlerText: "choose()"})
	menu := element("slot", &template.MarkupAttribute{Name: "onclick", NonActivating: true})
	nested := element("span", &template.MarkupAttribute{Name: "onclick", NonActivating: true})
	inside := element("button")
	matching := element("button", &template.MarkupAttribute{Name: "onclick", HandlerText: "choose()"})
	outside := element("button")
	nested.Children = []*template.MarkupElement{inside, matching}
	menu.Children = []*template.MarkupElement{nested}
	wrapper.Children = []*template.MarkupElement{menu, outside}
	if !opensOverlay(inside, wrapper) || opensOverlay(outside, wrapper) || opensOverlay(menu, wrapper) {
		t.Error("overlay must be a strict ancestor of the button")
	}
	stopped := keptFromElement(wrapper, &template.MarkupDocument{})
	if !stopped[inside] || stopped[matching] || stopped[outside] || stopped[menu] {
		t.Error("incorrect propagation across nested wrappers")
	}
}
