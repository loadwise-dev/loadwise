package engine

import (
	"errors"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

type failingWriter struct {
	err   error
	calls int
}

func (w *failingWriter) Write([]byte) (int, error) {
	w.calls++
	return 0, w.err
}

func TestRunStopsAfterStdoutWriteError(t *testing.T) {
	want := errors.New("broken pipe")
	writer := &failingWriter{err: want}
	req := &protocol.Request{
		Version:          protocol.Version,
		CurrentDirectory: t.TempDir(),
		Pillars:          []string{"performance"},
		Standalone:       []string{"missing.ts"},
		Scans: []protocol.ScanRequest{
			{Kind: "maint"},
		},
	}
	err := Run(req, writer)
	if !errors.Is(err, want) {
		t.Fatalf("Run error = %v, want %v", err, want)
	}
	if writer.calls != 1 {
		t.Fatalf("write calls = %d, want 1 (should stop after first failed reply)", writer.calls)
	}
}
