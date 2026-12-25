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

func TestACheckWithATimedOutGitIsIncomplete(t *testing.T) {
	root := gitProject(t)
	gittest.StallGit(t, gittest.OpenOutput, "ls-files")
	result := containedRun(t, root, nil, Options{}, "--only", "rel,maint", "--json")
	wants(t, result, []string{`"_coverage"`, `"status": "incomplete"`}, []string{incompleteAfterTimeout})
	if count := strings.Count(result.Stderr, incompleteAfterTimeout); count != 1 {
		t.Errorf("the note is there %d times:\n%s", count, result.Stderr)
	}
	if strings.Contains(result.Stderr, "Unexpected Loadwise error") {
		t.Errorf("a slow git is reported as a fault of Loadwise:\n%s", result.Stderr)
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
