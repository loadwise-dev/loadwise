package frontend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The candidates are what the TypeScript angularTrackingCandidate returned (maint/testdata/helpers/record.mjs).
func TestAngularTrackingCandidateMatchesTypeScript(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("testdata", "helpers", "angular-candidates.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded []struct {
		Template, Expression string
		Candidate            *struct {
			List, Property, Separator string
			End                       int
		}
	}
	if err := json.Unmarshal(text, &recorded); err != nil {
		t.Fatal(err)
	}
	for _, recording := range recorded {
		got := angularTrackingCandidateOf(recording.Template, recording.Expression)
		want := recording.Candidate
		if (got == nil) != (want == nil) {
			t.Errorf("%q: candidate %v, want %v", recording.Template, got, want)
			continue
		}
		if got != nil && (got.list != want.List || got.property != want.Property || got.separator != want.Separator ||
			got.end != want.End) {
			t.Errorf("%q: candidate %+v, want %+v", recording.Template, *got, *want)
		}
	}
}
