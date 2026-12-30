package observed

import (
	"strconv"
	"sync"
	"testing"
)

func BenchmarkRecordPaths(benchmark *testing.B) {
	const pathCount = 10000
	paths := make([]string, pathCount)
	for index := range paths {
		paths[index] = "src/feature/module-" + strconv.Itoa(index) + ".ts"
	}
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		Start()
		for _, path := range paths {
			Found(path, true)
			Read(path)
		}
		if record := Stop(); len(record.Paths) != pathCount {
			benchmark.Fatalf("recorded %d paths, want %d", len(record.Paths), pathCount)
		}
	}
}

func TestRecordingOwnership(t *testing.T) {
	Start()
	Read("discarded")
	Did("discarded", "")
	Start()
	recorder := currentRecording.Load()
	Read("kept")
	Did("effect", "")
	ParsedBy("kept", "digester", "")
	Asked("runner", "", nil, "", Answer{})
	Taint("first")
	Taint("second")
	record := Stop()
	if Active() || Stop() != nil || record == nil {
		t.Fatal("recording is still active after Stop")
	}
	if recorder.queries != nil || recorder.effects != nil || recorder.digested != nil {
		t.Fatal("stopped recorder retained returned slices")
	}
	for index := range recorder.shards {
		if recorder.shards[index].paths != nil {
			t.Fatal("stopped recorder retained a path map")
		}
	}
	if len(record.Paths) != 1 || record.Paths["kept"]&Content == 0 ||
		len(record.Effects) != 1 || record.Effects[0].Name != "effect" ||
		len(record.Digested) != 1 || len(record.Queries) != 1 || record.Taint != "first" {
		t.Fatalf("unexpected record: %+v", record)
	}
}

func TestConcurrentRecordingTransitions(t *testing.T) {
	var workers sync.WaitGroup
	Start()
	for range 2 {
		workers.Go(func() {
			for range 500 {
				Read("shared")
				Taint("changed")
				Did("event", "")
				ParsedBy("shared", "parser", "")
				Asking("runner", "", nil, "")
				Asked("runner", "", nil, "", Answer{})
			}
		})
	}
	for range 50 {
		Stop()
		Start()
	}
	workers.Wait()
	Stop()
	Start()
	Read("new")
	record := Stop()
	if len(record.Paths) != 1 || record.Paths["new"]&Content == 0 || record.Taint != "" || len(record.Effects)+len(record.Digested)+len(record.Queries) != 0 {
		t.Fatalf("late writes leaked into fresh record: %+v", record)
	}
}
