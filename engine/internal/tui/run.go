package tui

// runCheckTui of check-tui.ts: the first scan, then the browser on the terminal.

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/watch"
)

const (
	groupVariable    = "LOADWISE_CHECKER_GROUP"
	safeOnlyVariable = "LOADWISE_TUI_SAFE_ONLY"

	spinnerInterval = 80 * time.Millisecond
	invalidReport   = "Loadwise returned an invalid scan report."
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Options are what `loadwise check --tui` runs with.
type Options struct {
	// Args are the check's arguments, without the command and without --tui.
	Args    []string
	Project ProjectOptions
	Cwd     string
	// Engine is the binary that runs the scans.
	Engine string
	// PackageRoot is where the installed Loadwise package is, which a fix run reads.
	PackageRoot string
	// Node is the node program that formats fixed lines with the project's Prettier, "" without one.
	Node                  string
	Stdin, Stdout, Stderr *os.File
	Color, ErrorColor     bool
}

// checkArguments is checkArgs: the engine's command line of one check with output's options first.
func checkArguments(args, output []string) []string {
	return slices.Concat([]string{"cli", "check"}, output, args)
}

func childEnvironment(safeOnly bool) []string {
	overrides := jskit.NewMap[string, string]()
	overrides.Set(groupVariable, "1")
	if safeOnly {
		overrides.Set(safeOnlyVariable, "1")
	}
	entries := []string{}
	system.ChildEnvironment(overrides).Each(func(name, value string) {
		if safeOnly || !strings.EqualFold(name, safeOnlyVariable) {
			entries = append(entries, name+"="+value)
		}
	})
	return entries
}

type engineProcess struct {
	done   chan struct{}
	result Result
	stop   func()
}

func (p *engineProcess) Wait() Result {
	<-p.done
	return p.result
}

func (p *engineProcess) Stop() { p.stop() }

// startEngine starts a command of the engine whose output is collected.
func startEngine(engine string, args []string, safeOnly bool) Process {
	command := exec.Command(engine, args...)
	command.Env = childEnvironment(safeOnly)
	var stderr strings.Builder
	command.Stderr = &stderr
	// A process the child left behind must not hold the result back.
	command.WaitDelay = 3 * time.Second
	process := &engineProcess{done: make(chan struct{}), stop: func() {}}
	child, err := watch.StartChild(command)
	if err != nil {
		process.result = Result{Code: firstFailureExitCode, Stderr: err.Error()}
		close(process.done)
		return process
	}
	process.stop = child.Stop
	go func() {
		code, stdout := child.Wait()
		if code < 0 {
			code = firstFailureExitCode
		}
		process.result = Result{Code: code, Stdout: system.DecodeUTF8(stdout), Stderr: stderr.String()}
		close(process.done)
	}()
	return process
}

// fallback runs the grouped report where no terminal can be driven.
func fallback(options Options) int {
	_, _ = io.WriteString(options.Stderr,
		"Note: stdout/stdin is not a TTY; falling back to --format grouped.\n")
	command := exec.Command(options.Engine, checkArguments(options.Args, []string{"--format", "grouped"})...)
	command.Stdin, command.Stdout, command.Stderr = options.Stdin, options.Stdout, options.Stderr
	err := command.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return exit.ExitCode()
	case !errors.As(err, &exit):
		_, _ = io.WriteString(options.Stderr, err.Error()+"\n")
	}
	return firstFailureExitCode
}

// scanSignals end the initial scan. Ctrl+Z keeps its default action until the screen is up: there is no terminal state
// to put back yet, and the default suspends nothing where no shell could continue it.
var scanSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

func signalExitCode(received os.Signal) int {
	if received == syscall.SIGTERM {
		return terminatedExitCode
	}
	return interruptedExitCode
}

// initialScan runs the first check, with a spinner on a terminal. A stop signal ends it at once: stopped is then
// the exit code.
func initialScan(options Options, fixer runFixer, signals <-chan os.Signal) (result Result, stopped int) {
	child := fixer.withPreview(startEngine(options.Engine, checkArguments(options.Args, []string{"--json"}), false))
	finished := make(chan Result, 1)
	go func() { finished <- child.Wait() }()

	var ticks <-chan time.Time
	if system.IsTerminal(options.Stderr) {
		restore := outputMode(options.Stderr)
		ticker := time.NewTicker(spinnerInterval)
		ticks = ticker.C
		defer func() {
			ticker.Stop()
			_, _ = io.WriteString(options.Stderr, "\r\x1b[K")
			restore()
		}()
	}
	for frame := 0; ; {
		select {
		case result = <-finished:
			return result, 0
		case <-ticks:
			mark := spinnerFrames[frame%len(spinnerFrames)]
			frame++
			if options.ErrorColor {
				mark = ansiCyan + mark + ansiReset
			}
			_, _ = io.WriteString(options.Stderr, "\r\x1b[K"+mark+" Scanning project for Loadwise TUI...")
		case received := <-signals:
			child.Stop()
			<-finished
			return result, signalExitCode(received)
		}
	}
}

