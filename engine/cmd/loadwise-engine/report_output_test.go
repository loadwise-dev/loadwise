package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/replay"
)

func TestReportWriteFailure(t *testing.T) {
	const mode = "LOADWISE_TEST_CLOSED_REPORT"
	if target := os.Getenv(mode); target != "" {
		if err := os.Stdout.Close(); err != nil {
			t.Fatal(err)
		}
		if target == "replay" {
			printStored(checkrun.Options{}, &replay.Stored{Outcome: replay.Outcome{Stdout: "stored report"}}, time.Now())
		}
		endCommand(nil, nil, commandResult{Stdout: "report", Threw: true})
	}

	for _, target := range []string{"standalone", "replay"} {
		t.Run(target, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestReportWriteFailure$")
			command.Env = append(os.Environ(), mode+"="+target)
			var stderr bytes.Buffer
			command.Stderr = &stderr
			err := command.Run()
			if err == nil || command.ProcessState == nil || command.ProcessState.ExitCode() != usageExitCode ||
				!strings.Contains(stderr.String(), "could not write its report") {
				t.Fatalf("closed stdout: got %v, stderr %q", err, stderr.String())
			}
		})
	}
}
