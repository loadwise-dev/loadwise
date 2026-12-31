package plan

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
)

func TestInventorySkipsComeBeforeTheScanSkips(t *testing.T) {
	scanned := &MarkupResult{Result: json.RawMessage(`{"scannedFiles":1,"skippedFiles":[{"file":"b","reason":"big"}]}`)}
	result := withInventorySkips(scanned, []workspace.SkippedFile{{File: "a", Reason: "locked"}})
	want := `{"scannedFiles":1,"skippedFiles":[{"file":"a","reason":"locked"},{"file":"b","reason":"big"}]}`
	if string(result.Result) != want {
		t.Fatalf("result = %s", result.Result)
	}
}

func TestAstroCompilerFailureSendsNoDocument(t *testing.T) {
	run := &sourceRun{timings: &PlanTimings{}, cwd: t.TempDir(), getenv: func(string) string { return "" }, check: &lwconfig.CheckOptions{Settings: &lwconfig.Settings{}}}
	run.options.AstroDocument = func(string, string) (json.RawMessage, error) { return nil, errors.New("panicked") }
	request, err := run.markupRequest(&workspace.MarkupPayload{Mode: "a11y", Files: []string{"a.astro"},
		AstroSources: map[string]string{"a.astro": "---\n---\n"}})
	if err != nil || !strings.Contains(dumpScan(request), `"file":"a.astro","document":null`) {
		t.Fatalf("request = %+v, error = %v", request, err)
	}
}
