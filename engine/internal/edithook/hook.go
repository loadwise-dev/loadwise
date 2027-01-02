// Package edithook is the after-edit hook of AI coding agents (agent/hooks/check-edited-file.mjs): it runs the
// project's local loadwise on the files the agent just edited and answers in the agent's own format. A checker that
// fails never fails the hook.
package edithook

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/editorsetup"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	defaultTimeout = 20 * time.Second
	// maxTimeoutMs is the longest Node timer.
	maxTimeoutMs        = 1<<31 - 1
	maxHookInputBytes   = 16 * 1024 * 1024
	defaultContextBytes = 10_000
	// Cline caps hook context at 50,000 characters.
	clineContextCharacters = 50_000
	feedbackSeparator      = "\n\n"
)

// Options is what one run of the hook is given.
type Options struct {
	// Args follow the script: the agent's mode.
	Args           []string
	Cwd            string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	LookupEnv      func(string) (string, bool)
	// NodePath runs a project's Node launcher.
	NodePath string
	// PackageRoot and Executable are the installed loadwise this engine belongs to: its checkers start the engine
	// itself, without Node in between.
	PackageRoot, Executable string
	// Environment is what a checker inherits; nil is the allowed part of this process's, as child-environment.ts.
	Environment []string
	// Realpath resolves links; nil reads the disk. A test sets it to reach another drive.
	Realpath func(string) (string, error)
	// Interrupted is closed when the host asks the hook to stop.
	Interrupted <-chan struct{}
}

type hook struct {
	Options
	mutex       sync.Mutex
	diagnostics []string
	debug       bool
	interrupted atomic.Bool
	// stopping is closed once the hook is interrupted.
	stopping chan struct{}
}

func (h *hook) diagnostic(status, checker string) {
	if !h.debug {
		return
	}
	if checker != "" {
		checker += " "
	}
	h.mutex.Lock()
	defer h.mutex.Unlock()
	h.diagnostics = append(h.diagnostics, "Loadwise edit hook: "+checker+status+".\n")
}

// Run is one hook call. It always succeeds: a checker problem must not interrupt the agent's session.
func Run(options Options) {
	h := &hook{Options: options, debug: options.Getenv("LOADWISE_HOOK_DEBUG") == "1", stopping: make(chan struct{})}
	if h.Environment == nil {
		h.Environment = editorsetup.ChildEnvironment()
	}
	if h.Realpath == nil {
		h.Realpath = observed.Realpath
	}
	finished := make(chan struct{})
	defer close(finished)
	if options.Interrupted != nil {
		go func() {
			select {
			case <-options.Interrupted:
				h.interrupted.Store(true)
				close(h.stopping)
			case <-finished:
			}
		}()
	}
	func() {
		defer func() { _ = recover() }()
		h.run()
	}()
	if len(h.diagnostics) > 0 {
		_, _ = io.WriteString(h.Stderr, strings.Join(h.diagnostics, ""))
	}
}

func (h *hook) readInput() (jsv.Value, error) {
	content, err := io.ReadAll(io.LimitReader(h.Stdin, maxHookInputBytes+1))
	if err != nil || len(content) > maxHookInputBytes {
		content = nil
	}
	return jsv.Parse(system.DecodeUTF8(content))
}

// property is value?.[name]: undefined for anything that is not an object.
func property(value jsv.Value, name string) jsv.Value {
	if object, ok := value.(*jsv.Object); ok && object.Has(name) {
		return object.Get(name)
	}
	return jsv.Undefined
}

// coalesce is the ?? chain over values.
func coalesce(values ...jsv.Value) jsv.Value {
	for _, value := range values {
		if !jsv.Nullish(value) {
			return value
		}
	}
	return nil
}

// sessionCwd is input?.cwd ?? process.cwd(). A cwd that is not a string fails where Node's path functions would.
func (h *hook) sessionCwd(input jsv.Value) (string, bool) {
	switch cwd := coalesce(property(input, "cwd")).(type) {
	case nil:
		return h.Cwd, true
	case string:
		return cwd, true
	}
	return "", false
}

// resolve is path.resolve(root, file).
func resolve(root, file string) string {
	if filepath.IsAbs(file) {
		return filepath.Clean(file)
	}
	// A rooted path keeps the drive of the folder it is resolved against.
	if strings.HasPrefix(file, "/") || strings.HasPrefix(file, string(filepath.Separator)) {
		return filepath.Join(filepath.VolumeName(root), file)
	}
	return filepath.Join(root, file)
}

func (h *hook) absolute(path string) string { return resolve(h.Cwd, path) }

