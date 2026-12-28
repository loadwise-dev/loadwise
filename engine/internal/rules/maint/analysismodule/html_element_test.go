package analysismodule

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

func TestPlainTagMatchesTheElementPattern(t *testing.T) {
	pieces := []string{"<", "</", "<!--", "-->", "<!doctype", ">", "a", "Script", "x-y:1", " ", "\v", "\n", "/", "=", `"`, "'",
		`="b>c"`, "\u00a0", "\u212a", "\u0130", "\u017f", "é", "\xff"}
	random := rand.New(rand.NewSource(1))
	decidedTags := 0
	for range 200_000 {
		var markup strings.Builder
		markup.WriteString(pieces[random.Intn(2)] + "a")
		for range random.Intn(10) {
			markup.WriteString(pieces[random.Intn(len(pieces))])
		}
		text := markup.String()
		got, decided := plainTag(text, 0)
		if !decided {
			continue
		}
		match := elementPattern.ExecInput(jsre.NewInput(text), 0)
		if match != nil && match.Index != 0 {
			match = nil
		}
		if (got == nil) != (match == nil) {
			t.Fatalf("%q: got %+v, want %+v", text, got, match)
		}
		if got == nil {
			continue
		}
		decidedTags++
		_, closing := match.Group(1)
		name, _ := match.Group(2)
		attributes, _ := match.Group(3)
		if want := (pageElement{closing: closing, name: name, attributes: attributes, end: match.End()}); *got != want {
			t.Fatalf("%q: got %+v, want %+v", text, *got, want)
		}
	}
	if decidedTags < 1000 {
		t.Errorf("only %d tags were compared", decidedTags)
	}
}

func TestPlainRawTextEndMatchesTheEndTagPatterns(t *testing.T) {
	pieces := []string{"</", "<", "script", "SCRIPT", "scr", "\u017fcript", "scrıpt", "scr\u0130pt", "title", " ", "\n", "\v", "\u00a0", ">", "/", "x", "é", "\xff"}
	random := rand.New(rand.NewSource(1))
	decidedEnds := 0
	for range 200_000 {
		var markup strings.Builder
		markup.WriteString([]string{"", "</script"}[random.Intn(2)])
		for range random.Intn(12) {
			markup.WriteString(pieces[random.Intn(len(pieces))])
		}
		text := markup.String()
		got, decided := plainRawTextEnd(text, "script", 0)
		if !decided {
			continue
		}
		want := len(text)
		if match := rawTextEndTags["script"].ExecInput(jsre.NewInput(text), 0); match != nil {
			want = match.End()
			decidedEnds++
		}
		if got != want {
			t.Fatalf("%q: got %d, want %d", text, got, want)
		}
	}
	if decidedEnds < 1000 {
		t.Errorf("only %d end tags were compared", decidedEnds)
	}
}
