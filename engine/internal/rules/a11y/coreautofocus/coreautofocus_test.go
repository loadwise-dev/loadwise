package coreautofocus

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func staticAttribute(name string, text string) *template.MarkupAttribute {
	return &template.MarkupAttribute{Name: name, Value: template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: text}}
}

func element(tagName string, attributes ...*template.MarkupAttribute) *template.MarkupElement {
	return &template.MarkupElement{TagName: tagName, IsIntrinsic: true, Attributes: attributes, Line: 1, Column: 1}
}

func TestIdRefTokensKeepsFirstOccurrenceOrder(t *testing.T) {
	got := idRefTokens(" b\ta  c\nb ")
	if !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Fatalf("got %q", got)
	}
}

func TestHasNonnegativeTabindex(t *testing.T) {
	for text, want := range map[string]bool{"0": true, " +3 ": true, "-0": true, "-1": false, "1.5": false, "": false} {
		if hasNonnegativeTabindex(text) != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}

func TestSuppressedByLintDirective(t *testing.T) {
	source := &template.MarkupDocument{Text: "// eslint-disable-next-line jsx-a11y/click-events-have-key-events\n<div onClick/>\n<div onClick/>"}
	if !suppressedByLintDirective(source, 2) {
		t.Error("directive above line 2 should suppress it")
	}
	if suppressedByLintDirective(source, 3) {
		t.Error("the next-line directive must not reach line 3")
	}
	ranged := &template.MarkupDocument{Text: "/* eslint-disable no-static-element-interactions */\n<a/>\n/* eslint-enable no-static-element-interactions */\n<div onClick/>"}
	if !suppressedByLintDirective(ranged, 2) || suppressedByLintDirective(ranged, 4) {
		t.Error("an enable directive must close the disabled range")
	}
}

func TestStyleMayHide(t *testing.T) {
	for style, want := range map[string]bool{
		"display:none":                  true,
		"color:red; visibility: hidden": true,
		"visibility: visible":           false,
		"color:red":                     false,
		"width:1px /* x */":             true,
	} {
		if got := styleMayHide(element("div", staticAttribute("style", style))); got != want {
			t.Errorf("%q: got %v want %v", style, got, want)
		}
	}
}

func TestHeadingLevel(t *testing.T) {
	if level := headingLevelOf(element("h3")); !level.present || level.value != 3 {
		t.Errorf("h3: %+v", level)
	}
	if level := headingLevelOf(element("div", staticAttribute("role", "heading"))); level.value != defaultHeadingLevel {
		t.Errorf("role heading without level: %+v", level)
	}
	if level := headingLevelOf(element("h2", staticAttribute("role", "button"))); level.present {
		t.Errorf("a native heading with another role is not a heading: %+v", level)
	}
	if level := headingLevelOf(element("div", staticAttribute("role", "heading"), staticAttribute("aria-level", "9"))); !level.unknown {
		t.Errorf("bad aria-level is unknown: %+v", level)
	}
}

func TestSkippedHeadingFindings(t *testing.T) {
	document := &template.MarkupDocument{File: "a.html"}
	root := element("main")
	root.Children = []*template.MarkupElement{element("h1"), element("h3")}
	findings := SkippedHeadingFindings(document, root)
	if len(findings) != 1 || findings[0].RuleID() != "a11y-heading-level-skipped" {
		t.Fatalf("got %d findings", len(findings))
	}
}

func TestInSvgScopeCachesTheScan(t *testing.T) {
	svg, group := element("svg"), element("g")
	foreign := element("foreignObject")
	cache := map[*template.MarkupElement]bool{}
	if !inSvgScope([]*template.MarkupElement{svg, group}, cache) || !cache[group] {
		t.Error("g inside svg is in the SVG scope")
	}
	if inSvgScope([]*template.MarkupElement{svg, foreign, element("a")}, map[*template.MarkupElement]bool{}) {
		t.Error("foreignObject returns to HTML")
	}
}