// Run is the whole command and returns its exit code.
func Run(options Options) int {
	if !system.IsTerminal(options.Stdin) || !system.IsTerminal(options.Stdout) {
		return fallback(options)
	}
	signals := make(chan os.Signal, 8)
	// A repeated stop signal must not restore the default exit action while the terminal is still raw.
	signal.Notify(signals, scanSignals...)
	defer signal.Stop(signals)

	// The screens write to the files they were given; whatever else this process prints is kept for them.
	notes := &noteLog{}
	release, err := captureOutput(notes)
	if err != nil {
		_, _ = io.WriteString(options.Stderr, err.Error()+"\n")
		return firstFailureExitCode
	}
	printNotes := sync.OnceFunc(func() {
		release()
		_, _ = io.WriteString(options.Stderr, notes.all())
	})
	defer printNotes()
	fixer := runFixer{cwd: options.Cwd, packageRoot: options.PackageRoot, node: options.Node, project: options.Project,
		notes: notes}

	scan, stopped := initialScan(options, fixer, signals)
	if stopped != 0 {
		return stopped
	}
	report, err := parseScan(scan, options.Project.Directory, options.Cwd)
	if err != nil {
		detail := jskit.Trim(scan.Stderr)
		if detail == "" {
			detail = invalidReport
		}
		_, _ = io.WriteString(options.Stderr, detail+"\n")
		return firstFailureExitCode
	}

	screen := newTerminal(options.Stdin, options.Stdout)
	c := newController(session{
		screen: screen, project: options.Project, cwd: options.Cwd, color: options.Color,
		windows: isWindows, fixer: fixer, notes: notes,
		scan: func() Process {
			return fixer.withPreview(startEngine(options.Engine, checkArguments(options.Args, []string{"--json"}), false))
		},
		open: openInEditor, copy: copyToClipboard,
		after: func(wait time.Duration, run func()) func() {
			timer := time.AfterFunc(wait, run)
			return func() { timer.Stop() }
		},
	}, report, scan.Code)
	// A stop signal during a fix must not end the process while the terminal is raw: the outermost release, which
	// runs after the terminal is restored, ends it then.
	unhold := fixwrite.HoldInterrupts()
	defer unhold()
	// Before that release, which may end the process.
	defer printNotes()
	// A panic on any path still leaves the terminal as it was found.
	defer screen.Restore()
	signal.Notify(signals, terminalSignals...)
	if err := screen.enter(); err != nil {
		_, _ = io.WriteString(options.Stderr, err.Error()+"\n")
		return firstFailureExitCode
	}
	stop := c.attach(screen, signals)
	defer stop()
	return c.run()
}

// attach feeds the terminal's input, size changes and signals to the loop.
func (c *controller) attach(screen *terminal, signals <-chan os.Signal) (stop func()) {
	input := make(chan []byte)
	go func() {
		readInput(screen.in, func(read []byte) {
			select {
			case input <- read:
			case <-c.done:
			}
		})
		close(input)
	}()
	go c.decode(input)
	stopResize := watchResize(func() { c.post(c.resized) })
	go func() {
		for {
			select {
			case received := <-signals:
				c.post(func() { c.signalled(received, screen) })
			case <-c.done:
				return
			}
		}
	}()
	return stopResize
}

// decode turns input into keypresses on the loop until the input ends.
func (c *controller) decode(input <-chan []byte) {
	decoder := &keyDecoder{}
	emit := func(event keypress) { c.post(func() { c.keypress(event) }) }
	var timeout <-chan time.Time
	for {
		select {
		case read, open := <-input:
			if !open {
				c.post(c.disconnected)
				return
			}
			timeout = nil
			if decoder.feed(read, emit) {
				timeout = time.After(escapeTimeout)
			}
		case <-timeout:
			timeout = nil
			decoder.expire(emit)
		case <-c.done:
			return
		}
	}
}

func (c *controller) signalled(received os.Signal, screen *terminal) {
	switch received {
	case os.Interrupt:
		c.finish(interruptedExitCode)
	case syscall.SIGTERM:
		c.finish(terminatedExitCode)
	case syscall.SIGHUP:
		c.disconnected()
	default:
		if handleJobControl(received, screen) {
			c.lastFrame, c.waitingForDrain = "", false
		}
		c.resized()
		if c.lastFrame == "" {
			c.render()
		}
	}
}
