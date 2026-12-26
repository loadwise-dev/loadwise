package engine

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// globCases is what Node's createGlobMatcher (lib/shared/system/glob.ts) answers for every pattern over every path,
// written by the generator the test data names.
type globCases struct {
	Paths []string `json:"paths"`
	Cases []struct {
		Pattern  *string  `json:"pattern"`
		Patterns []string `json:"patterns"`
		Matches  []string `json:"matches"`
	} `json:"cases"`
}

func TestGlobMatcherAgreesWithNode(t *testing.T) {
	raw, err := os.ReadFile("testdata/glob-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected globCases
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	if len(expected.Cases) == 0 || len(expected.Paths) == 0 {
		t.Fatal("the glob cases are empty")
	}
	for _, globCase := range expected.Cases {
		patterns := globCase.Patterns
		if globCase.Pattern != nil {
			patterns = []string{*globCase.Pattern}
		}
		matches := system.CreateGlobMatcher(patterns)
		for _, path := range expected.Paths {
			want := slices.Contains(globCase.Matches, path)
			if got := matches(path); got != want {
				t.Errorf("patterns %q on %q: got %v, Node answers %v", patterns, path, got, want)
			}
		}
	}
}
