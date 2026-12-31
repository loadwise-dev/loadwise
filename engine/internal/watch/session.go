package watch

// check-watch.ts: settling, superseding and stopping scans, and publishing their reports.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	formatText   = "text"
	formatJSON   = "json"
	formatEditor = "editor"

	// stopVariable is set by a launcher that closes this process's input to stop the watch (bin/go-check.ts).
	stopVariable      = "LOADWISE_WATCH_STOP"
	stopOnClosedInput = "stdin"

	editorScanStart = "Loadwise scan started"
	editorScanEnd   = "Loadwise scan finished"
	editorScanReady = "Loadwise watch ready"

	maximumReportBytes = 64 * 1024 * 1024
)

var (
	settleDelay = 150 * time.Millisecond
	maximumWait = 2 * time.Second
)

// session is what one watch reruns.
type session struct {
	directory       string
	format          string
	dependencyFiles []string
	inherited       func() ([]string, error)
	// arguments are the engine's command line of each scan.
	arguments   []string
	environment []string
	// scanner is a source checker, which prints its own errors, so a scan without a report adds nothing.
	scanner bool
	input   func() ([]byte, error)
}

// droppedVariables belong to the run of this process, not to its scans.
var droppedVariables = []string{"LOADWISE_EXIT_NOTICE", "LOADWISE_LAUNCHER_REQUEST", "LOADWISE_INTERNAL_WATCH_SCAN"}

func (s session) command(options Options) *exec.Cmd {
	environment := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		if isWindows {
			name = strings.ToUpper(name)
		}
		return slices.Contains(droppedVariables, name)
	})
	// Later entries win, so these replace what the environment held.
	environment = append(environment, "LOADWISE_AGENT=0", "LOADWISE_CHECKER_GROUP=1")
	environment = append(environment, s.environment...)
	if s.format == formatEditor {
		environment = append(environment, "LOADWISE_SKIP_EDITOR_REFRESH=1")
	}
	command := exec.Command(options.Engine, s.arguments...)
	command.Dir = options.Cwd
	command.Env = environment
	command.Stderr = options.Stderr
	return command
}

// startFailure is engineStartFailure of go-check.ts.
func startFailure(err error) string {
	message := "Loadwise could not start its scan engine: " + err.Error() + "."
	switch {
	case errors.Is(err, syscall.E2BIG), errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.EAGAIN):
		return message
	case errors.Is(err, syscall.EACCES):
		return message + " Check that the file is executable. If the filesystem is mounted with noexec, install Loadwise where programs can run."
	}
	return message + " The file may be missing, damaged or blocked by security software: install loadwise again, or allow the file."
}

// editorTimeout ends an editor scan that stalls; a test shortens it.
var editorTimeout = 10 * time.Minute

type watcher struct {
	options  Options
	session  session
	stdout   io.Writer
	stderr   io.Writer
	inputs   *inputs
	listener *refreshListener

	changes    chan struct{}
	failures   chan error
	stopFailed chan *scan

	debounce <-chan time.Time
	longest  <-chan time.Time
	deadline <-chan time.Time

	worker          *scan
	report          []byte
	failure         string
	superseded      bool
	allowCompletion bool
	dirty           bool
	closing         bool
	stopping        bool
	finished        bool
	exitCode        int
}

func runSession(options Options, watched session) (int, error) {
	signals := make(chan os.Signal, 4)
	// A repeated stop signal must not restore the default exit action while cleanup is still running.
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	if options.Getenv(stopVariable) == stopOnClosedInput {
		// The variable is for this watch alone, not for the scans it starts.
		_ = os.Unsetenv(stopVariable)
		go stopWhenClosed(os.Stdin, signals)
	}
	return watch(options, watched, signals)
}

// stopWhenClosed asks the watch to stop once input ends. The launcher holds the channel to the program that started
// it, which this process cannot see, so it closes this input when that channel closes.
func stopWhenClosed(input io.Reader, signals chan<- os.Signal) {
	_, _ = io.Copy(io.Discard, input)
	signals <- os.Interrupt
}

