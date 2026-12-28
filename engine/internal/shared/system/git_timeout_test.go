package system_test

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/gittest"
)

func repository(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	if output, err := exec.Command("git", "init", "-q", directory).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	return directory
}

func TestGitThatDoesNotAnswerIsATimeout(t *testing.T) {
	defer scanservice.EnableGit()()
	timeoutMs := 1500
	for _, test := range []struct {
		name       string
		stall      gittest.Stall
		subcommand string
		options    system.GitRunOptions
		want       string
	}{
		{"past its limit", gittest.NoAnswer, "ls-files", system.GitRunOptions{TimeoutMs: &timeoutMs}, "no answer within 1.5s"},
		{"config probe", gittest.NoAnswer, "config", system.GitRunOptions{TimeoutMs: &timeoutMs}, "no answer within 1.5s"},
		{"open output", gittest.OpenOutput, "ls-files", system.GitRunOptions{}, "output was still open"},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := repository(t)
			gittest.StallGit(t, test.stall, test.subcommand)
			system.TakeGitTimeouts()
			result := system.RunGit(directory, []string{"ls-files"}, test.options)
			if result.OK || result.Status != nil || result.NotFound || !errors.Is(result.Error, system.ErrGitTimeout) {
				t.Fatalf("got %+v", result)
			}
			if message := result.Error.Error(); !strings.HasPrefix(message, "Git timed out") || !strings.Contains(message, test.want) {
				t.Errorf("got %q", message)
			}
			if noted := system.TakeGitTimeouts(); len(noted) != 1 || noted[0] != result.Error.Error() {
				t.Errorf("noted %q", noted)
			}
			if noted := system.TakeGitTimeouts(); len(noted) != 0 {
				t.Errorf("noted twice: %q", noted)
			}
		})
	}
}

func TestAnOrdinaryGitFailureIsNoTimeout(t *testing.T) {
	defer scanservice.EnableGit()()
	directory := repository(t)
	system.TakeGitTimeouts()
	if result := system.RunGit(directory, []string{"rev-parse", "--verify", "missing"}); result.OK || result.Error != nil {
		t.Errorf("got %+v", result)
	}
	if noted := system.TakeGitTimeouts(); len(noted) != 0 {
		t.Errorf("noted %q", noted)
	}
}
