package corerules

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestNodeDirnameKeepsRoots(t *testing.T) {
	cases := map[string]string{
		"/a/b/package.json": "/a/b",
		"/a":                "/",
		"/":                 "/",
		"C:/a":              "C:/",
		"C:/":               "C:/",
		"C:/a/b/":           "C:/a",
		"a":                 ".",
		"a/b":               "a",
	}
	for input, expected := range cases {
		if actual := nodeDirname(input); actual != expected {
			t.Errorf("nodeDirname(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestModuleStem(t *testing.T) {
	cases := map[string]string{
		"./Button.js":        "button",
		"../components/Card": "card",
		"..\\ui\\Modal.tsx":  "modal",
		"./index.mjs":        "index",
		"./dir/":             "dir",
		"./Name.d.ts":        "name.d",
	}
	for input, expected := range cases {
		if actual := moduleStem(input); actual != expected {
			t.Errorf("moduleStem(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestHasNonblankNameDecodesWhitespaceReferences(t *testing.T) {
	cases := map[string]bool{
		"":                  false,
		"   ":               false,
		"&nbsp;":            false,
		"&nbsp":             false,
		"&#32;&#x20;":       false,
		"&#160;":            false,
		"&#xA0":             false,
		"&amp;":             true,
		"&#65;":             true,
		"&#99999999999999;": true,
		"&#xD800;":          true,
		"Prices":            true,
		"&NewLine;&Tab;":    false,
	}
	for input, expected := range cases {
		if actual := hasNonblankName(input); actual != expected {
			t.Errorf("hasNonblankName(%q) = %v, want %v", input, actual, expected)
		}
	}
}

func TestNormalizedLinkTextDropsTrailingPunctuation(t *testing.T) {
	cases := map[string]string{
		"  Click   HERE!! ": "click here",
		"Read more →":       "read more",
		"Read\nmore...":     "read more",
		"More »":            "more",
		"link -":            "link",
		"Learn more ✓":      "learn more ✓",
		"Go 😀":              "go 😀",
		"...":               "",
	}
	for input, expected := range cases {
		if actual := normalizedLinkText(input); actual != expected {
			t.Errorf("normalizedLinkText(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestZoomRestriction(t *testing.T) {
	cases := []struct {
		content    string
		restricted bool
		expected   string
	}{
		{"width=device-width, user-scalable=no", true, "user-scalable=no"},
		{"width=device-width; USER-SCALABLE = 0", true, "user-scalable=0"},
		{"user-scalable=yes", false, ""},
		{"maximum-scale=1", true, "maximum-scale=1"},
		{"maximum-scale=1.5abc", true, "maximum-scale=1.5abc"},
		{"maximum-scale=2", false, ""},
		{"maximum-scale=abc", false, ""},
		{"maximum-scale=", false, ""},
		{"maximum-scale", false, ""},
		{"initial-scale=1,maximum-scale=1,user-scalable=false", true, "user-scalable=false"},
	}
	for _, testCase := range cases {
		restriction, restricted := zoomRestriction(viewportDirectives(testCase.content))
		if restricted != testCase.restricted || restriction != testCase.expected {
			t.Errorf("zoomRestriction(%q) = %q, %v; want %q, %v", testCase.content, restriction, restricted, testCase.expected, testCase.restricted)
		}
	}
}

func TestViewportDirectivesKeepsValueEquals(t *testing.T) {
	directives := viewportDirectives("a=b=c, d")
	if directives["a"] != "b=c" {
		t.Errorf("a = %q, want b=c", directives["a"])
	}
	if _, present := directives["d"]; present {
		t.Error("a part without = must not become a directive")
	}
}

func TestSplitLinesStripsOnlyCarriageReturnsBeforeNewlines(t *testing.T) {
	lines := jskit.SplitLines("a\r\nb\nc\r")
	expected := []string{"a", "b", "c\r"}
	if len(lines) != len(expected) {
		t.Fatalf("lines = %q", lines)
	}
	for index := range expected {
		if lines[index] != expected[index] {
			t.Errorf("lines[%d] = %q, want %q", index, lines[index], expected[index])
		}
	}
}

func TestPathsMatchModule(t *testing.T) {
	sequence := func(patterns ...string) func(yield func(string) bool) {
		return func(yield func(string) bool) {
			for _, pattern := range patterns {
				if !yield(pattern) {
					return
				}
			}
		}
	}
	if !pathsMatchModule(sequence("@app/*", "kbar"), "kbar") {
		t.Error("an exact key names the module")
	}
	if !pathsMatchModule(sequence("kb*"), "kbar") || !pathsMatchModule(sequence("*"), "kbar") || !pathsMatchModule(sequence("*bar"), "kbar") {
		t.Error("a wildcard key that fits names the module")
	}
	if pathsMatchModule(sequence("@app/*", "zod"), "kbar") {
		t.Error("an unrelated key does not")
	}
}

func staticAttribute(name string, text string) *template.MarkupAttribute {
	return &template.MarkupAttribute{Name: name, Value: template.MarkupAttributeValue{Kind: template.MarkupValueStatic, Text: text}}
}

func TestInvalidRoleTokenIsTheFirstTokenOfAnUnknownList(t *testing.T) {
	token, found := invalidRoleToken(staticAttribute("role", "  nav  foo "))
	if !found || token != "nav" {
		t.Errorf("token = %q, %v; want nav, true", token, found)
	}
	if _, found := invalidRoleToken(staticAttribute("role", "nav button")); found {
		t.Error("a list holding a real role is valid")
	}
	if _, found := invalidRoleToken(staticAttribute("role", "   ")); found {
		t.Error("an empty list has no first token")
	}
}

func TestHasPersonalDataNameReadsEitherNameOrId(t *testing.T) {
	element := &template.MarkupElement{TagName: "input", IsIntrinsic: true, Attributes: []*template.MarkupAttribute{
		staticAttribute("name", "field"),
		staticAttribute("id", "given_name"),
	}}
	if !hasPersonalDataName(element) {
		t.Error("given_name must match through the id")
	}
	card := &template.MarkupElement{TagName: "input", IsIntrinsic: true, Attributes: []*template.MarkupAttribute{staticAttribute("name", "cc-number")}}
	if !hasPersonalDataName(card) {
		t.Error("cc- keeps its hyphen")
	}
	suffixed := &template.MarkupElement{TagName: "input", IsIntrinsic: true, Attributes: []*template.MarkupAttribute{
		staticAttribute("id", "emailControl"),
		staticAttribute("formcontrolname", "email"),
	}}
	if !hasPersonalDataName(suffixed) {
		t.Error("emailControl matches through the Angular form binding")
	}
	plain := &template.MarkupElement{TagName: "input", IsIntrinsic: true, Attributes: []*template.MarkupAttribute{staticAttribute("id", "emailControl")}}
	if hasPersonalDataName(plain) {
		t.Error("a suffixed id needs its own independent match")
	}
}

// The markup rules of this unit over five HTML files, compared with the output of
// `node dist/bin/loadwise.js a11y -p <folder> --json --all-findings`, reduced to these rules and formatted as
// `file | ruleId | line | column | message | contextualReason | related[line,column]`, sorted.
func TestMarkupRulesMatchNode(t *testing.T) {
	ownedRules := map[string]bool{}
	for _, ruleID := range []string{
		"a11y-aria-hidden-focus", "a11y-button-missing-type", "a11y-data-table-missing-headers", "a11y-html-invalid-lang",
		"a11y-html-missing-lang", "a11y-iframe-missing-title", "a11y-img-missing-alt", "a11y-input-missing-autocomplete",
		"a11y-invalid-aria", "a11y-link-text-not-descriptive", "a11y-missing-form-label", "a11y-positive-tabindex",
		"a11y-viewport-zoom-disabled",
	} {
		ownedRules[ruleID] = true
	}
	files, err := filepath.Glob(filepath.Join("testdata", "*.html"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	actual := []string{}
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(file)
		document := template.TemplateDocument(name, string(source), template.DialectHTML, nil)
		for _, finding := range CheckMarkupInFileSystem(nil, document) {
			if !ownedRules[finding.RuleID()] {
				continue
			}
			reason, _ := finding.Get("contextualReason")
			if reason == nil {
				reason = ""
			}
			actual = append(actual, fmt.Sprintf("%s | %s | %d | %d | %s | %v | ", name, finding.RuleID(), finding.Line(),
				finding.Column(), finding.String("message"), reason))
		}
	}
	sort.Strings(actual)
	expected, err := os.ReadFile(filepath.Join("testdata", "markup_rules.expected"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(strings.ReplaceAll(string(expected), "\r\n", "\n"))
	if got := strings.TrimSpace(strings.Join(actual, "\n")); got != want {
		t.Errorf("markup rules differ from node.\ngot:\n%s\nwant:\n%s", got, want)
	}
}
