package edithook

// Running the checkers of one edited file within the hook's deadline.

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	concurrentCheckers     = 2
	windowsTreeKillTimeout = 500 * time.Millisecond
)

// maxOutputBytes is the largest checker report that is read.
var maxOutputBytes = 16 * 1024 * 1024

type checkerResult struct {
	findings            []finding
	byFile              map[string][]finding
	reported            bool
	cannotReuseWorker   bool
	outputLimitExceeded bool
	partial             bool
}

// engineArguments is the engine command the launcher starts for a checker.
func engineArguments(args []string) []string {
	switch {
	case len(args) > 1 && args[1] == "polyglot":
		return append([]string{args[0] + "-polyglot"}, args[2:]...)
	case args[0] == "rel" && len(args) > 1 && args[1] == "migrations":
		return append([]string{"migrations"}, args[2:]...)
	case args[0] == "sec" && len(args) > 1 && args[1] == "dockerfile":
		return append([]string{"dockerfile"}, args[2:]...)
	}
	return append([]string{"checker"}, args...)
}

// ownPackage reports whether binary is the launcher of the package this engine belongs to.
func (h *hook) ownPackage(binary string) bool {
	if h.PackageRoot == "" || h.Executable == "" {
		return false
	}
	found, err := observed.Stat(binary)
	if err != nil {
		return false
	}
	for _, entry := range []string{"dist/bin/loadwise.js", "bin/loadwise.js"} {
		own, err := observed.Stat(filepath.Join(h.PackageRoot, filepath.FromSlash(entry)))
		if err == nil && os.SameFile(found, own) {
			return true
		}
	}
	return false
}

// crashReports reports whether the run opted in; the Node launcher sends the report, so it has to run.
func (h *hook) crashReports() bool {
	choice := h.Getenv("LOADWISE_CRASH_REPORTS")
	if choice == "1" || choice == "true" {
		return true
	}
	return choice != "0" && choice != "false" && h.Getenv("LOADWISE_SENTRY_DSN") != ""
}

func (h *hook) command(binary string, args []string) *exec.Cmd {
	environment := h.Environment
	var command *exec.Cmd
	if h.ownPackage(binary) && !h.crashReports() {
		command = exec.Command(h.Executable, engineArguments(args)...)
		environment = append(slices.Clone(environment), "LOADWISE_PACKAGE_ROOT="+h.PackageRoot)
	} else if javaScriptFile.MatchString(binary) || nodeLauncher(binary) {
		command = exec.Command(h.NodePath, append([]string{binary}, args...)...)
	} else {
		command = exec.Command(binary, args...)
	}
	command.Env = environment
	return command
}

// stopChecker ends the checker and what it started, and reports whether all of it is known to have stopped.
func (h *hook) stopChecker(command *exec.Cmd, exited <-chan struct{}, cleanupTimeout time.Duration) bool {
	if runtime.GOOS != "windows" {
		return killGroup(command.Process)
	}
	select {
	case <-exited:
		return false
	default:
	}
	systemRoot := h.Getenv("SystemRoot")
	if cleanupTimeout == 0 || systemRoot == "" || !filepath.IsAbs(systemRoot) {
		_ = command.Process.Kill()
		return false
	}
	kill := exec.Command(filepath.Join(systemRoot, "System32", "taskkill.exe"), "/PID", strconv.Itoa(command.Process.Pid), "/T", "/F")
	kill.Env = h.Environment
	hideWindow(kill)
	stopped := false
	if kill.Start() == nil {
		limit := time.AfterFunc(cleanupTimeout, func() { _ = kill.Process.Kill() })
		stopped = kill.Wait() == nil
		limit.Stop()
	}
	_ = command.Process.Kill()
	return stopped
}

// checkerBudget is one checker's share of the time left.
type checkerBudget struct {
	deadline         time.Time
	wavesRemaining   int
	hasPendingChecks func() bool
}

type checkerOutput struct {
	mutex    sync.Mutex
	content  bytes.Buffer
	size     int
	overflow chan struct{}
}

func (output *checkerOutput) Write(chunk []byte) (int, error) {
	output.mutex.Lock()
	defer output.mutex.Unlock()
	if output.size > maxOutputBytes {
		return len(chunk), nil
	}
	output.size += len(chunk)
	if output.size > maxOutputBytes {
		close(output.overflow)
	} else {
		output.content.Write(chunk)
	}
	return len(chunk), nil
}

