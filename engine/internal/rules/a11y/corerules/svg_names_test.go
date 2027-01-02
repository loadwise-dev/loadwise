package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func reportsOf(document *template.MarkupDocument, ruleID string) (count int) {
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() == ruleID {
			count++
		}
	}
	return count
}

func jsxComponentPage(markup string) *template.MarkupDocument {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/icon.tsx", Path: "/r/icon.tsx"},
		"export const Icon = ({ children }) => "+markup+";", core.ScriptKindTSX)
	return a11ycore.JSXDocument(file, "icon.tsx")
}

func TestAnSvgWrapperMayGetItsTitleFromTheCaller(t *testing.T) {
	const ruleID = "a11y-svg-image-missing-name"
	for _, example := range []struct {
		name     string
		document *template.MarkupDocument
		want     int
	}{
		{"children", jsxComponentPage(`<svg role="img" viewBox="0 0 8 8">{children}</svg>`), 0},
		{"props.children", jsxComponentPage(`<svg role="img"><path d="M0" />{props.children}</svg>`), 0},
		{"Vue slot", template.TemplateDocument("Icon.vue", `<template><svg role="img"><slot /></svg></template>`, template.DialectVue, nil), 0},
		{"Svelte snippet", template.TemplateDocument("Icon.svelte", `<svg role="img">{@render children()}</svg>`, template.DialectSvelte, nil), 0},
		{"named Svelte snippet", template.TemplateDocument("Icon.svelte", `<svg role="img">{@render title()}</svg>`, template.DialectSvelte, nil), 0},
		{"Angular content", template.TemplateDocument("icon.component.html", `<svg role="img"><ng-content></ng-content></svg>`, template.DialectAngular, nil), 0},
		{"drawn here", jsxComponentPage(`<svg role="img"><path d="M0" /></svg>`), 1},
		{"other content", jsxComponentPage(`<svg role="img">{paths}</svg>`), 1},
		{"children of a later icon", jsxComponentPage(`<p><svg role="img" /><svg aria-hidden="true">{children}</svg></p>`), 1},
		{"self-closing siblings", jsxComponentPage(`<p><svg role="img" /><svg role="img" /></p>`), 2},
		{"paired siblings", jsxComponentPage(`<p><svg role="img"></svg><svg role="img">{children}</svg></p>`), 1},
		{"nested caller content", jsxComponentPage(`<svg role="img"><svg role="img">{children}</svg></svg>`), 1},
		{"children after a self-closing icon", jsxComponentPage(`<p><svg role="img" />{children}</p>`), 1},
		{"mixed siblings", jsxComponentPage(`<p><svg role="img"></svg><svg role="img" /><svg role="img" /><svg role="img">{children}</svg></p>`), 3},
		{"unicode prefix", jsxComponentPage(`<p>🗺️<svg role="img" /><svg role="img">{props.children}</svg></p>`), 1},
		{"similar identifier", jsxComponentPage(`<svg role="img">{childrenCount}</svg>`), 1},
	} {
		if got := reportsOf(example.document, ruleID); got != example.want {
			t.Errorf("%s: %d findings, want %d", example.name, got, example.want)
		}
	}
}

func TestAnIconInANamedControlIsContext(t *testing.T) {
	const icon = `<svg role="img"><path d="M0" /></svg>`
	for name, example := range map[string]struct {
		markup     string
		contextual bool
	}{
		"button with text":           {`<button type="button">` + icon + ` Save</button>`, true},
		"button with a label":        {`<button type="button" aria-label="Save">` + icon + `</button>`, true},
		"link with text":             {`<a href="/orders"><span>` + icon + `</span><span>Orders</span></a>`, true},
		"link with a value":          {`<a href="/orders">` + icon + `{order.name}</a>`, true},
		"menu item":                  {`<div role="menuitem" tabIndex={0}>` + icon + `Copy</div>`, true},
		"button with the icon alone": {`<button type="button">` + icon + `</button>`, false},
		"button with an empty label": {`<button type="button" aria-label="">` + icon + `</button>`, false},
		"link in a menu item":        {`<div role="menuitem">Copy<a href="/copy">` + icon + `</a></div>`, false},
		"label that may be missing":  {`<button type="button" aria-label={open ? "Close" : undefined}>` + icon + `</button>`, false},
		"value inside the icon":      {`<a href="/orders"><svg role="img">{paths}</svg></a>`, false},
		"hidden text":                {`<button type="button">` + icon + `<span aria-hidden="true">Save</span></button>`, false},
		"nameless control in a link": {`<div role="menuitem">Copy<button type="button">` + icon + `</button></div>`, false},
		"text beside no control":     {`<p>` + icon + ` Saved</p>`, false},
		"anchor without an address":  {`<a>` + icon + ` Saved</a>`, false},
	} {
		var found []*rule.Finding
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, jsxComponentPage(example.markup)) {
			if finding.RuleID() == "a11y-svg-image-missing-name" {
				found = append(found, finding)
			}
		}
		if len(found) != 1 || (found[0].String("contextualReason") != "") != example.contextual {
			t.Errorf("%s: %v, want one finding, contextual %v", name, found, example.contextual)
		}
	}
}

func TestIconDefinitionsGiveAButtonNoName(t *testing.T) {
	const ruleID = "a11y-button-missing-name"
	for icon, want := range map[string]int{
		`<svg><path d="M0" /></svg>`:               1,
		`<svg><g id="a"><path d="M0" /></g></svg>`: 1,
		`<svg><mask><path d="M0" /></mask></svg>`:  1,
		`<svg><g clipPath="url(#a)"><path d="M0" /></g><defs><clipPath id="a"><rect width="8" /></clipPath></defs></svg>`:                      1,
		`<svg><defs><linearGradient id="g"><stop offset="0" /><stop offset="1" /></linearGradient></defs><path d="M0" fill="url(#g)" /></svg>`: 1,
		`<svg><mask id="m"><circle r="4" /></mask><path d="M0" mask="url(#m)" /></svg>`:                                                        1,
		`<svg><title>Close</title><defs><clipPath id="a"><rect width="8" /></clipPath></defs><path d="M0" /></svg>`:                            0,
		`<svg><defs><clipPath id="a"><rect width="8" /></clipPath></defs><text>Close</text></svg>`:                                             0,
		`<svg><LinearGradient><stop offset="0" /></LinearGradient><path d="M0" /></svg>`:                                                       0,
		`<svg><defs>{shapes}</defs><path d="M0" /></svg>`:                                                                                      0,
	} {
		if got := reportsOf(jsxComponentPage(`<button type="button" onClick={close}>`+icon+`</button>`), ruleID); got != want {
			t.Errorf("%s: %d findings, want %d", icon, got, want)
		}
	}
}

func TestSectionHeaderAndFooterAreRoles(t *testing.T) {
	for role, want := range map[string]int{"sectionheader": 0, "sectionfooter": 0, "sectionheading": 1} {
		if got := reportsOf(jsxComponentPage(`<div role="`+role+`">Orders</div>`), "a11y-invalid-aria"); got != want {
			t.Errorf("%s: %d findings, want %d", role, got, want)
		}
	}
}
