// Package checkrun is `loadwise check` in one Go process: it plans the check (internal/plan), answers every engine
// request of every checker in one engine.Session, finishes each checker's report (internal/finish) and prints the
// combined report, byte for byte what the Node CLI prints with the Go engine.
//
// A part that fails inside Loadwise is left out of the report and named (internal_failure.go).
package checkrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler"
)

// Options are the inputs of one `loadwise check`.
type Options struct {
	Cwd string
	// Argv follows `loadwise`: "check" and its arguments.
	Argv []string
	// Getenv reads the environment; nil reads the process environment.
	Getenv      func(string) string
	PackageRoot string
	// StdoutTTY and StderrTTY say whether the streams are terminals (process.stdout.isTTY).
	StdoutTTY, StderrTTY bool
	// StdoutColumns is process.stdout.columns when stdout is a terminal (0 uses the default width).
	StdoutColumns int
	// Functions optionally shares function facts across the check's programs.
	Functions *functioncache.Index `json:"-"`
	// reuseSession is set only for a read-only second pass of the same check.
	reuseSession *engine.Session
	// Only tests set these, to fail a part of a run: answers changes what the engine answers, finishing runs before a
	// checker's report is finished.
	answers   func(*protocol.Request, []*protocol.Reply) []*protocol.Reply
	finishing func(checker string)
}

// Result is what the check prints and its exit status.
type Result struct {
	Stdout  string
	Stderr  string
	Code    int
	Timings Timings
	// Launcher is what the Node launcher does after printing.
	Launcher LauncherRequest
}

// Timings are where the check spent its time.
type Timings struct {
	// Plan is plan.Build with the engine scans it ran; Maint and Programs are the engine time within it.
	Plan     plan.PlanTimings
	Scans    time.Duration
	Maint    time.Duration
	Programs time.Duration
	Finish   time.Duration
	// Finishes are the checkers' finish times, concurrent within Finish, as "<pillars> <duration>".
	Finishes []string
	Total    time.Duration
	// Work is the engine session's counters and program phases, which the CPU gate reads.
	Work protocol.Timings
}

func (timings Timings) String() string {
	return fmt.Sprintf("scans %v (maint %v, programs %v), finish %v (%s), total %v; plan: %v",
		timings.Scans, timings.Maint, timings.Programs, timings.Finish, strings.Join(timings.Finishes, ", "),
		timings.Total, timings.Plan)
}

// Context is what the stages of one check share.
type Context struct {
	Options Options
	Plan    *plan.Plan
	Session *engine.Session
	// Env is the finisher's environment over the session's files.
	Env *finish.Env
	// Getenv is Options.Getenv, or os.Getenv.
	Getenv func(string) string
	// childFinishes is how long each of Plan.Children took to finish.
	childFinishes []time.Duration
	// check is Plan.Check, known before the plan is built.
	check *lwconfig.CheckOptions
	// maintRuns are the maint children finishing while the plan builds, by scan.
	maintRuns sync.Map
	// dependencyLookups are the --online lookups under way, by folder.
	dependencyLookups sync.Map
	lookupContext     context.Context
	// deadline and expired are the opt-in time limit of the check.
	deadline <-chan time.Time
	expired  func() error
	// folderFacts is the last checkFolder answer, since fixFacts asks it twice about the checked folder.
	folderFacts *checkedFolder
	// standalone is set when the run is a standalone checker's, such as `loadwise perf`.
	standalone *standaloneRun
	// defective is set when a part of the run failed inside Loadwise.
	defective atomic.Bool
	// crashed is set when a checker failed unexpectedly in a run that reports crashes.
	crashed atomic.Bool
	// baselineChecked is set once a checker ran its baseline step.
	baselineChecked atomic.Bool
	// report is the structured report, which --review saves.
	report *jsv.Object
}

// maintFinish is a maint child finishing in the background.
type maintFinish struct {
	done chan struct{}
	run  *text.ChildRun
	err  error
}

// startMaint finishes a maint child as soon as its scan ends, beside the scans still running; plan.Options.StartMaint.
func (c *Context) startMaint(child plan.Child) {
	// A changed-lines finish filters by the plan's line ranges, which exist only once the plan is done.
	if values := c.check.Values; values.Staged || values.ChangedSince != nil {
		return
	}
	finishing := &maintFinish{done: make(chan struct{})}
	c.maintRuns.Store(child.Maint, finishing)
	go func() {
		defer close(finishing.done)
		finishing.err = c.guard(func() (err error) {
			finishing.run, err = c.maintRun(&child)
			return err
		})
		if finishing.err != nil && !endsTheCheck(finishing.err) {
			var runs map[string]*text.ChildRun
			if runs, finishing.err = c.failedChild([]string{"maint"}, child.Notes, childFailureOf(finishing.err)); finishing.err == nil {
				finishing.run = runs["maint"]
			}
		}
	}()
}

