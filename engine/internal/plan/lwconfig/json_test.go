package lwconfig

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// TestJSONErrorsMatchV8 compares parseJSON with the JSON.parse messages Node recorded in testdata/json-errors.json.
func TestJSONErrorsMatchV8(t *testing.T) {
	for _, item := range readTestJSON(t, "json-errors.json").([]any) {
		entry := item.(*rule.Object)
		text := get(entry, "text").(string)
		want, _ := get(entry, "message").(string)
		_, err := parseJSON(text)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("JSON.parse(%q):\nnode %q\ngo   %q", text, want, got)
		}
	}
}

func TestParseJSONKeepsJavaScriptKeyOrder(t *testing.T) {
	value, err := parseJSON(`{"b":1,"2":2,"a":{"10":0,"1":1},"1":3}`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := jskit.JSONStringify(ordered(value)), `{"1":3,"2":2,"b":1,"a":{"1":1,"10":0}}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// Millions of nested brackets once overflowed the stack and ended the process.
func TestDeeplyNestedJSONIsAnError(t *testing.T) {
	for _, opener := range []string{"[", `{"a":`} {
		if _, err := parseJSON(strings.Repeat(opener, 3_000_000)); err == nil {
			t.Errorf("%q: accepted", opener)
		}
	}
}
