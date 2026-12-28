package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestRunDrainsModelUsageOnceAfterJobsFinish(t *testing.T) {
	const pillar = "security"
	analyzer := rule.AnalyzerFor(pillar)
	originalTakeModelUsage := analyzer.TakeModelUsage
	t.Cleanup(func() { analyzer.TakeModelUsage = originalTakeModelUsage })
	var calls atomic.Int32
	analyzer.TakeModelUsage = func() []json.RawMessage {
		if calls.Add(1) == 1 {
			return []json.RawMessage{json.RawMessage(`["/root",[["security.models.sanitizers[0]",{"label":"s","resolved":true,"used":true,"completeScan":true}]]]`)}
		}
		return nil
	}

	dir := t.TempDir()
	fileA := filepath.Join(dir, "a.ts")
	fileB := filepath.Join(dir, "b.ts")
	if err := os.WriteFile(fileA, []byte("export const a = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("export const b = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := &protocol.Request{
		Version:          protocol.Version,
		CurrentDirectory: dir,
		Pillars:          []string{pillar},
		Concurrency:      2,
		Jobs: []protocol.Job{
			{Index: 0, Roots: []string{fileA}, Inputs: []string{fileA}},
			{Index: 1, Roots: []string{fileB}, Inputs: []string{fileB}},
		},
	}

	var mu sync.Mutex
	var replies []*protocol.Reply
	if err := runRequest(req, newDiskScanFS(), &sharedParses{}, func(reply *protocol.Reply) {
		mu.Lock()
		replies = append(replies, reply)
		mu.Unlock()
	}); err != nil {
		t.Fatalf("runRequest failed: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("TakeModelUsage called %d times, want 1", got)
	}
	var outcomes, withUsage int
	for _, reply := range replies {
		if reply.Kind != "outcome" {
			continue
		}
		outcomes++
		if len(reply.Outcome.ModelUsage) == 1 {
			withUsage++
		}
	}
	if outcomes != 2 {
		t.Fatalf("outcomes = %d, want 2", outcomes)
	}
	if withUsage != 1 {
		t.Fatalf("outcomes with modelUsage = %d, want 1", withUsage)
	}
}
