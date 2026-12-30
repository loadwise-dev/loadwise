package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/replay"
)

func TestScanInputRejectsTrailingData(t *testing.T) {
	const mode = "LOADWISE_TEST_CONCATENATED_REQUESTS"
	if os.Getenv(mode) == "1" {
		os.Args = []string{os.Args[0], "scan"}
		main()
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestScanInputRejectsTrailingData$")
	command.Env = append(os.Environ(), mode+"=1")
	request := fmt.Sprintf(`{"version":%d}`, protocol.Version)
	command.Stdin = strings.NewReader(request + "\n" + request)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err == nil || command.ProcessState == nil || command.ProcessState.ExitCode() != 1 || len(output) != 0 ||
		!strings.Contains(stderr.String(), "the scan request is not valid JSON") {
		t.Fatalf("concatenated requests: got %v, %d output bytes, stderr %q", err, len(output), stderr.String())
	}
}

func TestReportWriteFailure(t *testing.T) {
	const mode = "LOADWISE_TEST_CLOSED_REPORT"
	if target := os.Getenv(mode); target != "" {
		if err := os.Stdout.Close(); err != nil {
			t.Fatal(err)
		}
		switch target {
		case "hello":
			os.Args = []string{os.Args[0], "hello"}
			main()
			return
		case "replay":
			printStored(checkrun.Options{}, &replay.Stored{Outcome: replay.Outcome{Stdout: "stored report"}}, time.Now())
			return
		}
		endCommand(nil, nil, commandResult{Stdout: "report", Threw: true})
	}

	for _, target := range []string{"standalone", "replay", "hello"} {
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
