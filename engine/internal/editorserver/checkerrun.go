package editorserver

// Runs for the language server, read as JSON: one `loadwise check` of a folder, or one checker command. Each is its own
// process of this engine, so that an edit can end it and its memory returns to the system; its report equals that of a
// fresh scan. Another install's CLI runs under Node.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/watch"
)

const (
	minEditorThreads, maxEditorThreads     = 1, 4
	minEditorMemoryMiB, maxEditorMemoryMiB = 512, 2048
	defaultCheckerTimeoutMs                = 300_000
	maxTimerMilliseconds                   = 2_147_483_647
	pipeIdle                               = 3 * time.Second
	maxOutputBytes                         = 64 * 1024 * 1024
	timeoutVariable                        = "LOADWISE_CHECKER_TIMEOUT_MS"
	checkerGroupVariable                   = "LOADWISE_CHECKER_GROUP"
)

// editorResourceEnv limits background scans so an IDE never saturates CPU or memory. Explicit values win.
func editorResourceEnv(env map[string]string, totalMemory uint64) {
	if _, set := env["GOMAXPROCS"]; !set {
		env["GOMAXPROCS"] = strconv.Itoa(max(minEditorThreads, min(maxEditorThreads, runtime.NumCPU()/2)))
	}
	if _, set := env["GOGC"]; !set {
		env["GOGC"] = "100"
	}
	if _, set := env["GOMEMLIMIT"]; !set {
		share := int(totalMemory / (1024 * 1024) / 8)
		if totalMemory == 0 {
			share = maxEditorMemoryMiB
		}
		env["GOMEMLIMIT"] = strconv.Itoa(min(maxEditorMemoryMiB, max(minEditorMemoryMiB, share))) + "MiB"
	}
}

var positiveInteger = regexp.MustCompile(`^0*[1-9]\d*$`)

func checkerTimeout(env map[string]string) int {
	raw, set := env[timeoutVariable]
	if !set {
		return defaultCheckerTimeoutMs
	}
	value := strings.TrimSpace(raw)
	if value == "0" {
		return 0
	}
	if !positiveInteger.MatchString(value) {
		return defaultCheckerTimeoutMs
	}
	number, err := strconv.ParseUint(value, 10, 64)
	if err != nil || number > maxTimerMilliseconds {
		return maxTimerMilliseconds
	}
	return int(number)
}

// scanSlot lets one editor scan run at a time; a cancelled waiter never starts.
var scanSlot = make(chan struct{}, 1)

type runResult struct {
	code           int
	exit           string
	stdout, stderr string
}

// cappedOutput collects a stream up to the limit.
type cappedOutput struct {
	mutex    sync.Mutex
	text     strings.Builder
	overflow func()
	activity func()
}

func (c *cappedOutput) Write(chunk []byte) (int, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.activity()
	if c.text.Len()+len(chunk) > maxOutputBytes {
		c.overflow()
		return len(chunk), nil
	}
	return c.text.Write(chunk)
}

func (c *cappedOutput) String() string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.text.String()
}

type editorProcess struct {
	command string
	args    []string
	cwd     string
	env     map[string]string
}

func timedOut(env map[string]string) error {
	return errors.New("Checker did not finish within " + strconv.Itoa(checkerTimeout(env)) + " ms (" + timeoutVariable + ").")
}

