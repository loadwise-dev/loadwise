package polyglot

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// The standalone `perf polyglot`, `rel polyglot` and `sec polyglot` checks (internal/polyglotcli) start ast-grep and
// read its matches with what the maintainability scan uses.

// Match is one match of ast-grep's JSON stream, as far as it is decoded.
type Match = match

// Binary is the ast-grep binary installed for the Loadwise package, "" when there is none.
func Binary(packageRoot string) string { return resolveAstGrepBinary(packageRoot) }

// IsRetryCandidate reports whether the rule marks a token a compatibility retry may rewrite.
func IsRetryCandidate(ruleID string) bool { return compatibilityCandidates[ruleID] }

// ScanStdin scans source from stdin with inline rules, for a caller that validates an edit (the Python fix preview).
// The matches are nil when ast-grep ends with an error, and empty when nothing matches.
func ScanStdin(ctx context.Context, binary, config, inlineRules string, source []byte) ([]*Match, error) {
	return (&scan{ctx: ctx, binary: binary, config: config}).scanInput(inlineRules, source)
}

// ScanCommand is one ast-grep scan and what reads its two outputs, each from its own goroutine.
type ScanCommand struct {
	Binary string
	// Dir is the process's working directory, "" for the engine's own.
	Dir string
	// Args are the whole command line after the binary.
	Args []string
	// Match takes each match with the line it was decoded from, which it must not keep.
	Match func(parsed *Match, line []byte) error
	// Status takes each line of stderr, without its line ending.
	Status func(line string)
}

// StartError is an ast-grep that could not start; Code is ENOENT, ENAMETOOLONG, E2BIG or "".
type StartError struct {
	Code  string
	cause error
}

func (failure *StartError) Error() string { return failure.cause.Error() }

// ExitError is an ast-grep that ran and did not end with status 0: Status is its code or its signal's name.
type ExitError struct{ Status string }

func (failure *ExitError) Error() string { return "ast-grep failed: " + failure.Status }

var signalNames = map[string]string{"signal: killed": "SIGKILL", "signal: terminated": "SIGTERM",
	"signal: segmentation fault": "SIGSEGV", "signal: aborted": "SIGABRT", "signal: interrupt": "SIGINT"}

// Run runs the scan to its end. It returns a *StartError, an *ExitError, or the failure of reading the matches; a
// process whose output cannot be read is stopped.
func (scanCommand ScanCommand) Run(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	command := exec.CommandContext(ctx, scanCommand.Binary, scanCommand.Args...)
	command.Dir = scanCommand.Dir
	stdout, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		return err
	}
	if err := startParser(command); err != nil {
		observed.Taint("ast-grep did not start: " + err.Error())
		code := startFailureCode(err)
		var errno syscall.Errno
		if errors.As(err, &errno) && errno == syscall.E2BIG {
			code = "E2BIG"
		}
		return &StartError{Code: code, cause: err}
	}
	var matchErr error
	var reading sync.WaitGroup
	reading.Add(1)
	go func() {
		defer reading.Done()
		matchErr = readMatchLines(stdout, scanCommand.Match)
		if matchErr != nil {
			cancel()
		}
	}()
	reader := bufio.NewReaderSize(stderr, 1<<16)
	for {
		line, readErr := reader.ReadString('\n')
		if line = strings.TrimRight(line, "\r\n"); line != "" {
			scanCommand.Status(line)
		}
		if readErr != nil {
			if readErr != io.EOF && ctx.Err() == nil {
				err = readErr
			}
			break
		}
	}
	reading.Wait()
	waitErr := finish(command)
	switch {
	case matchErr != nil:
		return matchErr
	case err != nil:
		return err
	}
	var exited *exec.ExitError
	if errors.As(waitErr, &exited) {
		status := exited.ProcessState.String()
		if name := signalNames[status]; name != "" {
			return &ExitError{Status: name}
		}
		return &ExitError{Status: strings.TrimPrefix(status, "exit status ")}
	}
	return waitErr
}