func (h *hook) run() {
	mode := "claude"
	if len(h.Args) > 0 {
		mode = h.Args[0]
	}
	agent, known := adapters[mode]
	if !known {
		return
	}
	input, err := h.readInput()
	if err != nil || h.yieldsToNativeHook(mode, input) {
		return
	}
	files := []string{}
	for _, value := range agent.editedFiles(input) {
		if file, ok := value.(string); ok && !slices.Contains(files, file) {
			files = append(files, file)
		}
	}
	cwd, cwdUsable := h.sessionCwd(input)
	if len(files) > 0 && cwdUsable {
		h.removeExpiredReports(cwd)
	}
	deadline := time.Now().Add(h.timeout())
	coverage, feedback := []string{}, []string{}
	var maintReports map[string]*checkerResult
	if len(files) > 1 {
		maintReports = map[string]*checkerResult{}
	}
	findingCount := 0
	for _, file := range files {
		if h.interrupted.Load() {
			return
		}
		// One unreadable or vanished file must not drop the feedback for the others in a patch.
		if !isCheckedFile(file) {
			continue
		}
		result, err := h.checkEditedFile(file, cwd, cwdUsable, deadline, maintReports)
		if err != nil {
			h.diagnostic("could not check the edited file", "")
			continue
		}
		if result == nil {
			continue
		}
		if len(result.partial) > 0 {
			coverage = append(coverage, "Loadwise feedback is incomplete for "+diagnosticData(result.relativeFile)+": "+
				strings.Join(result.partial, ", ")+" returned partial coverage. Review available findings and rerun the affected checks to inspect skipped inputs.")
		}
		if len(result.oversized) > 0 {
			coverage = append(coverage, "Loadwise feedback is incomplete for "+diagnosticData(result.relativeFile)+": "+
				strings.Join(result.oversized, ", ")+" exceeded the "+strconv.Itoa(maxOutputBytes/(1024*1024))+
				" MiB checker report limit. Rerun the relevant Loadwise check and review the complete findings.")
		}
		if len(result.findings) > 0 {
			findingCount += len(result.findings)
			feedback = append(feedback, formatFeedback(result.projectRoot, result.relativeFile, result.findings))
		}
	}
	sections := append(coverage, feedback...)
	if h.interrupted.Load() || len(sections) == 0 || !cwdUsable && !fitsContext(sections, agent.characterLimit) {
		return
	}
	context := h.hookContext(sections, agent.characterLimit, findingCount, len(coverage) > 0, cwd)
	_, _ = io.WriteString(h.Stdout, jsv.MustStringify(agent.envelope(context), 0))
}

// timeout is how long all checks of one call may take.
func (h *hook) timeout() time.Duration {
	value, set := h.LookupEnv("LOADWISE_HOOK_TIMEOUT_MS")
	if number, ok := jskit.ToNumber(value); set && ok && number == float64(int64(number)) && number > 0 && number <= maxTimeoutMs {
		return time.Duration(number) * time.Millisecond
	}
	return defaultTimeout
}

type editResult struct {
	projectRoot, relativeFile string
	findings                  []finding
	oversized, partial        []string
}

func hasNodeModules(relativePath string) bool {
	for segment := range strings.SplitSeq(relativePath, string(filepath.Separator)) {
		if segment == "node_modules" || runtime.GOOS == "windows" && strings.EqualFold(segment, "node_modules") {
			return true
		}
	}
	return false
}

func (h *hook) checkEditedFile(file, cwd string, cwdUsable bool, deadline time.Time,
	maintReports map[string]*checkerResult) (*editResult, error) {
	if !cwdUsable {
		return nil, os.ErrInvalid
	}
	suppliedRoot := h.absolute(cwd)
	suppliedFile := resolve(suppliedRoot, file)
	if hasNodeModules(relative(suppliedRoot, suppliedFile)) {
		return nil, nil
	}
	// The client can send the folder and the edited file through different spellings of one path.
	workspaceRoot, err := h.Realpath(suppliedRoot)
	if err != nil {
		return nil, err
	}
	absoluteFile, err := h.Realpath(suppliedFile)
	if err != nil {
		return nil, err
	}
	if hasNodeModules(relative(workspaceRoot, absoluteFile)) {
		return nil, nil
	}
	boundary := findProjectBoundary(workspaceRoot)
	local := findLocalBinary(filepath.Dir(absoluteFile), boundary)
	if local == nil {
		local = findHoistedBinary(boundary)
	}
	if local == nil {
		h.diagnostic("no local launcher", "")
		return nil, nil
	}
	relativeFile := relative(local.projectRoot, absoluteFile)
	if outsideRoot(relativeFile) || hasNodeModules(relativeFile) {
		return nil, nil
	}
	// A directory with a source extension would turn a single edit into a directory scan.
	info, err := observed.Lstat(absoluteFile)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	// The session can start inside migrations/ or test/. Classify from the same root as the checker.
	isSQL := jskit.ToLowerCase(extension(file)) == ".sql"
	isMigration := isSQL && isSQLMigration(absoluteFile, local.projectRoot)
	if isSQL && !isMigration && !isDockerfile(file) {
		return nil, nil
	}
	// Edits without a runnable checker must stay eligible when another hook retries them.
	if !time.Now().Before(deadline) || h.isRepeatedEdit(absoluteFile, info.Size()) {
		return nil, nil
	}
	checks := checksForEdit(file, absoluteFile, relativeFile, isMigration)
	result := h.checkFindings(local, relativeFile, deadline, checks, maintReports)
	result.projectRoot, result.relativeFile = local.projectRoot, relativeFile
	return result, nil
}
