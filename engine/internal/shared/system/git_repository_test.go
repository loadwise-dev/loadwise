package system

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
)

func TestAStoppedGitHasSaidNothingAboutTheRepository(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process has no signals")
	}
	defer scanservice.EnableGit()()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "git"), []byte("#!/bin/sh\nkill -9 $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder)
	directory := t.TempDir()
	run := RunGit(directory, []string{"rev-parse", "--is-inside-work-tree"})
	if run.OK || run.NotFound || run.Status != nil || run.Error == nil {
		t.Errorf("%+v", run)
	}
	_, err := RepositoryTop(directory, defaultGitBuffer)
	if want := "--changed-since could not read the git repository: git was stopped before it finished (signal: killed)"; err == nil || err.Error() != want {
		t.Errorf("%v, want %s", err, want)
	}
}

func TestATimedOutGitHasSaidNothingAboutTheRepository(t *testing.T) {
	defer scanservice.EnableGit()()
	timeout := 100
	// A plain git command can end within any timeout short enough for a test.
	run := RunGit(t.TempDir(), []string{"-c", "alias.wait=!sleep 3", "wait"}, GitRunOptions{TimeoutMs: &timeout})
	if run.OK || run.NotFound || run.Status != nil || run.Error == nil {
		t.Errorf("%+v", run)
	}
}

func TestRepositoryFailureRepeatsGitUnlessThereIsNoRepository(t *testing.T) {
	refused, crashed := 128, 3
	for _, test := range []struct {
		name   string
		result GitResult
		want   string
	}{
		{"no repository", GitResult{Status: &refused, Stderr: "fatal: not a git repository (or any of the parent directories): .git\n"}, ""},
		{"no git", GitResult{Error: errors.New("spawn git ENOENT"), NotFound: true}, ""},
		{"another owner", GitResult{Status: &refused, Stderr: "fatal: detected dubious ownership in repository at '/work'\n"},
			"fatal: detected dubious ownership in repository at '/work'"},
		{"cannot start", GitResult{Error: errors.New("resource temporarily unavailable")}, "resource temporarily unavailable"},
		{"silent failure", GitResult{Status: &crashed}, "git stopped with exit code 3"},
	} {
		if got := repositoryFailure(test.result); got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}
