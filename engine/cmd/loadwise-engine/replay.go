package main

import (
	"fmt"
	"os"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/replay"
)

// beginReplay looks the check up among the stored results (internal/replay); nil when replay is off.
func beginReplay(options checkrun.Options) *replay.Attempt {
	if !replay.Enabled() {
		return nil
	}
	directory, _ := checkrun.ReplayDirectory(options)
	attempt := replay.Begin(replay.Check{
		Cwd:           options.Cwd,
		Argv:          options.Argv,
		PackageRoot:   options.PackageRoot,
		StdoutTTY:     options.StdoutTTY,
		StderrTTY:     options.StderrTTY,
		StdoutColumns: options.StdoutColumns,
		Directory:     directory,
		Trusted: func() bool {
			_, trusted := checkrun.ReplayDirectory(options)
			return trusted
		},
		Effects: []string{observed.StderrEffect, checkrun.EditorRefresh, checkrun.LauncherEffect},
	})
	if attempt == nil && os.Getenv("LOADWISE_CHECK_DEBUG") == "1" {
		writeStderr("loadwise-engine: replay: the folder " + directory + " cannot hold stored results\n")
	}
	debugReplay(attempt)
	return attempt
}

// printStored ends the process with a stored result: what the check printed, what it did besides, its exit status.
func printStored(options checkrun.Options, stored *replay.Stored, started time.Time) {
	// The lines the check printed by itself came ahead of its result.
	for _, effect := range stored.Effects {
		if effect.Name == observed.StderrEffect {
			observed.Stderr(effect.Argument)
		}
	}
	writeReport(stored.Stdout)
	writeStderr(stored.Stderr)
	for _, effect := range stored.Effects {
		switch effect.Name {
		case checkrun.EditorRefresh:
			checkrun.RefreshEditor(options, effect.Argument)
		case checkrun.LauncherEffect:
			checkrun.SendLauncher(effect.Argument, os.Getenv)
		}
	}
	if file := os.Getenv(timingsVariable); file != "" {
		appendTimings(file, fmt.Sprintf("replayed, process %v", time.Since(started)))
	}
	exit(stored.Code)
}

// storeReplay keeps the result of a check that ran. It reads every folder the check observed, so it comes after the
// output. It comes before exit tells the launcher the status: on Windows, Node takes its child processes down when it
// ends, so nothing would be stored after that.
func storeReplay(attempt *replay.Attempt, result *checkrun.Result) {
	checkrun.RecordLauncher(result.Launcher)
	attempt.Store(replay.Outcome{Stdout: result.Stdout, Stderr: result.Stderr, Code: result.Code})
	debugReplay(attempt)
}

// debugReplay says why a check was not replayed or not stored, and what looking and storing cost, when asked to.
func debugReplay(attempt *replay.Attempt) {
	if note := attempt.Note(); note != "" && os.Getenv("LOADWISE_CHECK_DEBUG") == "1" {
		writeStderr("loadwise-engine: replay: " + note + "\n")
	}
	if file := os.Getenv(timingsVariable); file != "" && attempt.Timing() != "" {
		appendTimings(file, attempt.Timing())
	}
}