func watch(options Options, watched session, signals <-chan os.Signal) (int, error) {
	w := &watcher{options: options, session: watched, stdout: options.Stdout, stderr: options.Stderr,
		changes: make(chan struct{}, 1), failures: make(chan error, 1), stopFailed: make(chan *scan, 1), exitCode: 2}
	inputs, err := watchInputs(watched.directory, watched.dependencyFiles, outputFiles(options.Stdout, options.Stderr),
		inputEvents{rerun: w.requestRerun, failed: w.reportFailure,
			polling: func() { note(w.stderr, pollingNote(runtime.GOOS)) }})
	if err != nil {
		return 0, err
	}
	w.inputs = inputs
	if watched.format == formatEditor {
		w.listener = listenForEditorRefresh(watched.directory, options.Getenv, w.requestRerun)
		// Tell the editor the watcher started without starting or clearing a source diagnostic snapshot.
		placeholder := filepath.Join(filepath.VolumeName(watched.directory)+string(filepath.Separator), ".loadwise-watch-ready")
		fmt.Fprintf(w.stdout, "%s %s\n%s\n", editorScanReady, system.TerminalSafe(placeholder), editorScanEnd)
	}
	w.scan(false)
	for !w.finished {
		w.step(signals)
	}
	return w.exitCode, nil
}

// requestRerun and reportFailure are called from the watches' goroutines.
func (w *watcher) requestRerun() {
	select {
	case w.changes <- struct{}{}:
	default:
	}
}

func (w *watcher) reportFailure(err error) {
	select {
	case w.failures <- err:
	default:
	}
}

func (w *watcher) step(signals <-chan os.Signal) {
	var output <-chan []byte
	var done <-chan scanResult
	if w.worker != nil {
		output, done = w.worker.output, w.worker.done
	}
	select {
	case <-signals:
		w.close()
	case <-w.changes:
		w.rerun()
	case err := <-w.failures:
		if !w.closing {
			w.printError(err.Error())
			w.close()
		}
	case <-w.debounce:
		w.refresh()
	case <-w.longest:
		w.refresh()
	case <-w.deadline:
		w.deadline = nil
		if !w.closing && w.worker != nil {
			w.fail(fmt.Sprintf("Loadwise editor scan timed out after %d minutes. Save a file to retry.", int(editorTimeout.Minutes())))
			w.stopScan(true)
		}
	case chunk := <-output:
		w.receive(chunk)
	case result := <-done:
		w.complete(result)
	case failed := <-w.stopFailed:
		if failed == w.worker {
			w.abandon()
		}
	}
}

func (w *watcher) fail(message string) {
	if w.failure == "" {
		w.failure = message
	}
}

func (w *watcher) stopScan(immediate bool) {
	w.stopping = true
	worker := w.worker
	worker.stop(immediate, func() { w.stopFailed <- worker })
}

func (w *watcher) close() {
	if w.closing {
		return
	}
	w.closing = true
	if w.dirty || w.worker != nil {
		w.exitCode = 2
	}
	w.clearPending()
	w.listener.close()
	w.inputs.close()
	if w.worker == nil {
		w.finished = true
		return
	}
	w.stopScan(false)
}

func (w *watcher) clearPending() { w.debounce, w.longest = nil, nil }

func (w *watcher) refresh() {
	w.clearPending()
	if w.closing || w.stopping {
		return
	}
	if w.worker == nil {
		w.scan(false)
		return
	}
	if w.allowCompletion {
		return
	}
	// Wait for the entire tree to stop before starting the replacement.
	w.superseded = true
	w.stopScan(true)
}

func (w *watcher) rerun() {
	if w.closing {
		return
	}
	w.dirty = true
	if w.stopping || (w.worker != nil && w.allowCompletion) {
		return
	}
	w.debounce = time.After(settleDelay)
	if w.longest == nil {
		w.longest = time.After(maximumWait)
	}
}

func (w *watcher) printError(message string) {
	w.exitCode = 2
	if w.session.format == formatJSON {
		fmt.Fprintln(w.stdout, `{"watchError":`+jskit.JSONStringify(system.TerminalSafe(message))+`}`)
		return
	}
	fmt.Fprintln(w.stderr, system.StderrSafe(system.TerminalSafe(message)))
}

