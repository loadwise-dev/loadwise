package model

import (
	"encoding/json"
	"testing"
)

func TestFixShapesMarshalWithTheTypeScriptKeys(t *testing.T) {
	text := "x"
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"edit", TextEdit{Start: 1, End: 2, Text: "a"}, `{"start":1,"end":2,"text":"a"}`},
		{"target", FileTarget{File: "f", Edits: []TextEdit{{Start: 0, End: 0, Text: "b"}}, Text: &text}, `{"file":"f","edits":[{"start":0,"end":0,"text":"b"}],"text":"x"}`},
		{"fix", FindingFix{Changes: []FixChange{{File: "f", Line: 3, Before: "a", After: "b"}}, SourceSnapshot: &FixSourceSnapshot{Files: []string{"f"}, Hash: "h", Membership: &FixSourceMembership{Root: "r", Hash: "m"}}, RequiresReview: true, Safety: FixSafetyUnsafe},
			`{"changes":[{"file":"f","line":3,"before":"a","after":"b"}],"sourceSnapshot":{"files":["f"],"hash":"h","membership":{"root":"r","hash":"m"}},"requiresReview":true,"safety":"unsafe"}`},
	}
	for _, testCase := range cases {
		encoded, err := json.Marshal(testCase.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(encoded) != testCase.want {
			t.Errorf("%s: got %s, want %s", testCase.name, encoded, testCase.want)
		}
	}
}