func (h *hook) runLoadwise(binary string, args []string, cwd string, budget checkerBudget) *checkerResult {
	remaining := time.Until(budget.deadline)
	checker := args[0]
	if remaining <= 0 {
		h.diagnostic("did not start before the deadline", checker)
		return &checkerResult{cannotReuseWorker: true}
	}
	share := (remaining + time.Duration(budget.wavesRemaining) - 1) / time.Duration(budget.wavesRemaining)
	var cleanupTimeout time.Duration
	if runtime.GOOS == "windows" {
		cleanupTimeout = min(windowsTreeKillTimeout, share/4)
	}
	failed := func() *checkerResult {
		h.diagnostic("could not start", checker)
		return &checkerResult{}
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return failed()
	}
	defer reader.Close()
	command := h.command(binary, args)
	command.Dir = cwd
	command.Stdout = writer
	isolate(command)
	err = command.Start()
	writer.Close()
	if err != nil {
		return failed()
	}
	tie(command.Process)
	output := &checkerOutput{overflow: make(chan struct{})}
	drained, exited := make(chan struct{}), make(chan struct{})
	go func() {
		_, _ = io.Copy(output, reader)
		close(drained)
	}()
	go func() {
		_ = command.Wait()
		close(exited)
	}()
	cancelled := false
	canReuseWorker := true
	cancel := func(status string) {
		if cancelled {
			return
		}
		cancelled = true
		h.diagnostic(status, checker)
		canReuseWorker = h.stopChecker(command, exited, cleanupTimeout)
		reader.Close()
	}
	timer := time.NewTimer(share - cleanupTimeout)
	defer timer.Stop()
	extended := false
	// close is the exit of the process together with the end of its output.
	waitingExit, waitingDrain := exited, drained
	overflow, stopping := output.overflow, h.stopping
	for waitingExit != nil || waitingDrain != nil {
		select {
		case <-waitingExit:
			waitingExit = nil
		case <-waitingDrain:
			waitingDrain = nil
		case <-overflow:
			overflow = nil
			cancel("returned invalid output (size limit)")
		case <-stopping:
			stopping = nil
			cancel("was interrupted")
		case <-timer.C:
			// Reserve time while other checks are waiting. Once they have started, finish using the shared deadline.
			rest := time.Until(budget.deadline) - cleanupTimeout
			if !extended && !budget.hasPendingChecks() && rest > 0 {
				extended = true
				timer.Reset(rest)
				continue
			}
			cancel("timed out")
		}
	}
	<-exited
	output.mutex.Lock()
	defer output.mutex.Unlock()
	code := command.ProcessState.ExitCode()
	result := &checkerResult{cannotReuseWorker: !canReuseWorker, outputLimitExceeded: output.size > maxOutputBytes}
	if cancelled {
		return result
	}
	if code < 0 {
		h.diagnostic("could not finish", checker)
		return result
	}
	report, ok := parseCheckerReport(output.content.Bytes())
	if !ok {
		h.diagnostic("returned invalid output", checker)
		return result
	}
	result.reported, result.findings = true, report.findings
	result.partial = code != 0 && code != 1
	if result.partial {
		h.diagnostic("returned incomplete coverage", checker)
	} else if code == 0 && report.provesCleanFile(checker) {
		h.diagnostic("completed clean scan", checker)
	}
	return result
}

type checkerReport struct {
	findings []finding
	object   *jsv.Object
}

func parseCheckerReport(content []byte) (checkerReport, bool) {
	value, err := jsv.Parse(system.DecodeUTF8(content))
	object, ok := value.(*jsv.Object)
	if err != nil || !ok {
		return checkerReport{}, false
	}
	list, ok := object.Array("findings")
	if !ok {
		return checkerReport{}, false
	}
	findings := []finding{}
	for _, item := range list {
		findings = append(findings, finding{value: item})
	}
	return checkerReport{findings, object}, true
}