func (w *watcher) publish(code int) {
	switch w.session.format {
	case formatEditor:
		// An interrupted or incomplete scan must not clear previous findings.
		if w.exitCode == 2 {
			w.printError("Loadwise scan did not complete. See the task output for details.")
			return
		}
		fmt.Fprintf(w.stdout, "%s\n%s%s\n", editorScanStart, w.report, editorScanEnd)
	case formatJSON:
		if w.session.scanner && strings.TrimSpace(string(w.report)) == "" {
			return
		}
		value, err := jsv.Parse(string(w.report))
		if err != nil {
			status := "null"
			if code >= 0 {
				status = strconv.Itoa(code)
			}
			w.printError("Check exited with status " + status + " without a JSON report. See stderr for details.")
			return
		}
		fmt.Fprintln(w.stdout, jsv.MustStringify(value, 0))
	}
}

func (w *watcher) printWaiting() {
	if w.session.format == formatText {
		fmt.Fprintln(w.stdout, "-- Watching for changes. Press Ctrl+C to stop. --")
	}
}

// prepare names the files the next scan reads that the folder watch may not see.
func (w *watcher) prepare() (input []byte, err error) {
	inherited, err := w.session.inherited()
	if err != nil {
		return nil, err
	}
	w.inputs.update(slices.Concat(w.session.dependencyFiles, inherited, nextEnvDependencies(w.session.directory)))
	if w.session.input == nil {
		return nil, nil
	}
	return w.session.input()
}

func (w *watcher) scan(replacement bool) {
	if w.closing || w.worker != nil {
		return
	}
	w.dirty, w.superseded = false, false
	// Sustained edits should not cancel every scan before any report arrives.
	w.allowCompletion = replacement
	input, err := w.prepare()
	if err != nil {
		// Reading an extended tsconfig can fail before the scan. Retry on the next edit.
		w.printError(err.Error())
		w.printWaiting()
		return
	}
	w.report, w.failure = nil, ""
	worker, err := startScan(w.session.command(w.options), input)
	if err != nil {
		// There is no process to wait for; the next change tries again.
		w.printError(startFailure(err))
		w.printWaiting()
		return
	}
	w.worker = worker
	if w.session.format == formatEditor {
		w.deadline = time.After(editorTimeout)
	}
}

func (w *watcher) receive(chunk []byte) {
	if w.closing || w.superseded || w.failure != "" {
		return
	}
	switch {
	case w.session.format == formatText:
		// Never interrupt a report already being streamed to the terminal.
		w.allowCompletion = true
		_, _ = w.stdout.Write(chunk)
	case len(w.report)+len(chunk) <= maximumReportBytes:
		w.report = append(w.report, chunk...)
	default:
		w.fail("Watch report exceeded the output limit.")
		w.stopScan(true)
	}
}

func (w *watcher) forgetScan() {
	w.worker, w.stopping, w.deadline = nil, false, nil
}

// abandon ends a watch that cannot tell whether a scan's processes are gone.
func (w *watcher) abandon() {
	abandoned := w.worker
	// Its remaining output is discarded, so that it can finish.
	go func() {
		for {
			select {
			case <-abandoned.output:
			case <-abandoned.done:
				return
			}
		}
	}()
	w.forgetScan()
	message := "Watch could not confirm that the checker process tree stopped."
	if w.failure != "" {
		message = w.failure + " " + message
	}
	w.printError(message)
	if w.closing {
		w.finished = true
		return
	}
	w.close()
}

func (w *watcher) complete(result scanResult) {
	if !result.stopped {
		w.abandon()
		return
	}
	w.forgetScan()
	switch {
	case w.closing:
		w.finished = true
		return
	case w.superseded:
		w.scan(true)
		return
	}
	w.exitCode = 2
	if result.code == 0 || result.code == 1 {
		w.exitCode = result.code
	}
	if w.failure != "" {
		w.printError(w.failure)
	} else {
		w.publish(result.code)
	}
	w.printWaiting()
	if w.dirty && w.debounce == nil {
		w.rerun()
	}
}
