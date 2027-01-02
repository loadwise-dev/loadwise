package tui

// The Fixer of the command: every batch is one whole run of `loadwise fix` in this process, with its rescan, approval,
// scope, checks and history. The run asks before it writes, and only the edits the user was shown are let through.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

const (
	staleSelection = "The selected safe fixes changed. Rescan and review them before applying."
	staleFix       = "The fix changed since it was shown. Rescan and review it before applying."
)

var errStopped = errors.New("The fix was stopped before any file changed.")

func findingID(finding *jsv.Object) string {
	if number, ok := finding.Get("id").(float64); ok {
		return formatNumber(number)
	}
	return stringField(finding, "id")
}

// approved are the findings of one batch.
func approved(targets []*Finding, batch fixBatch) []*jsv.Object {
	findings := []*jsv.Object{}
	for _, target := range targets {
		if target.CheckerShort == batch.checker && slices.Contains(batch.ids, target.ID) {
			findings = append(findings, target.raw)
		}
	}
	return findings
}

// onlySafe is requireSafeTuiFixes of fix-scan.ts: a bulk apply takes no fix that needs review.
func onlySafe(findings []*jsv.Object) bool {
	return !slices.ContainsFunc(findings, func(finding *jsv.Object) bool {
		generated, changes := parsedFix(finding.Get("fix"))
		if generated == nil || changes == 0 {
			return true
		}
		if fixable, ok := finding.Get("fixable").(bool); ok && !fixable {
			return true
		}
		review, _ := generated.Bool("requiresReview")
		explicit, _ := generated.Bool("requiresExplicitSelection")
		return stringField(generated, "safety") != safetySafe || review || explicit
	})
}

// editText is one change of a fix, with its file as a key that two spellings of one path share.
type editText struct {
	file          string
	line          int
	before, after string
	create        bool
}

func editsOf(finding *jsv.Object, resolve func(string) string) []editText {
	generated := finding.Object("fix")
	if generated == nil {
		return nil
	}
	items, _ := generated.Array("changes")
	edits := []editText{}
	for _, item := range items {
		change, ok := item.(*jsv.Object)
		if !ok {
			return nil
		}
		line, _ := change.Int("line")
		file := resolve(change.Str("file"))
		if real, err := fixwrite.RealTarget(file); err == nil {
			file = real
		}
		edits = append(edits, editText{file: system.FileKey(file), line: line, before: change.Str("before"),
			after: change.Str("after"), create: jsv.Truthy(change.Get("create"))})
	}
	return edits
}

// comparison holds what a run proposes against what was on screen.
type comparison struct {
	shown                  map[string]*jsv.Object
	shownPath, proposePath func(string) string
	together               map[string]together
}

func (c comparison) coversAll(ids []string) bool {
	return !slices.ContainsFunc(ids, func(id string) bool { return c.shown[id] == nil })
}

// sharedRemoval is true when the run made one edit of several removals from one list, and that edit is exactly the
// removals the user was shown.
func (c comparison) sharedRemoval(proposed editText, rule string, approvals []*jsv.Object) (bool, error) {
	afters := []string{}
	for _, finding := range approvals {
		if !slices.Equal(editsOf(finding, c.proposePath), []editText{proposed}) {
			continue
		}
		shown := editsOf(c.shown[findingID(finding)], c.shownPath)
		if finding.Str("ruleId") != rule || len(shown) != 1 || shown[0].file != proposed.file ||
			shown[0].line != proposed.line || shown[0].before != proposed.before {
			return false, nil
		}
		afters = append(afters, shown[0].after)
	}
	if len(afters) < 2 || rule != "unused-import" && rule != "unused-export" {
		return false, nil
	}
	after, found, err := syntaxops.CombineBindings(rule, proposed.before, afters)
	return found && after == proposed.after, err
}

// matches is true when the run would apply exactly the fixes on screen: each of them, and no other edit.
func (c comparison) matches(approvals []*jsv.Object) (bool, error) {
	if len(approvals) != len(c.shown) {
		return false, nil
	}
	seen := map[string]bool{}
	for _, finding := range approvals {
		id := findingID(finding)
		shown := c.shown[id]
		if shown == nil || seen[id] || shown.Str("ruleId") != finding.Str("ruleId") {
			return false, nil
		}
		seen[id] = true
		proposed, visible := editsOf(finding, c.proposePath), editsOf(shown, c.shownPath)
		if len(proposed) == 0 {
			return false, nil
		}
		// Applying every removal of a statement must write exactly the edit previewed for them together.
		if preview, ok := c.together[id]; ok && c.coversAll(preview.ids) {
			if !slices.Equal(proposed, editsOf(jsv.NewObject(jsv.Member{Key: "fix", Value: preview.proposed}), c.proposePath)) {
				return false, nil
			}
			continue
		}
		if slices.Equal(proposed, visible) {
			continue
		}
		if len(proposed) != 1 {
			return false, nil
		}
		if shared, err := c.sharedRemoval(proposed[0], finding.Str("ruleId"), approvals); err != nil || !shared {
			return false, err
		}
	}
	return true, nil
}