// Run runs `loadwise check` as Options describe. A *plan.Error is a check that ends before any checker runs, with Node's message and exit code.
func Run(options Options) (*Result, error) {
	started := time.Now()
	argv, internal, err := takeInternalFlags(options.Argv)
	if err != nil {
		return nil, err
	}
	options.Argv = argv
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if lwconfig.HelpRequested(options.Argv, getenv) {
		return &Result{Stdout: checkUsage + "\n"}, nil
	}
	// Only the timeouts of this check count.
	system.TakeGitTimeouts()
	var asked *lwconfig.CheckOptions
	scanned, err := scanCheck(options, func(check *lwconfig.CheckOptions) error {
		asked = check
		return internal.apply(check)
	})
	if errors.Is(err, errInSequence) {
		scanned, err = scanInSequence(options, asked.Selected, internal.apply)
	}
	if err != nil {
		return nil, err
	}
	context, runs := scanned.context, scanned.runs
	scanned.notices.add(context.Env.Dismissals)
	context.failRunsOfTimedOutGit(runs)
	if internal.runs {
		if notices := scanned.notices.String(); notices != "" {
			context.Plan.Notes = append(context.Plan.Notes, strings.Split(strings.TrimSuffix(notices, "\n"), "\n")...)
		}
		return context.runsResult(runs)
	}
	var dismissals *dismissalReport
	// undismissed says why the dismissals were not checked, when that failed inside Loadwise.
	undismissed := ""
	if context.check.Values.ReportUnusedDismissals {
		err = context.guard(func() (err error) {
			dismissals, err = context.scanUnusedDismissals()
			return err
		})
		var aborted *abortedCheck
		if errors.As(err, &aborted) {
			aborted.stderr = scanned.notices.String() + aborted.stderr
			return context.abortedResult(runs, aborted)
		}
		if err != nil {
			dismissals = nil
			undismissed = text.TerminalSafe("Unused dismissals were not checked: "+err.Error()) + "\n" + context.contained()
		}
	}
	if dismissals != nil {
		scanned.notices.warnings = append(scanned.notices.warnings, dismissals.warnings...)
	}
	context.failRunsOfTimedOutGit(runs)
	notices := scanned.notices.String()
	result, err := context.checkOutput(runs, dismissals)
	var aborted *abortedCheck
	if errors.As(err, &aborted) {
		return &Result{Stdout: aborted.stdout, Stderr: notices + aborted.stderr, Code: invalidInputCode}, nil
	}
	if err != nil {
		return nil, err
	}
	if undismissed != "" {
		result.Stderr, result.Code = result.Stderr+undismissed, invalidInputCode
		result.Launcher.CrashReport = context.crashed.Load()
	}
	if notice := scanned.verdicts.Announcement(); notice != "" {
		result.Stderr = notice + result.Stderr
	}
	result.Stderr = notices + result.Stderr
	built := context.Plan
	result.Timings = Timings{
		Plan:     built.Timings,
		Scans:    scanned.finished.Sub(started),
		Maint:    scanned.maintTime,
		Programs: scanned.programTime,
		Finish:   time.Since(scanned.finished),
		Total:    time.Since(started),
		Work:     context.Session.Work(),
	}
	for index, child := range built.Children {
		if len(child.Argv) > 0 && child.NotApplicable == "" {
			result.Timings.Finishes = append(result.Timings.Finishes,
				fmt.Sprintf("%s %v", strings.Join(child.Pillars, "+"), context.childFinishes[index].Round(time.Millisecond)))
		}
	}
	return result, nil
}

// checkScan is the checkers' finished runs, with what reporting them needs.
type checkScan struct {
	context                *Context
	runs                   []*text.ChildRun
	verdicts               *verdictGuard
	notices                dismissalNotices
	finished               time.Time
	maintTime, programTime time.Duration
}

