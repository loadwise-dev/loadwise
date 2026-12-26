package checkrun

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/gittest"
)

const incompleteAfterTimeout = "Git timed out: it ended, but its output was still open 1s later. The scan is incomplete, so findings may be missing. Run it again."

func gitProject(t *testing.T) string {
	t.Helper()
	root := twoPackages(t)
	for _, arguments := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		command := exec.Command("git", append([]string{"-C", root, "-c", "core.autocrlf=false", "-c", "core.hooksPath="}, arguments...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", arguments, err, output)
		}
	}
	return root
}

// The file inventory's first questions to Git, which it asks on every system: where `ls-files` runs depends on
// whether the inventory can read the index itself.
var inventoryQueries = []string{"rev-parse", "config"}

func TestACheckWithATimedOutGitIsIncomplete(t *testing.T) {
	for _, subcommand := range inventoryQueries {
		t.Run(subcommand, func(t *testing.T) {
			root := gitProject(t)
			// A setting the inventory's config query asks for, so that it ends with status 0 on every system (Windows
			// sets core.ignorecase): Go reports a held output only after a successful exit.
			if output, err := exec.Command("git", "-C", root, "config", "core.sparseCheckout", "false").CombinedOutput(); err != nil {
				t.Fatalf("git config: %v: %s", err, output)
			}
			gittest.StallGit(t, gittest.OpenOutput, subcommand)
			result := containedRun(t, root, nil, Options{}, "--only", "rel,maint", "--json")
			wants(t, result, []string{`"_coverage"`, `"status": "incomplete"`}, []string{incompleteAfterTimeout})
			if count := strings.Count(result.Stderr, incompleteAfterTimeout); count != 1 {
				t.Errorf("the note is there %d times:\n%s", count, result.Stderr)
			}
			if strings.Contains(result.Stderr, "Unexpected Loadwise error") {
				t.Errorf("a slow git is reported as a fault of Loadwise:\n%s", result.Stderr)
			}
		})
	}
}

func TestAStandaloneCheckerWithATimedOutGitIsIncomplete(t *testing.T) {
	root := gitProject(t)
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	// Without the changed lines nothing can be checked, so the scan ends there.
	gittest.StallGit(t, gittest.OpenOutput, "--show-cdup")
	result, err := RunStandalone(Options{Cwd: root, Argv: []string{"perf", "-p", ".", "--staged", "--json"}, PackageRoot: packageRoot,
		Getenv: modeEnvironment(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	wants(t, result, nil, []string{"--staged could not read git changes: Git timed out: "})
	if result.Code != invalidInputCode || strings.Contains(result.Stderr, "Unexpected Loadwise error") {
		t.Errorf("exit %d, want %d and no report of a fault of Loadwise:\n%s", result.Code, invalidInputCode, result.Stderr)
	}
}
