package plan

import (
	"encoding/json"
	"testing"
)

// A changed-lines scan asks for no copies, as analyzePolyglot with includeDuplicates false.
func TestWithoutDuplicatesKeepsTheOtherFindings(t *testing.T) {
	analyze := withoutDuplicates(func(PolyglotRequest) (PolyglotResult, error) {
		return PolyglotResult{Analysis: json.RawMessage(`{"findings":[{"ruleId":"duplicate-implementation","file":"a.py"},` +
			`{"ruleId":"long-parameter-list","file":"b.py"}],"languageCounts":{},"unparsable":[]}`)}, nil
	})
	result, err := analyze(PolyglotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"findings":[{"ruleId":"long-parameter-list","file":"b.py"}],"languageCounts":{},"unparsable":[]}`
	if string(result.Analysis) != want {
		t.Errorf("got %s", result.Analysis)
	}
}
