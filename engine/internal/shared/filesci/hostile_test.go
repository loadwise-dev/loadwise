package filesci

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// The texts below come from a scanned repository. Each one took from 30 seconds to forever before.
const hostileLimit = 5 * time.Second

func withinLimit(t *testing.T, name string, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(hostileLimit):
		t.Fatalf("%s did not finish within %v", name, hostileLimit)
	}
}

func TestManyLiteralBlocksAreReadOnce(t *testing.T) {
	for file, text := range map[string]string{
		"a.hbs": strings.Repeat("{{{{a}}}}{{{{/a}}}}", 10_000) + "{{{value}}}",
		"a.njk": strings.Repeat("{% raw %}{% endraw %}", 60_000) + "{{ value | safe }}",
	} {
		withinLimit(t, file, func() {
			if findings := CheckServerTemplateMarkup("rule", file, text); len(findings) != 1 {
				t.Errorf("%s: %d findings, want the output after the literal blocks", file, len(findings))
			}
		})
	}
}

func TestDynamicBaseWithManyUnresolvedArguments(t *testing.T) {
	alias := strings.Repeat("a", 60)
	withinLimit(t, "the base name", func() {
		stages := CandidateBaseStages(strings.Repeat("$X", 9)+"a!", []string{alias}, jskit.NewMap[string, string](), func(stage string) *string { return &stage })
		if len(stages) != 0 {
			t.Errorf("matched %q", stages)
		}
	})
}

func TestDynamicBaseMatchesLiterally(t *testing.T) {
	defaults := jskit.NewMap[string, string]()
	defaults.Set("KIND", "x+y")
	stages := []string{"app.x+y-1", "appzx+y-1", "app.xxy-1", "app.x+y-", "app.x+y-\u2028", "app.x+y-é"}
	got := CandidateBaseStages("APP.${KIND}-$SUFFIX", stages, defaults, func(stage string) *string { return &stage })
	if want := []string{"app.x+y-1", "app.x+y-é"}; !slices.Equal(got, want) {
		t.Errorf("matched %q, want %q", got, want)
	}
}

// The two hand-written scanners against the patterns of the TypeScript they replace.
func TestLiteralBlockScannersAgreeWithThePatterns(t *testing.T) {
	marker := jsre.MustCompile(`\{\{\{\{(?:\/([^{}\s]+)\}\}\}\}|(?!\/))`, "g")
	end := jsre.MustCompile(`\{%-?\s*endraw\s*-?%\}`, "g")
	pieces := []string{"{", "{{{{", "/", "a", "é", " ", "\u00a0", "\ufeff", "\u0085", "\n", "}", "}}}}", "{%", "-", "endraw", "raw", "%}"}
	random := rand.New(rand.NewSource(7))
	for range 40_000 {
		var built strings.Builder
		for range 1 + random.Intn(9) {
			built.WriteString(pieces[random.Intn(len(pieces))])
		}
		text := built.String()
		position := 0
		for _, match := range marker.All(text) {
			name, closing := match.Group(1)
			got := nextRawBlockMarker(text, position)
			if got == nil || got.end != match.End() || got.name != name || got.closing != closing {
				t.Fatalf("%q from %d: marker %+v, want end %d name %q", text, position, got, match.End(), name)
			}
			position = got.end
		}
		if got := nextRawBlockMarker(text, position); got != nil {
			t.Fatalf("%q from %d: unexpected marker %+v", text, position, got)
		}
		want := -1
		if match := end.Exec(text); match != nil {
			want = match.End()
		}
		if got := literalBlockEnd(text, "raw", 0); got != want {
			t.Fatalf("%q: literal block ends at %d, want %d", text, got, want)
		}
	}
}
