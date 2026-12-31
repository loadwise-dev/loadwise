package editorserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testdata/typescript-parity.json holds what the TypeScript editor answered for the inputs of its own tests.
type parityData struct {
	Rewrites []struct {
		Lines                           []string
		Row, Character                  int
		Language, Source, Code, Message string
		Dirty                           bool
		Saved                           any
		Want                            *struct{ Code, Before, Inline, Note, Language string }
	}
	Advice []struct {
		Text  string
		Shown string
		Want  struct {
			Reason string
			Steps  []string
		}
	}
	Words []struct {
		Text      string
		Character int
		Want      []int
	}
}

func loadParity(t *testing.T) parityData {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", "typescript-parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var data parityData
	if err := json.Unmarshal(text, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Rewrites) == 0 || len(data.Advice) == 0 || len(data.Words) == 0 {
		t.Fatal("empty parity data")
	}
	return data
}

func TestSourceRewritesMatchTypeScript(t *testing.T) {
	for index, test := range loadParity(t).Rewrites {
		document := newDocument("app.ts", strings.Join(test.Lines, "\n"), test.Language, nil, test.Dirty)
		start := position{test.Row, test.Character}
		facts := findingFacts{source: test.Source, code: test.Code, message: test.Message, saved: test.Saved, at: textRange{start, start}}
		rewrite := sourceRewriteFor
		if test.Code == "deep-control-flow" {
			rewrite = controlFlowRewrite
		}
		made := rewrite(document, facts)
		switch {
		case made == nil || test.Want == nil:
			if (made == nil) != (test.Want == nil) {
				t.Errorf("%d %q: got %+v, want %+v", index, test.Lines, made, test.Want)
			}
		case made.code != test.Want.Code || made.before != test.Want.Before || made.inline != test.Want.Inline ||
			made.note != test.Want.Note || test.Want.Language != "" && made.language != test.Want.Language:
			t.Errorf("%d %q: got %+v, want %+v", index, test.Lines, *made, *test.Want)
		}
	}
}

func TestAdviceSentencesMatchTypeScript(t *testing.T) {
	for _, test := range loadParity(t).Advice {
		if got := (recommendation{advice: test.Text}).text(); got != test.Shown {
			t.Errorf("%q: shown %q, want %q", test.Text, got, test.Shown)
		}
		reason, steps := adviceSentences(test.Text)
		if reason != test.Want.Reason || !slices.Equal(steps, test.Want.Steps) {
			t.Errorf("%q: got %q %q, want %q %q", test.Text, reason, steps, test.Want.Reason, test.Want.Steps)
		}
	}
}

func TestWordRangesMatchTypeScript(t *testing.T) {
	for _, test := range loadParity(t).Words {
		document := newDocument("app.ts", test.Text, "", nil, false)
		around, found := wordRangeAt(document, position{0, test.Character})
		var got []int
		if found {
			got = []int{around.Start.Character, around.End.Character}
		}
		if !slices.Equal(got, test.Want) {
			t.Errorf("%q at %d: %v, want %v", test.Text, test.Character, got, test.Want)
		}
	}
}
