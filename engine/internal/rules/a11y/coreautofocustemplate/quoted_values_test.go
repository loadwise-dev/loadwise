package coreautofocustemplate

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestWithoutQuotedValuesMatchesTheRegularExpression(t *testing.T) {
	pattern := regexp.MustCompile(`((?:^|[ \t])[\w:.-]+[ \t]*=[ \t]*)(?:"[^"]*"|'[^']*')`)
	pieces := []string{" ", "\t", "a", "data-x", "=", `"`, "'", "<a", ">", "/", "é", `="b c"`, `='d'`, "\xff", "\r"}
	random := rand.New(rand.NewSource(1))
	for range 50_000 {
		var line strings.Builder
		for range random.Intn(14) {
			line.WriteString(pieces[random.Intn(len(pieces))])
		}
		if got, want := withoutQuotedValues(line.String()), pattern.ReplaceAllString(line.String(), "$1"); got != want {
			t.Fatalf("%q: got %q, want %q", line.String(), got, want)
		}
	}
}

func TestWithoutQuotedValuesIsLinear(t *testing.T) {
	for _, line := range []string{` a="`, ` a='b" c="`, "a ", " \t", "a", ` a = `} {
		jsretest.FinishesSoon(t, func() { withoutQuotedValues(jsretest.Hostile(line)) })
	}
}
