package checkrun

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

// assertOneSentence wants a failed check whose errors name sentence once and nothing about a crash or Git's own text.
func assertOneSentence(t *testing.T, result *Result, sentence string) {
	t.Helper()
	if result.Code != invalidInputCode || strings.Count(result.Stderr, sentence) != 1 {
		t.Errorf("exit code %d, stderr names the problem %d times:\n%s", result.Code, strings.Count(result.Stderr, sentence), result.Stderr)
	}
	for _, unwanted := range []string{unexpectedErrorNote, debugNote, "fatal:", "checker failed", "checkers failed", "Command failed"} {
		if strings.Contains(result.Stderr, unwanted) {
			t.Errorf("stderr has %q:\n%s", unwanted, result.Stderr)
		}
	}
}

var gitScopes = [][]string{nil, {"--staged"}, {"--uncommitted"}, {"--changed-since", "HEAD"}}

func TestARepositoryOfAnotherOwnerPassesOnGitsAdvice(t *testing.T) {
	project := writeProject(t, mistakeFiles)
	commitProject(t, project, modeCase{Files: mistakeFiles})
	// Git's own tests pretend with this variable that someone else owns every repository.
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	// Machines such as GitHub's Linux runners trust every repository (safe.directory=*) in their system or user
	// configuration, which Git would otherwise honour here.
	emptyConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(emptyConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", emptyConfig)
	for _, scope := range gitScopes {
		result := runMode(t, project, append([]string{"--only", "perf,rel,maint"}, scope...))
		assertOneSentence(t, result, "Git refuses to read this repository because another user owns it. If you trust it, run `git config --global --add safe.directory ")
	}
}

func TestADamagedRepositoryIsNamedOnce(t *testing.T) {
	for file, contents := range map[string]string{"index": "not an index", "config": "[broken"} {
		project := writeProject(t, mistakeFiles)
		commitProject(t, project, modeCase{Files: mistakeFiles})
		if err := os.WriteFile(filepath.Join(project, ".git", file), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, scope := range gitScopes {
			result := runMode(t, project, append([]string{"--only", "perf,rel,maint"}, scope...))
			assertOneSentence(t, result, "Git cannot read this repository: ")
		}
	}
}

func TestFilesNamedBelowAFileAreNotFound(t *testing.T) {
	for _, test := range []struct{ option, want string }{
		{"--config=package.json/c.json", "Cannot find config file <project>/package.json/c.json\n"},
		{"--baseline=package.json/b.json", "Baseline not found: <project>/package.json/b.json. Create it with --write-baseline.\n"},
	} {
		project := writeProject(t, mistakeFiles)
		result := runMode(t, project, []string{"--only", "maint", test.option})
		if stderr := strings.ReplaceAll(neutralPaths(result.Stderr, project), `\`, "/"); result.Code != invalidInputCode || stderr != test.want {
			t.Errorf("%s: exit code %d, stderr %q, want %q", test.option, result.Code, stderr, test.want)
		}
	}
}

func TestFilesTheUserMayNotReadAreNamed(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file modes do not stop this user")
	}
	const remedy = "/closed.json: permission denied. Give yourself read access to it and run Loadwise again.\n"
	project := writeProject(t, mistakeFiles)
	closed := filepath.Join(project, "closed.json")
	if err := os.WriteFile(closed, []byte("{}"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o600) })
	for option, want := range map[string]string{
		"--config=closed.json":   "Cannot read the config file <project>" + remedy,
		"--baseline=closed.json": "Cannot read the baseline at <project>" + remedy,
	} {
		result := runMode(t, project, []string{"--only", "rel,maint", option})
		if stderr := neutralPaths(result.Stderr, project); result.Code != invalidInputCode || stderr != want {
			t.Errorf("%s: exit code %d, stderr %q, want %q", option, result.Code, stderr, want)
		}
	}
}

// The words of an expected error do not excuse a failure inside a scan.
func TestAnInternalFailureInTheWordsOfAnExpectedErrorStaysACrash(t *testing.T) {
	c := &Context{Getenv: func(string) string { return "" }}
	const message = "ENOENT: no such file or directory, open 'x'"
	runs, err := c.failedChild([]string{"perf", "rel"}, nil, childFailure{message: message, internal: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "The performance and reliability checkers failed: " + message + "\n" + debugNote + "\n" + unexpectedErrorNote + "\n"
	if runs["perf"].Stderr != want || !c.defective.Load() {
		t.Errorf("%q, want %q", runs["perf"].Stderr, want)
	}
}

func TestDifferentMistakesAreAllNamed(t *testing.T) {
	first := "Cannot refresh the reliability baseline because the scan skipped a.ts. Resolve skipped files and retry.\n"
	second := "Cannot refresh the security baseline because the scan skipped a.ts. Resolve skipped files and retry.\n"
	runs := dedupeCompilerNotes([]*text.ChildRun{{Stderr: first}, {Stderr: second + first}, {Stderr: "The security checker failed: x\n"}, {Stderr: "The security checker failed: x\n"}})
	for index, want := range []string{first, second, "The security checker failed: x\n", "The security checker failed: x\n"} {
		if runs[index].Stderr != want {
			t.Errorf("run %d: %q, want %q", index, runs[index].Stderr, want)
		}
	}
}
