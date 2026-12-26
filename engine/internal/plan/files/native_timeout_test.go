package files

import (
	"errors"
	"os/exec"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/gittest"
)

// A timed-out question of the native listing ends the listing as a timeout the check notes once, instead of falling
// back to `ls-files` or answering as if Git had listed nothing.
func TestNativeListingReportsATimedOutGit(t *testing.T) {
	for _, subcommand := range []string{"rev-parse", "config"} {
		t.Run(subcommand, func(t *testing.T) {
			directory := t.TempDir()
			for _, arguments := range [][]string{{"init", "-q"}, {"config", "core.sparseCheckout", "false"}} {
				if output, err := exec.Command("git", append([]string{"-C", directory}, arguments...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %q: %v: %s", arguments, err, output)
				}
			}
			gittest.StallGit(t, gittest.OpenOutput, subcommand)
			system.TakeGitTimeouts()
			result, ok := nativeListing(directory, NewWorkingTree())
			if !ok || result.status == 0 || !errors.Is(result.err, system.ErrGitTimeout) {
				t.Fatalf("got %+v, %v", result, ok)
			}
			if noted := system.TakeGitTimeouts(); len(noted) != 1 || noted[0] != result.err.Error() {
				t.Errorf("noted %q", noted)
			}
		})
	}
}
