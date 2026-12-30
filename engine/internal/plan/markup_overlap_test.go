package plan

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

// The markup scan runs beside the source scan, and the report reads as if it had run before it.
func TestTheSourceScanStartsBesideTheMarkupScan(t *testing.T) {
	notes := []string{"planned"}
	release := make(chan struct{})
	run := &sourceRun{timings: &PlanTimings{}, cwd: t.TempDir(), getenv: func(string) string { return "" },
		check: &lwconfig.CheckOptions{Settings: &lwconfig.Settings{}}, notes: &notes, noteKeys: map[string]bool{}, result: &SourceScan{}}
	run.options.Engine = func(*protocol.Request) ([]*protocol.Reply, error) {
		<-release
		return []*protocol.Reply{{Kind: "scan", Scan: "markup", Result: json.RawMessage(`{"scannedFiles":1,"findings":[]}`),
			Notes: []protocol.Note{{Line: "markup"}, {Key: "shared", Line: "markup keyed"}}}}, nil
	}
	run.startPerformanceMarkup(&workspace.MarkupPayload{Mode: "perf", Files: []string{"a.vue"}})
	// A plain note does not wait for the markup.
	run.note("source")
	close(release)
	// A key the markup used first does not print again.
	run.noteOnce("shared", "source keyed")
	run.noteOnce("own", "source own")
	want := []string{"planned", "markup", "markup keyed", "source", "source own"}
	if !slices.Equal(notes, want) {
		t.Fatalf("notes = %q, want %q", notes, want)
	}
	if !run.allowNoSources || run.result.PerformanceMarkup == nil {
		t.Fatal("the markup scan's coverage was not taken")
	}
}

// A panic of the scan's goroutine would end the process; the files are scanned one by one instead.
func TestAMarkupScanThatPanicsIsRepeatedFileByFile(t *testing.T) {
	notes := []string{}
	run := &sourceRun{timings: &PlanTimings{}, cwd: t.TempDir(), getenv: func(string) string { return "" },
		check: &lwconfig.CheckOptions{Settings: &lwconfig.Settings{}}, notes: &notes, noteKeys: map[string]bool{}, result: &SourceScan{}}
	calls := 0
	run.options.Engine = func(*protocol.Request) ([]*protocol.Reply, error) {
		calls++
		if calls == 1 {
			panic("broken scan")
		}
		return []*protocol.Reply{{Kind: "scan", Scan: "markup", Result: json.RawMessage(`{"scannedFiles":1,"findings":[]}`)}}, nil
	}
	run.startPerformanceMarkup(&workspace.MarkupPayload{Mode: "perf", Files: []string{"a.vue", "b.vue"}})
	run.settleMarkup()
	if calls != 3 || !run.allowNoSources {
		t.Fatalf("%d scans, coverage %v", calls, run.allowNoSources)
	}
}
