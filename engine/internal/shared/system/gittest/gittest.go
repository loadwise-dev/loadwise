// Package gittest puts a git that does not answer in time on PATH, for the tests of what a scan then says.
//
// The stand-in is a copy of the test binary: importing this package makes the binary act as git when StallGit asks
// for it. It passes every command on to the real git except those that name the stalled subcommand.
package gittest

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

// Stall is how the stand-in fails to answer.
type Stall string

const (
	// NoAnswer never ends by itself.
	NoAnswer Stall = "no-answer"
	// OpenOutput ends at once with the real answer, but a process it started keeps its output open.
	OpenOutput Stall = "open-output"

	holdsOutput Stall = "holds-output"
)

const (
	stallVariable      = "LOADWISE_TEST_GIT_STALL"
	subcommandVariable = "LOADWISE_TEST_GIT_STALLED_COMMAND"
	realGitVariable    = "LOADWISE_TEST_REAL_GIT"

	noAnswerTime = time.Minute
	// openOutputTime is well over the second a scan waits for output after git ended.
	openOutputTime = 5 * time.Second
	removalLimit   = 30 * time.Second
	removalPause   = 100 * time.Millisecond
)

func init() {
	if stall := Stall(os.Getenv(stallVariable)); stall != "" && isStandIn() {
		os.Exit(actAsGit(stall))
	}
}

func isStandIn() bool {
	return filepath.Base(os.Args[0]) == executableName() || os.Getenv(stallVariable) == string(holdsOutput)
}

func executableName() string {
	if runtime.GOOS == "windows" {
		return "git.exe"
	}
	return "git"
}

func actAsGit(stall Stall) int {
	if stall == holdsOutput {
		time.Sleep(openOutputTime)
		return 0
	}
	stalled := slices.Contains(os.Args[1:], os.Getenv(subcommandVariable))
	if stalled && stall == NoAnswer {
		time.Sleep(noAnswerTime)
		return 1
	}
	if stalled {
		holder := exec.Command(os.Args[0])
		holder.Env = append(os.Environ(), stallVariable+"="+string(holdsOutput))
		holder.Stdout, holder.Stderr = os.Stdout, os.Stderr
		if err := holder.Start(); err != nil {
			return 1
		}
	}
	git := exec.Command(os.Getenv(realGitVariable), os.Args[1:]...)
	git.Stdin, git.Stdout, git.Stderr = os.Stdin, os.Stdout, os.Stderr
	var exit *exec.ExitError
	err := git.Run()
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		return 1
	}
	return 0
}

// StallGit makes every git command that names subcommand stall for the rest of the test.
func StallGit(t testing.TB, stall Stall, subcommand string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	folder := t.TempDir()
	standIn := filepath.Join(folder, executableName())
	if err := copyExecutable(standIn); err != nil {
		t.Fatal(err)
	}
	// Windows cannot remove the stand-in while one is still running.
	t.Cleanup(func() {
		for limit := time.Now().Add(removalLimit); os.Remove(standIn) != nil && time.Now().Before(limit); {
			time.Sleep(removalPause)
		}
	})
	t.Setenv(realGitVariable, realGit)
	t.Setenv(subcommandVariable, subcommand)
	t.Setenv(stallVariable, string(stall))
	t.Setenv("PATH", folder+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func copyExecutable(target string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	source, err := os.Open(executable)
	if err != nil {
		return err
	}
	defer source.Close()
	copied, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(copied, source)
	return errors.Join(err, copied.Close())
}
