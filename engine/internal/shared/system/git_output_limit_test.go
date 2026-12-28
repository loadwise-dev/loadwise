package system

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
)

func TestGitOutputOverItsLimitIsRefused(t *testing.T) {
	defer scanservice.EnableGit()()
	directory := t.TempDir()
	if output, err := exec.Command("git", "init", "-q", directory).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	limit := 1000
	text := strings.Repeat("x", 100_000)
	for _, test := range []struct {
		name    string
		options GitRunOptions
		fits    bool
	}{
		{"over", GitRunOptions{MaxBuffer: &limit, Input: &text}, false},
		{"default", GitRunOptions{Input: &text}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := RunGit(directory, []string{"stripspace"}, test.options)
			if test.fits {
				if !result.OK || len(result.Stdout) != len(text)+1 {
					t.Errorf("status %v, %d bytes, error %v", result.Status, len(result.Stdout), result.Error)
				}
				return
			}
			if result.OK || result.Status != nil || !errors.Is(result.Error, ErrGitOutputLimit) || len(result.Stdout) > limit {
				t.Errorf("ok %t, %d bytes, error %v", result.OK, len(result.Stdout), result.Error)
			}
		})
	}
}
