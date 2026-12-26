package main

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

type progressBuffer struct {
	strings.Builder
	wrote chan struct{}
}

func (out *progressBuffer) Write(chunk []byte) (int, error) {
	select {
	case out.wrote <- struct{}{}:
	default:
	}
	return out.Builder.Write(chunk)
}

func TestInteractiveCheckProgress(t *testing.T) {
	options := checkrun.Options{StdoutTTY: true, StderrTTY: true, Argv: []string{"check"}}
	for _, extra := range []string{"--json", "--format=json", "--format", "--confidence", "--review", "--runs"} {
		options.Argv = []string{"check", extra}
		if showCheckProgress(options) {
			t.Errorf("progress for structured output %s", extra)
		}
	}
	options.Argv = []string{"check", "--only", "perf"}
	if showCheckProgress(checkrun.Options{StderrTTY: true}) || showCheckProgress(checkrun.Options{StdoutTTY: true}) {
		t.Fatal("progress with a redirected stream")
	}
	output := &progressBuffer{wrote: make(chan struct{}, 1)}
	stop := startCheckProgress(options, output, time.Hour)
	stop()
	if output.Len() != 0 {
		t.Fatal("short command emitted progress")
	}
	stop = startCheckProgress(options, output, time.Millisecond)
	select {
	case <-output.wrote:
		stop()
	case <-time.After(3 * time.Second):
		stop()
		t.Fatal("no progress for a long text check")
	}
	if !strings.Contains(output.String(), "Scanning") || !strings.HasSuffix(output.String(), "\r") {
		t.Fatalf("expected a cleared progress line, got %q", output.String())
	}
}