// scanCheck plans the check and runs every checker (scanCheck of check.ts). adjust, when set, changes the parsed
// command line before anything is planned.
func scanCheck(options Options, adjust func(*lwconfig.CheckOptions) error) (*checkScan, error) {
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	setup := newScanContext(options, getenv)
	// Planning can start helpers before a timeout or an error stops the check.
	lookupContext, stopLookups := context.WithCancel(context.Background())
	defer stopLookups()
	setup.context.lookupContext = lookupContext
	parse, stopParsers := withParserLifetime(polyglotAnalyzer(options.PackageRoot))
	defer stopParsers()
	context, session, verdicts := setup.context, setup.context.Session, setup.verdicts
	type planned struct {
		plan *plan.Plan
		err  error
	}
	building := make(chan planned, 1)
	context.deadline, context.expired = deadline(options, getenv)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				plan.DebugDetails(getenv)
				building <- planned{err: fmt.Errorf("%v", recovered)}
			}
		}()
		built, err := plan.Options{PackageRoot: options.PackageRoot, Engine: setup.engine, FS: session.FS(),
			ShareDirectories: func(directories *files.Directories) { session.ShareDirectories(directories) },
			Polyglot:         parse, HoldPolyglot: session.HoldPolyglot,
			Admit: func(check *lwconfig.CheckOptions) error {
				if adjust != nil {
					if err := adjust(check); err != nil {
						return err
					}
				}
				context.check = check
				if check.Baseline.WriteBaseline != nil && len(check.Selected) > 1 {
					return errInSequence
				}
				context.startDismissals(check.Directory)
				return nil
			},
			StartSchemaScan: context.startSourceExtras,
			StartMaint:      context.startMaint,
			AstroDocument:   astrocompiler.ParseDocument,
		}.Build(options.Cwd, options.Argv, getenv)
		building <- planned{built, err}
	}()
	select {
	case result := <-building:
		var failure *plan.Error
		// An error Node does not expect gets the hint about crash reports, or is one when the run opted in.
		if errors.As(result.err, &failure) {
			unexpected := failure.Printed == "" && systemError.MatchString(failure.Message) && !isExpectedCheckerError(failure.Message)
			if unexpected {
				failure.Printed = text.TerminalSafe(failure.Message) + "\n" + unexpectedErrorNote + "\n"
			}
			if strings.Count(failure.Stderr(), "\n") > 1 && reportsCrashes(options.Argv, getenv) {
				failure.Printed, failure.Crash = text.TerminalSafe(failure.Message)+"\n", true
			}
		}
		if result.err != nil {
			return nil, result.err
		}
		context.Plan = result.plan
	case <-context.deadline:
		return nil, context.expired()
	}
	built := context.Plan
	scanned := time.Now()
	var runs []*text.ChildRun
	var err error
	if built.ChangedLines != nil && built.ChangedLines.ShortCircuit {
		runs, err = context.changedShortCircuitRuns()
	} else {
		runs, err = context.childRuns()
	}
	if err != nil {
		return nil, err
	}
	if !context.baselineChecked.Load() &&
		!slices.ContainsFunc(runs, func(run *text.ChildRun) bool { return run != nil && run.Code != 0 }) {
		if err := context.validateBaseline(built.Check); err != nil {
			return nil, &plan.Error{Message: err.Error(), ExitCode: invalidInputCode}
		}
	}
	maintTime, programTime := setup.engineTimes()
	return &checkScan{context: context, runs: runs, verdicts: verdicts, finished: scanned,
		maintTime: maintTime, programTime: programTime}, nil
}

// systemError is the message of a file-system failure Node throws, such as an unreadable project folder.
var systemError = regexp.MustCompile(`^E[A-Z]+: `)

// scanSetup is what a scan is run with: the context its stages share and the engine session behind it.
type scanSetup struct {
	context  *Context
	engine   plan.Engine
	verdicts *verdictGuard
	// engineTimes are the engine time spent in maintainability scans and in programs so far.
	engineTimes func() (maint, programs time.Duration)
}

func newScanContext(options Options, getenv func(string) string) scanSetup {
	session := options.reuseSession
	if session == nil {
		session = engine.NewSessionWithFunctions(options.Functions)
		session.SetOmitInputs(true)
	}
	var engineMutex sync.Mutex
	var maintTime, programTime time.Duration
	run := func(request *protocol.Request) ([]*protocol.Reply, error) {
		begun := time.Now()
		replies, err := session.Run(request)
		if options.answers != nil {
			replies = options.answers(request, replies)
		}
		elapsed := time.Since(begun)
		engineMutex.Lock()
		if len(request.Scans) == 1 && request.Scans[0].Kind == "maint" {
			maintTime += elapsed
		} else {
			programTime += elapsed
		}
		engineMutex.Unlock()
		return replies, err
	}
	env := newEnv(options.Cwd, session)
	verdicts := newVerdictGuard(getenv, env.Path)
	verdicts.fs = session.FS()
	verdicts.realpathFn = env.Realpath
	verdicts.session = session
	env.Remembered = verdicts.remembered
	context := &Context{Options: options, Session: session, Env: env, Getenv: getenv}
	return scanSetup{context: context, engine: run, verdicts: verdicts,
		engineTimes: func() (time.Duration, time.Duration) {
			engineMutex.Lock()
			defer engineMutex.Unlock()
			return maintTime, programTime
		}}
}

