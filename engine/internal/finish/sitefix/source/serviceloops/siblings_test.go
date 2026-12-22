package serviceloops

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestCanonicalKeepsUnaryOperators(t *testing.T) {
	source := sitefix.Parse("/a.ts", "", core.ScriptKindTS)
	canonicalText := func(expression string) string {
		node, parsed := parsedExpression(expression, source)
		if node == nil {
			t.Fatalf("%s did not parse", expression)
		}
		return canonical(node, nil, parsed, parsed, 0)
	}
	for _, pair := range [][2]string{{"-value", "+value"}, {"!value", "~value"}, {"++value", "--value"}, {"value++", "value--"}, {"value++", "++value"}} {
		if canonicalText(pair[0]) == canonicalText(pair[1]) {
			t.Errorf("%s and %s compare as equal", pair[0], pair[1])
		}
	}
	if canonicalText("{ score: -value }") != canonicalText("{ score: (-value) }") {
		t.Error("the same operator compares as different")
	}
}
