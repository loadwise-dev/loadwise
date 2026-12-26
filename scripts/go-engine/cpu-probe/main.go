// Command cpu-probe stands in for the Go engine binary during the CPU gate (scripts/go-engine/cpu-gate.mjs). The Node
// CLI starts it as LOADWISE_ENGINE_BINARY; it runs the real engine with the same arguments and streams, and when the
// engine exits it writes one JSON record: the engine's own user and system CPU and the GC trace lines. Node's CPU is not
// part of the record.
//
//	LOADWISE_CPU_PROBE_ENGINE  the real engine binary
//	LOADWISE_CPU_PROBE_RECORD  the file that receives the record
//
// The probe only uses the standard library, so `go build` compiles it outside the engine module.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

type record struct {
	Args          []string `json:"args"`
	Status        int      `json:"status"`
	UserSeconds   float64  `json:"userSeconds"`
	SystemSeconds float64  `json:"systemSeconds"`
	GCTrace       []string `json:"gcTrace"`
}

var gcTraceLine = regexp.MustCompile(`^gc \d+ @`)

func main() {
	engine := os.Getenv("LOADWISE_CPU_PROBE_ENGINE")
	recordFile := os.Getenv("LOADWISE_CPU_PROBE_RECORD")
	if engine == "" || recordFile == "" {
		fail(errors.New("LOADWISE_CPU_PROBE_ENGINE and LOADWISE_CPU_PROBE_RECORD must be set"))
	}
	command := exec.Command(engine, os.Args[1:]...)
	command.Env = append(os.Environ(), "GODEBUG="+withGCTrace(os.Getenv("GODEBUG")))
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	stderr, err := command.StderrPipe()
	if err != nil {
		fail(err)
	}
	if err := command.Start(); err != nil {
		fail(err)
	}
	trace := copyStderr(stderr, os.Stderr)
	waitErr := command.Wait()
	state := command.ProcessState
	if state == nil {
		fail(waitErr)
	}
	encoded, err := json.Marshal(record{
		Args:          os.Args[1:],
		Status:        state.ExitCode(),
		UserSeconds:   state.UserTime().Seconds(),
		SystemSeconds: state.SystemTime().Seconds(),
		GCTrace:       trace,
	})
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(recordFile, encoded, 0o644); err != nil {
		fail(err)
	}
	os.Exit(state.ExitCode())
}

func withGCTrace(godebug string) string {
	if godebug == "" {
		return "gctrace=1"
	}
	return godebug + ",gctrace=1"
}

// copyStderr keeps the GC trace lines the probe asked for and passes every other line through.
func copyStderr(from io.Reader, to io.Writer) []string {
	trace := []string{}
	reader := bufio.NewReader(from)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			if gcTraceLine.MatchString(line) {
				trace = append(trace, strings.TrimRight(line, "\r\n"))
			} else if _, writeErr := io.WriteString(to, line); writeErr != nil {
				to = io.Discard
			}
		}
		if err != nil {
			return trace
		}
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "cpu-probe: "+err.Error())
	os.Exit(1)
}
