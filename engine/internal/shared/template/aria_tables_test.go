package template

import (
	"strings"
	"testing"
)

func TestAriaSuggestions(t *testing.T) {
	for _, example := range []struct {
		misspelling, want string
	}{
		{"aria-label", "aria-label"},
		{"aria-labl", "aria-label"},
		{"aria-labell", "aria-label"},
		{"aria-labelldby", "aria-labelledby"},
		{"aria-label😀", "aria-label"},
		{"aria-labe😀x", ""},
		{"aria-" + strings.Repeat("x", 10000), ""},
	} {
		if got, found := ClosestAttributeName(example.misspelling); found != (example.want != "") || got != example.want {
			t.Errorf("ClosestAttributeName(%q) = %q, %v, want %q", example.misspelling, got, found, example.want)
		}
	}
	if role, found := SuggestedRoleName("buttn"); !found || role != "button" {
		t.Errorf("SuggestedRoleName(buttn) = %q, %v", role, found)
	}
	if role, found := closestName([]string{"tab", "tag"}, "tax", 1); found || role != "" {
		t.Errorf("tied matches should give no suggestion, got %q, %v", role, found)
	}
	if role, found := closestName([]string{"tag", "tab", "tax"}, "tax", 1); !found || role != "tax" {
		t.Errorf("a closer candidate should resolve a tie, got %q, %v", role, found)
	}
}

func BenchmarkAriaSuggestions(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		ClosestAttributeName("aria-labl")
		SuggestedRoleName("buttn")
	}
}