// childRuns are the runs of the selected checkers, in report order: what runPillars of pillars.ts resolves to. A nil
// run is a checker skipped for lack of a source configuration.
// The children finish concurrently; a child that fails prints why in place of its report.
func (c *Context) childRuns() ([]*text.ChildRun, error) {
	type finished struct {
		runs map[string]*text.ChildRun
		err  error
	}
	done := make(chan finished, len(c.Plan.Children))
	c.childFinishes = make([]time.Duration, len(c.Plan.Children))
	for index := range c.Plan.Children {
		go func(index int, child *plan.Child) {
			begun := time.Now()
			var runs map[string]*text.ChildRun
			err := c.guard(func() (err error) {
				runs, err = c.childRun(child)
				return err
			})
			if err != nil && !endsTheCheck(err) {
				runs, err = c.failedChild(childCommands(child), child.Notes, childFailureOf(err))
			}
			c.childFinishes[index] = time.Since(begun)
			done <- finished{runs, err}
		}(index, &c.Plan.Children[index])
	}
	byPillar := map[string]*text.ChildRun{}
	for range c.Plan.Children {
		var result finished
		select {
		case result = <-done:
		case <-c.deadline:
			return nil, c.expired()
		}
		if result.err != nil {
			return nil, result.err
		}
		for pillar, run := range result.runs {
			byPillar[pillar] = run
		}
	}
	runs := make([]*text.ChildRun, len(c.Plan.Check.Selected))
	for index, pillar := range c.Plan.Check.Selected {
		runs[index] = byPillar[pillar]
	}
	c.addContractsContained(runs)
	return runs, nil
}

// childRun is the runs of one child by pillar; none for a child without a run.
func (c *Context) childRun(child *plan.Child) (map[string]*text.ChildRun, error) {
	switch {
	case isDependencyChild(child.Argv):
		return c.dependencyRuns(child)
	case child.NotApplicable != "":
		runs := map[string]*text.ChildRun{}
		for _, pillar := range child.Pillars {
			run, err := c.notApplicableRun(pillar, child.NotApplicable)
			if err != nil {
				return nil, err
			}
			runs[pillar] = run
		}
		return runs, nil
	case len(child.Argv) == 0 || c.comparesContracts(child):
		return nil, nil
	// Nothing is scanned for a change without a file maintainability reads.
	case child.Argv[0] == "maint" && child.Maint == nil:
		return map[string]*text.ChildRun{"maint": c.maintWithoutChanges()}, nil
	case child.Err != nil:
		return c.failedChild(childCommands(child), child.Notes, childFailure{message: child.Err.Message})
	case child.Source != nil:
		return c.sourceRuns(child)
	case child.Maint != nil:
		var run *text.ChildRun
		var err error
		if started, ok := c.maintRuns.Load(child.Maint); ok {
			finishing := started.(*maintFinish)
			<-finishing.done
			run, err = finishing.run, finishing.err
		} else {
			run, err = c.maintRun(child)
		}
		if err != nil {
			return nil, err
		}
		return map[string]*text.ChildRun{"maint": run}, nil
	default:
		return nil, fmt.Errorf("no checker runs `loadwise %v`", child.Argv)
	}
}

// newEnv is the finisher's environment for a check run in cwd, reading files through the session's caches.
func newEnv(cwd string, session *engine.Session) *finish.Env {
	temp, _ := realpath(os.TempDir())
	home, _ := os.UserHomeDir()
	home, _ = realpath(home)
	flavor := nodepath.Posix
	if runtime.GOOS == "windows" {
		flavor = nodepath.Win32
	}
	var fs vfs.FS = observed.FS()
	if session != nil {
		fs = session.FS()
	}
	return &finish.Env{
		Cwd:      cwd,
		Path:     flavor,
		Sources:  sessionSources{session: session},
		Realpath: sessionRealpath(session),
		FS:       fs,
		TempDir:  os.TempDir(),
		TempRoot: temp,
		HomeRoot: home,
	}
}
