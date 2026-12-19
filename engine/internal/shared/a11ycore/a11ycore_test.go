package a11ycore

import (
	"reflect"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

func TestCSSPropertyName(t *testing.T) {
	cases := map[string]string{
		"backgroundColor": "background-color",
		"--gapSize":       "--gapSize",
		"display":         "display",
		"WebkitMask":      "-webkit-mask",
		"é":               "é",
	}
	for input, want := range cases {
		if got := cssPropertyName(input); got != want {
			t.Errorf("cssPropertyName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestHTMLAttributeName(t *testing.T) {
	cases := map[string]string{
		"htmlFor":        "for",
		"className":      "class",
		"onClick":        "onclick",
		"onClickCapture": "onclick",
		"onKeyDown":      "onkeydown",
		"onKeyUpCapture": "onkeyup",
		"onFocusCapture": "onfocuscapture",
		"tabIndex":       "tabindex",
		"aria-label":     "aria-label",
	}
	for input, want := range cases {
		if got := htmlAttributeName(input); got != want {
			t.Errorf("htmlAttributeName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCookedWidth(t *testing.T) {
	cases := []struct {
		spelling string
		next     string
		want     int
	}{
		{"\\\n", "", 0},
		{"\\\r\n", "", 0},
		{"\r\n", "", 1},
		{"\r", "", 1},
		{"\\n", "", 1},
		{"\\x41", "", 1},
		{"\\xe9", "", 2},
		{"\\u0041", "", 1},
		{"\\u00e9", "", 2},
		{"\\u20ac", "", 3},
		{"\\u{1F600}", "", 4},
		{"\\u{41}", "", 1},
		{"\\101", "", 1},
		{"\\0", "", 1},
		{"\\377", "", 2},
		{"\\é", "", 2},
		{"\\uD83D", "\\uDE00", 4},
	}
	for _, testCase := range cases {
		if got := cookedWidth(testCase.spelling, testCase.next); got != testCase.want {
			t.Errorf("cookedWidth(%q, %q) = %d, want %d", testCase.spelling, testCase.next, got, testCase.want)
		}
	}
}

func TestValidateAccessibilityPolicy(t *testing.T) {
	validate := func(value any) []string {
		problems := []string{}
		ValidateAccessibilityPolicy(value, &problems)
		return problems
	}
	if got := validate("nope"); !reflect.DeepEqual(got, []string{"accessibility must be an object."}) {
		t.Errorf("non-object: %v", got)
	}
	if got := validate(map[string]any{"components": map[string]any{"Button": "button", "UI.Image": "img"}}); len(got) != 0 {
		t.Errorf("valid policy: %v", got)
	}
	components := rule.NewObject().Set("button", "button").Set("Image", "IMG").Set("Card", 7)
	policy := rule.NewObject().Set("extra", true).Set("components", components)
	want := []string{
		`unknown key "extra" in accessibility.`,
		`accessibility.components key "button" must be a JSX component name such as Button or UI.Button.`,
		`accessibility.components.Image must be a lower-case HTML element name such as "button".`,
		`accessibility.components.Card must be a lower-case HTML element name such as "button".`,
	}
	if got := validate(policy); !reflect.DeepEqual(got, want) {
		t.Errorf("invalid policy: %v, want %v", got, want)
	}
	notRecord := map[string]any{"components": []any{"Button"}}
	wantArray := []string{"accessibility.components must be an object mapping component names to HTML element names."}
	if got := validate(notRecord); !reflect.DeepEqual(got, wantArray) {
		t.Errorf("array components: %v", got)
	}
}