type runFixer struct {
	cwd, packageRoot string
	// node runs the project's Prettier over the edited lines.
	node    string
	project ProjectOptions
	// notes takes what the runs warn about.
	notes *noteLog
}

// runProcess is a batch being applied. Stopping it keeps it from writing; a write that has begun is finished.
type runProcess struct {
	done   chan struct{}
	result Result

	mutex            sync.Mutex
	stopped, writing bool
}

func (p *runProcess) Wait() Result {
	<-p.done
	return p.result
}

func (p *runProcess) Stop() {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.stopped = true
}

func (p *runProcess) isWriting() bool {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	return p.writing
}

// stillWanted refuses a run the user has left.
func (p *runProcess) stillWanted() error {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if p.stopped {
		return errStopped
	}
	return nil
}

func (p *runProcess) startWriting() error {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if p.stopped {
		return errStopped
	}
	p.writing = true
	return nil
}

// Start runs one batch. Only one runs at a time: the safe-only rule reaches the run through the environment.
func (fixer runFixer) Start(request FixRequest) Process {
	process := &runProcess{done: make(chan struct{})}
	go func() {
		defer close(process.done)
		// The screens stay up after a failure here, so that they can restore the terminal and show it.
		defer func() {
			if panicked := recover(); panicked != nil {
				process.result = Result{Code: firstFailureExitCode, Stderr: fmt.Sprint(panicked)}
			}
		}()
		process.result = fixer.run(request, process)
	}()
	return process
}

func (fixer runFixer) confirm(request FixRequest) func([]*jsv.Object) error {
	return func(approvals []*jsv.Object) error {
		shown := map[string]*jsv.Object{}
		for _, finding := range request.Findings {
			shown[findingID(finding)] = finding
		}
		directory := fixer.project.Directory
		same, err := comparison{
			shown:       shown,
			together:    request.Together,
			shownPath:   func(file string) string { return resolveFindingPath(directory, file, fixer.cwd) },
			proposePath: func(file string) string { return fixwrite.Resolve(directory, file) },
		}.matches(approvals)
		switch {
		case err != nil:
			return err
		case request.SafeOnly && (!same || !onlySafe(approvals)):
			return errors.New(staleSelection)
		case !same:
			return errors.New(staleFix)
		}
		return nil
	}
}

// setSafeOnly tells the run that a named id approves nothing beyond a safe fix, and returns how to undo that.
func setSafeOnly(safeOnly bool) (restore func()) {
	previous, was := os.LookupEnv(safeOnlyVariable)
	if safeOnly {
		_ = os.Setenv(safeOnlyVariable, "1")
	} else {
		_ = os.Unsetenv(safeOnlyVariable)
	}
	return func() {
		if was {
			_ = os.Setenv(safeOnlyVariable, previous)
		} else {
			_ = os.Unsetenv(safeOnlyVariable)
		}
	}
}

func (fixer runFixer) run(request FixRequest, process *runProcess) Result {
	if len(request.Findings) == 0 || len(request.Findings) != len(request.IDs) {
		return Result{Code: firstFailureExitCode, Stderr: staleSelection}
	}
	defer setSafeOnly(request.SafeOnly)()
	var stdout, stderr strings.Builder
	session := fix.NewSession(fixer.cwd, fixer.packageRoot, fixer.node)
	session.Stdin, session.StdinTTY, session.StdoutTTY = nil, false, false
	session.Stdout, session.Stderr = &stdout, &stderr
	confirm := fixer.confirm(request)
	session.Confirm = func(approvals []*jsv.Object) error {
		if err := process.stillWanted(); err != nil {
			return err
		}
		return confirm(approvals)
	}
	session.BeforeWrite = process.startWriting
	code, err := fix.Run(session, buildFixArgs(request.Checker, request.IDs, fixer.project))
	fixer.notes.add(stderr.String())
	if err == nil {
		return Result{Code: code, Stdout: stdout.String(), Stderr: stderr.String()}
	}
	return failedFixResult(err, stdout.String())
}

func failedFixResult(err error, stdout string) Result {
	failure, known := errors.AsType[*lwconfig.Error](err)
	if !known {
		failure = &lwconfig.Error{Message: err.Error()}
	}
	// A refused selection can emit a complete JSON report before returning a usage error.
	if !failure.Usage {
		stdout = ""
	}
	// The notes before the failure are not its reason.
	return Result{Code: lwconfig.InvalidInputCode, Stdout: stdout, Stderr: failure.Stderr()}
}