// Maintainability scans changed files as a group, so its count cannot identify the edited file.
func (report checkerReport) provesCleanFile(checker string) bool {
	scanned, _ := report.object.Number("scannedFiles")
	if checker == "maint" || len(report.findings) != 0 || scanned != 1 {
		return false
	}
	if !report.object.Has("skippedFiles") {
		return true
	}
	skipped := report.object.Get("skippedFiles")
	list, isList := skipped.([]any)
	return skipped == float64(0) || isList && len(list) == 0
}

// fileKey names one file however it is spelled; "" for a finding without a file.
func fileKey(projectRoot string, file jsv.Value) string {
	path, ok := file.(string)
	if !ok {
		return ""
	}
	resolved := resolve(projectRoot, path)
	if runtime.GOOS == "windows" {
		return jskit.ToLowerCase(resolved)
	}
	return resolved
}

func findingsFor(result *checkerResult, projectRoot, relativeFile, checkerCommand string) []finding {
	if !result.reported {
		return nil
	}
	target := fileKey(projectRoot, relativeFile)
	candidates := result.findings
	if result.byFile != nil {
		candidates = result.byFile[target]
	}
	found := []finding{}
	for _, candidate := range candidates {
		if fileKey(projectRoot, property(candidate.value, "file")) == target {
			found = append(found, finding{candidate.value, checkerCommand})
		}
	}
	return found
}

func (h *hook) checkFindings(local *localLoadwise, relativeFile string, deadline time.Time, checks []check,
	maintReports map[string]*checkerResult) *editResult {
	reports := make([][]finding, len(checks))
	oversized, partial := make([]string, len(checks)), make([]string, len(checks))
	record := func(index int, result *checkerResult) {
		reports[index] = findingsFor(result, local.projectRoot, relativeFile, checks[index].fixCommand)
		if result.outputLimitExceeded {
			oversized[index] = checks[index].args[0]
		}
		if result.partial {
			partial[index] = checks[index].args[0]
		}
	}
	// Edited files run one after another. Reuse the project-wide result without reserving another checker slot.
	scheduled := []int{}
	cached := maintReports[local.projectRoot]
	for index, check := range checks {
		if check.args[0] == "maint" && cached != nil {
			record(index, cached)
		} else {
			scheduled = append(scheduled, index)
		}
	}
	workers := min(concurrentCheckers, len(scheduled))
	var mutex sync.Mutex
	started, finished := 0, 0
	hasPendingChecks := func() bool {
		mutex.Lock()
		defer mutex.Unlock()
		return started < len(scheduled)
	}
	var waiting sync.WaitGroup
	for range workers {
		waiting.Go(func() {
			for !h.interrupted.Load() {
				mutex.Lock()
				if started >= len(scheduled) {
					mutex.Unlock()
					return
				}
				index := scheduled[started]
				// Count checks still running on other workers too, so a check starting beside them gets only its wave's share.
				waves := (len(scheduled) - finished + workers - 1) / workers
				started++
				mutex.Unlock()
				args := checks[index].args
				result := h.runLoadwise(local.binary, append(slices.Clone(args), "--json"), local.projectRoot,
					checkerBudget{deadline, waves, hasPendingChecks})
				mutex.Lock()
				finished++
				if args[0] == "maint" && maintReports != nil {
					// A patch can touch many files. Resolve each project-wide finding only once.
					if result.reported {
						result.byFile = findingsByFile(local.projectRoot, result.findings)
					}
					maintReports[local.projectRoot] = result
				}
				record(index, result)
				mutex.Unlock()
				// An unconfirmed polyglot stop can leave its native scanner active.
				if result.cannotReuseWorker && len(args) > 1 && args[1] == "polyglot" {
					return
				}
			}
		})
	}
	waiting.Wait()
	result := &editResult{}
	if h.interrupted.Load() {
		return result
	}
	result.findings = slices.Concat(reports...)
	result.oversized, result.partial = distinct(oversized), distinct(partial)
	return result
}

func findingsByFile(projectRoot string, findings []finding) map[string][]finding {
	byFile := map[string][]finding{}
	for _, found := range findings {
		key := fileKey(projectRoot, property(found.value, "file"))
		byFile[key] = append(byFile[key], found)
	}
	return byFile
}

func distinct(values []string) []string {
	found := []string{}
	for _, value := range values {
		if value != "" && !slices.Contains(found, value) {
			found = append(found, value)
		}
	}
	return found
}
