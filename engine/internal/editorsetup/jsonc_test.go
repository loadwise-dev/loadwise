package editorsetup

import (
	"reflect"
	"strings"
	"testing"
)

func TestJsoncRejectsMalformedScalarsBeforeEditing(t *testing.T) {
	for _, source := range []string{
		`{"count":01}`,
		`{"count":1.}`,
		"{\"label\":\"raw\ttab\"}",
		"{\"raw\tkey\":true}",
	} {
		if parseJsonc(source) != nil {
			t.Errorf("accepted invalid JSONC %q", source)
		}
	}
	if parseJsonc(`{"escaped\tkey":"a\tb", "count":-1.2e+3,}`) == nil {
		t.Error("rejected valid escapes and exponent")
	}
}

func TestJsoncDepthCountsObjectPropertiesAndArrayItemsTogether(t *testing.T) {
	for _, nesting := range []struct{ opening, closing string }{
		{`{"item":`, "}"},
		{"[", "]"},
		{`{"items":[`, "]}"},
	} {
		levels := maximumJsoncDepth / len(nesting.closing)
		atLimit := strings.Repeat(nesting.opening, levels) + "true" + strings.Repeat(nesting.closing, levels)
		if parseJsonc(atLimit) == nil {
			t.Errorf("rejected %q nesting at depth limit", nesting.opening)
		}
		if parseJsonc("["+atLimit+"]") != nil {
			t.Errorf("accepted %q nesting past depth limit", nesting.opening)
		}
	}
}

func TestJsoncKeepsOffsetsAfterAByteOrderMarkAndRefusesOtherWhitespace(t *testing.T) {
	contents := "\uFEFF/* note */\r\n{ \"tasks\": [\"\u00A0\",], }"
	parsed := parseJsonc(contents)
	if parsed == nil {
		t.Fatal("a leading byte order mark, comments and trailing commas are accepted")
	}
	want := map[string]any{"tasks": []any{"\u00A0"}}
	if got := normalizeValue(parsed.value); !reflect.DeepEqual(got, want) {
		t.Errorf("value %#v", got)
	}
	if opening := strings.Index(contents, "{"); parsed.start != opening {
		t.Errorf("start %d, want %d", parsed.start, opening)
	}
	for _, invalid := range []string{"\u00a0", "\uFEFF", "\v", "\f", "\u2028"} {
		if parseJsonc("{"+invalid+"\"tasks\": []}") != nil {
			t.Errorf("%q is not JSONC whitespace", invalid)
		}
	}
}
