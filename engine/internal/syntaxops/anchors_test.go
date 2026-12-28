package syntaxops

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

func TestStatementLineIsSentOncePerLine(t *testing.T) {
	const file = "C:/project/bundle.js"
	input := anchorsInput{
		Locations: []checkrun.Location{{File: file, Line: 1}, {File: file, Line: 1}, {File: file, Line: 2}},
		Texts:     map[string]string{file: "first();second();\nthird();\n"},
	}
	for _, independent := range []bool{false, true} {
		input.Independent = independent
		result, err := anchors(input)
		if err != nil {
			t.Fatal(err)
		}
		found := result.(map[string]any)["anchors"].([]checkrun.Anchor)
		for index, sent := range []bool{!independent, false, !independent} {
			if (found[index].StatementLine != nil) != sent {
				t.Errorf("independent %v, location %d: statement line sent is %v, want %v", independent, index, !sent, sent)
			}
		}
	}
}