func runEditorProcess(ctx context.Context, process editorProcess) (*runResult, error) {
	select {
	case scanSlot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-scanSlot }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env := map[string]string{}
	for name, value := range process.env {
		env[name] = value
	}
	editorResourceEnv(env, totalMemory())
	env[checkerGroupVariable] = "1"
	command := exec.Command(process.command, process.args...)
	command.Dir = process.cwd
	for name, value := range env {
		command.Env = append(command.Env, name+"="+value)
	}
	stop := make(chan error, 1)
	fail := func(reason error) {
		select {
		case stop <- reason:
		default:
		}
	}
	// Pipes of our own: a descendant can inherit one, delaying the end of output after the checker exits.
	activity := make(chan struct{}, 1)
	collector := func() *cappedOutput {
		return &cappedOutput{overflow: func() { fail(errors.New("Checker output exceeded maximum buffer size.")) },
			activity: func() {
				select {
				case activity <- struct{}{}:
				default:
				}
			}}
	}
	stdout, stderr := collector(), collector()
	var readers []*os.File
	var drained sync.WaitGroup
	for _, output := range []struct {
		into   *cappedOutput
		target *io.Writer
	}{{stdout, &command.Stdout}, {stderr, &command.Stderr}} {
		reader, writer, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		defer writer.Close()
		*output.target = writer
		readers = append(readers, writer)
		drained.Add(1)
		go func() {
			defer drained.Done()
			_, _ = io.Copy(output.into, reader)
		}()
	}
	tree, err := watch.StartTree(command)
	if err != nil {
		return nil, err
	}
	for _, writer := range readers {
		_ = writer.Close()
	}
	lowerPriority(command.Process.Pid)
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = command.Wait()
		close(exited)
	}()
	closed := make(chan struct{})
	go func() {
		drained.Wait()
		close(closed)
	}()
	var deadline <-chan time.Time
	if limit := checkerTimeout(env); limit > 0 {
		deadline = time.After(time.Duration(limit) * time.Millisecond)
	}
	var failure error
	select {
	case <-exited:
		idle := time.NewTimer(pipeIdle)
		defer idle.Stop()
		for waiting := true; waiting; {
			select {
			case <-closed:
				waiting = false
			case <-activity:
				idle.Reset(pipeIdle)
			case <-idle.C:
				failure, waiting = errors.New("Checker exited with output pipes still open."), false
			case <-ctx.Done():
				failure, waiting = ctx.Err(), false
			case <-deadline:
				failure, waiting = timedOut(env), false
			case failure = <-stop:
				waiting = false
			}
		}
	case <-ctx.Done():
		failure = ctx.Err()
		tree.Stop(command, exited)
	case <-deadline:
		failure = timedOut(env)
		tree.Stop(command, exited)
	case failure = <-stop:
		tree.Stop(command, exited)
	}
	tree.Close()
	if failure == nil {
		select {
		case failure = <-stop:
		default:
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if failure != nil {
		return nil, failure
	}
	<-exited
	result := &runResult{code: command.ProcessState.ExitCode(), stdout: stdout.String(), stderr: strings.TrimSpace(stderr.String())}
	result.exit = strconv.Itoa(result.code)
	var exit *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exit) {
		return nil, waitErr
	}
	if result.code < 0 {
		result.exit = command.ProcessState.String()
	}
	return result, nil
}

type editorCommand struct {
	cli string
	// defaultCli is the server's own CLI. Only its checkers run in the engine; another install runs as its CLI.
	defaultCli, engine, root string
	env                      map[string]string
}

// engineArgs is the engine's command line for a CLI command line.
func engineArgs(args []string) []string {
	if args[0] == "check" {
		return args
	}
	if len(args) > 1 && args[1] == "polyglot" {
		return append([]string{args[0] + "-polyglot"}, args[2:]...)
	}
	return append([]string{"checker"}, args...)
}

func samePathName(left, right string) bool {
	first, firstErr := filepath.Abs(left)
	second, secondErr := filepath.Abs(right)
	return firstErr == nil && secondErr == nil && first == second
}

func runCliProcess(ctx context.Context, command editorCommand, args []string) (*runResult, error) {
	process := editorProcess{command: command.engine, args: engineArgs(args), cwd: command.root, env: command.env}
	if !samePathName(command.cli, command.defaultCli) {
		node := command.env["LOADWISE_NODE_PATH"]
		if node == "" {
			found, err := observed.LookPath("node")
			if err != nil {
				return nil, errors.New("Node.js is needed to run " + command.cli + " and was not found on PATH.")
			}
			node = found
		}
		process.command, process.args = node, append([]string{command.cli}, args...)
	}
	return runEditorProcess(ctx, process)
}

// requireScanExit: a scan ends with 0, 1 (findings) or 2 (incomplete); anything else left no report to trust.
func requireScanExit(result *runResult) error {
	if result.code == 0 || result.code == 1 || result.code == 2 {
		return nil
	}
	if result.stderr != "" {
		return errors.New(result.stderr)
	}
	return errors.New("Checker exited with " + result.exit)
}

const invalidReport = "Checker returned an invalid findings report."

func findingsList(value any) ([]*finding, bool) {
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	findings := make([]*finding, 0, len(items))
	for _, item := range items {
		raw, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		_, hasRule := raw["ruleId"].(string)
		_, hasMessage := raw["message"].(string)
		if !hasRule || !hasMessage {
			return nil, false
		}
		findings = append(findings, &finding{raw: raw})
	}
	return findings, true
}

