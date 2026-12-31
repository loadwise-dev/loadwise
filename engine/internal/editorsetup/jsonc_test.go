package editorsetup

import (
	"reflect"
	"strings"
	"testing"
)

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
