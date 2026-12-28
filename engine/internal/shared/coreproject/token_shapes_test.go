package coreproject

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// repeated builds a token body at run time, so that no key-shaped literal is written here.
func repeated(alphabet string, length int) string {
	return strings.Repeat(alphabet, length/len(alphabet)+1)[:length]
}

func TestValuesWithTheWrongLengthOrCharactersAreNotProviderTokens(t *testing.T) {
	body := func(length int) string { return repeated("q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIyN0", length) }
	base32 := func(length int) string { return repeated("Q7ZR3KVX2MBW5LDT", length) }
	for index, lookalike := range []string{
		"sk-" + "proj-" + body(20),
		"sk-" + "proj-" + body(30) + " " + body(30),
		"sk-" + "ant-api03-" + body(20),
		"sk-" + "ant-sid01-" + body(93),
		"AS" + "IA" + base32(12),
		"AS" + "IA" + "abcdefghijklmnop",
		"gh" + "p_" + body(30),
		"sk_" + "live_" + body(16),
		"rk_" + "live_" + body(16),
		"sk-" + body(48),
		"sk-" + body(19) + "T3Blbk" + "FJ" + body(20),
		"task-" + body(20) + "T3Blbk" + "FJ" + body(20),
	} {
		if HasProviderCredential(lookalike, nil, false) {
			t.Errorf("lookalike %d is taken for a provider token", index)
		}
	}
}

func TestOnlyAWholeProviderTokenYieldsAVisibleMarker(t *testing.T) {
	body := func(length int) string { return repeated("q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIyN0", length) }
	for _, test := range []struct{ value, marker string }{
		{"gh" + "p_" + body(36), "gh" + "p_"},
		{"sk-" + "proj-" + body(64), "sk-" + "proj-"},
		{"gh" + "p_hunter2", ""},
		{"AK" + "IAplainpassword", ""},
		{"hunter2hunter2", ""},
	} {
		got := ""
		if marker := ProviderTypeMarker(test.value); marker != nil {
			got = *marker
		}
		if got != test.marker {
			t.Errorf("marker of a %d byte value = %q, want %q", len(test.value), got, test.marker)
		}
	}
}

func TestLongRunsOfNameCharactersAreReadSoon(t *testing.T) {
	jsretest.FinishesSoon(t, func() {
		if BindingNameBefore(jsretest.Hostile("a")) != nil || IsPlaceholderBindingName(jsretest.Hostile("A")) {
			t.Error("a long run of name characters is a binding or a placeholder")
		}
	})
}
