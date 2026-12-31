package jskit

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestJSONParseKeepsJavaScriptKeyOrder(t *testing.T) {
	// Object.keys(JSON.parse(text)) in Node 26.
	cases := map[string][]string{
		`{"b":1,"a":2,"b":3}`:                    {"b", "a"},
		`{"z":0,"10":1,"2":2,"01":3,"-1":4}`:     {"2", "10", "z", "01", "-1"},
		`{"4294967294":1,"4294967295":2,"0":3}`:  {"0", "4294967294", "4294967295"},
		`{"projects":{"web":{},"api":{}},"1":0}`: {"1", "projects"},
	}
	for text, want := range cases {
		parsed, err := JSONParse(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if got := parsed.(*Map[string, any]).Keys(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: keys %v, JavaScript lists %v", text, got, want)
		}
	}
	parsed, _ := JSONParse(`{"b":1,"a":2,"b":3}`)
	if value, _ := parsed.(*Map[string, any]).Get("b"); value != 3.0 {
		t.Errorf("a repeated key keeps %v, JavaScript keeps the last value", value)
	}
}

func TestJSONParseValuesAndErrors(t *testing.T) {
	parsed, err := JSONParse(` [null, true, 1.5, "x", [], {}] `)
	if err != nil {
		t.Fatal(err)
	}
	items := parsed.([]any)
	if len(items) != 6 || items[0] != nil || items[1] != true || items[2] != 1.5 || items[3] != "x" {
		t.Errorf("got %v", items)
	}
	if nested, ok := items[4].([]any); !ok || nested == nil || len(nested) != 0 {
		t.Errorf("an empty array is %#v", items[4])
	}
	if object, ok := items[5].(*Map[string, any]); !ok || object.Len() != 0 {
		t.Errorf("an empty object is %#v", items[5])
	}
	for _, text := range []string{``, `{`, `[1,]`, `{"a":1,}`, `1 2`, `{"a" 1}`, `'a'`, `[1} `} {
		if _, err := JSONParse(text); err == nil {
			t.Errorf("%q parses, JSON.parse throws", text)
		}
	}
}

func TestJSONParseBytesMatchesStringInput(t *testing.T) {
	for _, input := range []string{
		`{"a":1,"2":0,"a":2,"nested":[true,null,1.25]}`,
		`["\ud83d\ude00","\ud800","\udfff","∑"]`,
		`{}` + "\n", `[1,]`, `{} {}`, `{"value":`, "",
	} {
		want, stringErr := JSONParse(input)
		got, bytesErr := JSONParseBytes([]byte(input))
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(bytesErr, stringErr) {
			t.Errorf("%q parsed as %v (%v), want %v (%v)", input, got, bytesErr, want, stringErr)
		}
	}
}

func TestJSONParseRefusesEndlessNesting(t *testing.T) {
	const levels = 5_000_000
	for _, text := range []string{strings.Repeat("[", levels), strings.Repeat(`{"a":`, levels)} {
		if _, err := JSONParse(text); err == nil {
			t.Errorf("%q... parses", text[:5])
		}
	}
	const readable = 9_000
	if _, err := JSONParse(strings.Repeat("[", readable) + strings.Repeat("]", readable)); err != nil {
		t.Error(err)
	}
}

func TestJSONNestedPastTheLimitIsNotCalledInvalid(t *testing.T) {
	nested := func(depth int) string { return strings.Repeat("[", depth) + strings.Repeat("]", depth) }
	if _, err := JSONParse(nested(maxJSONDepth)); err != nil {
		t.Errorf("%d levels: %v", maxJSONDepth, err)
	}
	if _, err := JSONParse(nested(maxJSONDepth + 2)); !errors.Is(err, ErrJSONTooDeep) {
		t.Errorf("past the limit: %v", err)
	}
	if _, err := JSONParse("[["); err == nil || errors.Is(err, ErrJSONTooDeep) {
		t.Errorf("a syntax error: %v", err)
	}
}