// readReport reads a scan's JSON, preferring what the checker said over how its output failed to parse.
func readReport(result *runResult) (map[string]any, error) {
	var report any
	err := json.Unmarshal([]byte(result.stdout), &report)
	object, ok := report.(map[string]any)
	if err == nil && ok {
		return object, nil
	}
	if result.stderr != "" {
		return nil, errors.New(result.stderr)
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New(invalidReport)
}

func reportError(result *runResult) error {
	if result.stderr != "" {
		return errors.New(result.stderr)
	}
	return errors.New(invalidReport)
}

// readFindings is one checker's command on the folder, such as `perf -p tsconfig.json`.
func readFindings(ctx context.Context, command editorCommand, args []string) ([]*finding, string, error) {
	result, err := runCliProcess(ctx, command, append(slices.Clone(args), "--json"))
	if err != nil {
		return nil, "", err
	}
	if err := requireScanExit(result); err != nil {
		return nil, "", err
	}
	report, err := readReport(result)
	if err != nil {
		return nil, "", err
	}
	findings, ok := findingsList(report["findings"])
	if !ok {
		return nil, "", reportError(result)
	}
	note := ""
	if result.code == 2 {
		if note = result.stderr; note == "" {
			note = "The checker reported incomplete coverage."
		}
	}
	return findings, note, nil
}

var reportNames = map[string]string{"perf": "performance", "rel": "reliability", "maint": "maintainability", "sec": "security", "a11y": "accessibility"}

const noSourceConfigReason = "no-source-config"

// checkerOutcome is one checker's part of a check: no findings when it did not apply or left no report.
type checkerOutcome struct {
	checker             string
	findings            []*finding
	reported            bool
	incomplete          bool
	missingSourceConfig bool
}

func outcomeOf(report map[string]any, checker string) (checkerOutcome, error) {
	key := reportNames[checker]
	entry, present := report[key]
	all, _ := report["_coverage"].(map[string]any)
	coverage, hasCoverage := all[key].(map[string]any)
	outcome := checkerOutcome{checker: checker}
	// No checker started when the source configuration was missing, so there is no exit code.
	if present && entry == nil && hasCoverage && coverage["reason"] == noSourceConfigReason {
		outcome.incomplete, outcome.missingSourceConfig = true, true
		return outcome, nil
	}
	// A checker can return markup findings while skipping scripts, without an exit code.
	_, exited := coverage["exitCode"].(float64)
	outcome.incomplete = hasCoverage && (coverage["status"] == "incomplete" || exited)
	if present && entry == nil {
		return outcome, nil
	}
	section, _ := entry.(map[string]any)
	findings, ok := findingsList(section["findings"])
	if !ok {
		return outcome, errors.New(invalidReport)
	}
	outcome.findings, outcome.reported = findings, true
	return outcome, nil
}

// runFolderCheck is one `loadwise check` of the folder for the chosen checkers.
func runFolderCheck(ctx context.Context, command editorCommand, checkers []string) (outcomes []checkerOutcome, notes string, legacyIncomplete bool, err error) {
	result, err := runCliProcess(ctx, command, []string{"check", ".", "--only", strings.Join(checkers, ","), "--json"})
	if err != nil {
		return nil, "", false, err
	}
	if err := requireScanExit(result); err != nil {
		return nil, "", false, err
	}
	report, err := readReport(result)
	if err != nil {
		return nil, "", false, err
	}
	for _, checker := range checkers {
		outcome, err := outcomeOf(report, checker)
		if err != nil {
			return nil, "", false, reportError(result)
		}
		outcomes = append(outcomes, outcome)
	}
	// Project CLIs before 0.7 signalled incomplete coverage only through the combined exit code.
	_, hasCoverage := report["_coverage"].(map[string]any)
	return outcomes, result.stderr, result.code == 2 && !hasCoverage, nil
}

// childEnvironment is the server's environment as a scan gets it.
func scanEnvironment(overrides map[string]string) map[string]string {
	environment := map[string]string{}
	inherited := system.ChildEnvironment(nil)
	for _, name := range inherited.Keys() {
		environment[name], _ = inherited.Get(name)
	}
	for name, value := range overrides {
		environment[name] = value
	}
	return environment
}
