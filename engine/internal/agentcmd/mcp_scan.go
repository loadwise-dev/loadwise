package agentcmd

// spawnChecker of lib/shared/reporting/spawn-checker.ts for `check --json`. The scan is a process of its own: a check
// keeps process-wide state and cannot be stopped from outside, and a cancellation has to end all of it.

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/editorsetup"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/watch"
)

// maxScanOutputBytes is defaultMaxOutputBytes of child-output.ts.
var maxScanOutputBytes = 64 * 1024 * 1024

type scanResult struct {
	code           int
	stdout, stderr string
	// overflowed is a report over the limit, of which nothing is kept.
	overflowed bool
}

// boundedOutput keeps a contiguous prefix of what a child prints.
type boundedOutput struct {
	kept     []byte
	overflow func()
	exceeded bool
}

func (output *boundedOutput) Write(chunk []byte) (int, error) {
	if output.exceeded {
		return len(chunk), nil
	}
	if remaining := maxScanOutputBytes - len(output.kept); len(chunk) > remaining {
		output.kept = append(output.kept, chunk[:remaining]...)
		output.exceeded = true
		if output.overflow != nil {
			output.overflow()
		}
		return len(chunk), nil
	}
	output.kept = append(output.kept, chunk...)
	return len(chunk), nil
}

func (output *boundedOutput) text() string {
	value := system.DecodeUTF8(output.kept)
	if output.exceeded {
		value += "\nChecker diagnostics truncated at " + strconv.Itoa(maxScanOutputBytes) + " bytes.\n"
	}
	return value
}

func setVariable(environment []string, name, value string) []string {
	for index, entry := range environment {
		existing, _, _ := strings.Cut(entry, "=")
		if existing == name || runtime.GOOS == "windows" && strings.EqualFold(existing, name) {
			environment[index] = name + "=" + value
			return environment
		}
	}
	return append(environment, name+"="+value)
}

func crashReportsWanted() bool {
	choice := os.Getenv("LOADWISE_CRASH_REPORTS")
	if choice == "1" || choice == "true" {
		return true
	}
	return choice != "0" && choice != "false" && os.Getenv("LOADWISE_SENTRY_DSN") != ""
}

func scanEnvironment(requestFile string) []string {
	environment := editorsetup.ChildEnvironment()
	// The caller owns the review and its scope.
	for _, setting := range [][2]string{{"LOADWISE_CHECKER_GROUP", "1"}, {"LOADWISE_AGENT", "0"}, {"NO_COLOR", "1"},
		{"FORCE_COLOR", "0"}, {"LOADWISE_PACKAGE_ROOT", PackageRoot()}} {
		environment = setVariable(environment, setting[0], setting[1])
	}
	if requestFile != "" {
		environment = setVariable(environment, "LOADWISE_CRASH_REPORTS", "1")
		environment = setVariable(environment, "LOADWISE_LAUNCHER_REQUEST", requestFile)
	}
	return environment
}

// runScan runs `loadwise check --json <flags>` in directory until it ends or ctx is cancelled.
func runScan(ctx context.Context, directory string, flags []string) (scanResult, error) {
	executable, err := os.Executable()
	if err != nil {
		return scanResult{}, err
	}
	args := append([]string{"check", "--json"}, flags...)
	requestFile := ""
	if crashReportsWanted() {
		if folder, err := os.MkdirTemp("", "loadwise-launcher-"); err == nil {
			defer os.RemoveAll(folder)
			requestFile = filepath.Join(folder, "request.json")
		}
	}
	command := exec.Command(executable, args...)
	command.Dir = directory
	command.Env = scanEnvironment(requestFile)
	result, err := runBounded(ctx, command)
	if err == nil && requestFile != "" && asksForCrashReport(requestFile) && SendCrashReport(args) {
		result.stderr += "Sent a crash report with Loadwise diagnostic metadata.\n"
	}
	return result, err
}

func asksForCrashReport(file string) bool {
	var request struct {
		CrashReport bool `json:"crashReport"`
	}
	content, err := observed.ReadFile(file)
	return err == nil && json.Unmarshal(content, &request) == nil && request.CrashReport
}

// runBounded runs command, keeping at most the limit of each stream, and ends its whole process tree when ctx is
// cancelled or its report outgrows the limit.
func runBounded(ctx context.Context, command *exec.Cmd) (scanResult, error) {
	if ctx.Err() != nil {
		return scanResult{}, ctx.Err()
	}
	overflow := make(chan struct{}, 1)
	stdout := &boundedOutput{overflow: func() { overflow <- struct{}{} }}
	stderr := &boundedOutput{}
	outPipe, outWriter, err := os.Pipe()
	if err != nil {
		return scanResult{}, err
	}
	defer outPipe.Close()
	errPipe, errWriter, err := os.Pipe()
	if err != nil {
		outWriter.Close()
		return scanResult{}, err
	}
	defer errPipe.Close()
	command.Stdout, command.Stderr = outWriter, errWriter
	tree, err := watch.StartTree(command)
	outWriter.Close()
	errWriter.Close()
	if err != nil {
		return scanResult{}, err
	}
	defer tree.Close()
	drained := make(chan struct{}, 2)
	for _, stream := range []struct {
		from *os.File
		into *boundedOutput
	}{{outPipe, stdout}, {errPipe, stderr}} {
		go func() {
			_, _ = io.Copy(stream.into, stream.from)
			drained <- struct{}{}
		}()
	}
	exited := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(exited)
	}()
	finished := make(chan struct{})
	go func() {
		<-drained
		<-drained
		<-exited
		close(finished)
	}()
	select {
	case <-finished:
	case <-ctx.Done():
		tree.Stop(command, exited)
		<-finished
		return scanResult{}, ctx.Err()
	case <-overflow:
		tree.Stop(command, exited)
		<-finished
		return scanResult{code: failureCode, overflowed: true}, nil
	}
	if stdout.exceeded {
		return scanResult{code: failureCode, overflowed: true}, nil
	}
	result := scanResult{code: command.ProcessState.ExitCode(), stdout: stdout.text(), stderr: stderr.text()}
	result.stderr += abnormalExit(command.ProcessState, &result.code)
	return result, nil
}

// abnormalExit explains a scan the system killed or that crashed, and gives it the exit code of a scan that failed.
func abnormalExit(state *os.ProcessState, code *int) string {
	const memoryRemedy = "Run fewer checkers at once with --only and run again.\n"
	if status, ok := state.Sys().(syscall.WaitStatus); ok && runtime.GOOS != "windows" && *code < 0 {
		*code = failureCode
		return "The check checker was stopped by " + status.Signal().String() + "; the system may have run out of memory. " + memoryRemedy
	}
	if *code >= 0 && *code <= failureCode {
		return ""
	}
	return "The check checker ended unexpectedly with exit code " + strconv.Itoa(*code) +
		", which can mean a crash or that the system ran out of memory. " + memoryRemedy
}
