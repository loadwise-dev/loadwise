package secmisc

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// testdata/quote_expected.json is what the compiled lib/security/files/ci-shared.ts quoteStates and isUnquoted answer for
// the lines of testdata/quote_cases.json (UTF-16 units, as the TS strings are).
func TestQuoteStatesMatchTypeScript(t *testing.T) {
	var cases []string
	var expected []struct {
		States        string `json:"states"`
		Substitutions []struct {
			Start int `json:"start"`
			End   int `json:"end"`
		} `json:"substitutions"`
		Unquoted []bool `json:"unquoted"`
	}
	for file, target := range map[string]any{"testdata/quote_cases.json": &cases, "testdata/quote_expected.json": &expected} {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(content, target); err != nil {
			t.Fatal(err)
		}
	}
	for index, line := range cases {
		var substitutions []Substitution
		states := QuoteStates(line, &substitutions)
		want := expected[index]
		var got string
		for _, state := range states {
			got += fmt.Sprint(state)
		}
		if got != want.States {
			t.Errorf("case %d %q\n  want %s\n  got  %s", index, line, want.States, got)
		}
		if len(substitutions) != len(want.Substitutions) {
			t.Errorf("case %d %q: %d substitutions, want %d", index, line, len(substitutions), len(want.Substitutions))
			continue
		}
		for position, substitution := range substitutions {
			if substitution.Start != want.Substitutions[position].Start || substitution.End != want.Substitutions[position].End {
				t.Errorf("case %d %q: substitution %d = %+v, want %+v", index, line, position, substitution, want.Substitutions[position])
			}
		}
		for position := range states {
			if IsUnquoted(states, position) != want.Unquoted[position] {
				t.Errorf("case %d %q: IsUnquoted(%d) mismatch", index, line, position)
			}
		}
		if IsUnquoted(states, -1) != want.Unquoted[len(states)] || IsUnquoted(states, len(states)) != want.Unquoted[len(states)+1] {
			t.Errorf("case %d %q: IsUnquoted out of range mismatch", index, line)
		}
	}
}

func TestSortFindingsIsStableByLineThenColumn(t *testing.T) {
	first := rule.NewFinding("f", 3, 1, "a", "first")
	second := rule.NewFinding("f", 1, 9, "b", "second")
	third := rule.NewFinding("f", 1, 2, "c", "third")
	fourth := rule.NewFinding("f", 1, 2, "d", "fourth")
	sorted := SortFindings([]*rule.Finding{first, second, third, fourth})
	want := []string{"c", "d", "b", "a"}
	for index, finding := range sorted {
		if finding.RuleID() != want[index] {
			t.Fatalf("position %d = %s, want %s", index, finding.RuleID(), want[index])
		}
	}
}
