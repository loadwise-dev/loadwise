// Command cpu-probe stands in for the Go engine binary during the CPU gate (scripts/go-engine/cpu-gate.mjs). The Node
// CLI starts it as LOADWISE_ENGINE_BINARY; it runs the real engine with the same arguments and pipes, and when the
// engine exits it writes one JSON record to the record folder: the engine's own user and system CPU, the GC trace
// lines and the timings of every reply. Node's CPU and the probe's own copying are not part of the record.
//
//	LOADWISE_CPU_PROBE_ENGINE   the real engine binary
//	LOADWISE_CPU_PROBE_RECORDS  the folder that receives <id>.start and <id>.json
//
// The probe only uses the standard library, so `go build` compiles it outside the engine module.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type replyTimings struct {
	Kind    string          `json:"kind"`
	Timings json.RawMessage `json:"timings"`
}

type record struct {
	Args          []string       `json:"args"`
	Status        int            `json:"status"`
	UserSeconds   float64        `json:"userSeconds"`
	SystemSeconds float64        `json:"systemSeconds"`
	WallSeconds   float64        `json:"wallSeconds"`
	GCTrace       []string       `json:"gcTrace"`
	Replies       []replyTimings `json:"replies"`
}

var (
	gcTraceLine = regexp.MustCompile(`^gc \d+ @`)
	kindPrefix  = regexp.MustCompile(`^\{"kind":"([a-z]+)"`)
	timingsKey  = []byte(`"timings":{`)
)

func main() {
	engine := os.Getenv("LOADWISE_CPU_PROBE_ENGINE")
	records := os.Getenv("LOADWISE_CPU_PROBE_RECORDS")
	if engine == "" || records == "" {
		fail(errors.New("LOADWISE_CPU_PROBE_ENGINE and LOADWISE_CPU_PROBE_RECORDS must be set"))
	}
	id := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	if err := os.WriteFile(filepath.Join(records, id+".start"), nil, 0o644); err != nil {
		fail(err)
	}
	// From here on a failure is also left as <id>.error, so the gate reports it instead of waiting for the record.
	fail = func(err error) {
		_ = os.WriteFile(filepath.Join(records, id+".error"), []byte(err.Error()), 0o644)
		failQuietly(err)
	}

	command := exec.Command(engine, os.Args[1:]...)
	command.Env = append(os.Environ(), "GODEBUG="+withGCTrace(os.Getenv("GODEBUG")))
	command.Stdin = os.Stdin
	stdout, err := command.StdoutPipe()
	if err != nil {
		fail(err)
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		fail(err)
	}
	result := record{Args: os.Args[1:], GCTrace: []string{}, Replies: []replyTimings{}}
	start := time.Now()
	if err := command.Start(); err != nil {
		fail(err)
	}
	var copying sync.WaitGroup
	copying.Go(func() { result.Replies = copyReplies(stdout, os.Stdout) })
	copying.Go(func() { result.GCTrace = copyStderr(stderr, os.Stderr) })
	copying.Wait()
	waitErr := command.Wait()
	result.WallSeconds = time.Since(start).Seconds()
	state := command.ProcessState
	if state == nil {
		fail(waitErr)
	}
	result.Status = state.ExitCode()
	result.UserSeconds = state.UserTime().Seconds()
	result.SystemSeconds = state.SystemTime().Seconds()

	encoded, err := json.Marshal(result)
	if err != nil {
		fail(err)
	}
	// Written under a temporary name and renamed, so the gate never reads half a record.
	partial := filepath.Join(records, id+".partial")
	if err := os.WriteFile(partial, encoded, 0o644); err != nil {
		fail(err)
	}
	if err := renameWithRetry(partial, filepath.Join(records, id+".json")); err != nil {
		fail(err)
	}
	os.Exit(result.Status)
}

// renameWithRetry retries for a few seconds: on Windows a scanner that briefly opens a new file makes a rename fail.
func renameWithRetry(from, to string) error {
	var err error
	for attempt := 0; attempt < 50; attempt++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

func withGCTrace(godebug string) string {
	if godebug == "" {
		return "gctrace=1"
	}
	return godebug + ",gctrace=1"
}

// copyReplies passes the engine's reply lines through unchanged and keeps the kind and timings of each. The top-level
// timings key is the last one on a line: it follows the outcome in the reply, and no JSON string holds a raw quote.
// When Node stops reading, the rest is drained so the engine still exits and its record is written.
func copyReplies(from io.Reader, to io.Writer) []replyTimings {
	replies := []replyTimings{}
	reader := bufio.NewReaderSize(from, 1<<20)
	writer := bufio.NewWriterSize(to, 1<<20)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, writeErr := writer.Write(line); writeErr != nil {
				writer.Reset(io.Discard)
			}
			// Serve mode ends each request with an end line, which Node waits for before it reads the answer.
			if bytes.HasSuffix(line, []byte("\n")) && writer.Flush() != nil {
				writer.Reset(io.Discard)
			}
			if reply, ok := timingsOf(line); ok {
				replies = append(replies, reply)
			}
		}
		if err != nil {
			_ = writer.Flush()
			return replies
		}
	}
}

func timingsOf(line []byte) (replyTimings, bool) {
	at := bytes.LastIndex(line, timingsKey)
	if at < 0 {
		return replyTimings{}, false
	}
	var timings json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(line[at+len(timingsKey)-1:])).Decode(&timings); err != nil {
		return replyTimings{}, false
	}
	kind := ""
	if match := kindPrefix.FindSubmatch(line); match != nil {
		kind = string(match[1])
	}
	return replyTimings{Kind: kind, Timings: timings}, true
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

var fail = failQuietly

func failQuietly(err error) {
	fmt.Fprintln(os.Stderr, "cpu-probe: "+err.Error())
	os.Exit(1)
}
