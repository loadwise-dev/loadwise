package model

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestDocumentMemoConcurrentReaders(t *testing.T) {
	var document MarkupDocument
	var builds atomic.Int32
	var readers sync.WaitGroup
	const key = "form"
	const readerCount = 16
	build := func() any {
		builds.Add(1)
		return &document
	}
	for range readerCount {
		readers.Go(func() {
			if document.Memo(key, build) != &document {
				t.Error("reader did not receive the same document")
			}
		})
	}
	readers.Wait()
	if builds.Load() != 1 {
		t.Fatalf("built %d times, want once", builds.Load())
	}
}

func BenchmarkDocumentMemoHit(benchmark *testing.B) {
	var document MarkupDocument
	const key = "form"
	build := func() any { return &document }
	document.Memo(key, build)
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		document.Memo(key, build)
	}
}
