package checkrun

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	// stoppedGitFile lies next to a copy of this test binary that stands in for git. Its lines are the real git and an
	// argument at which the copy ends without an answer.
	stoppedGitFile = "stopped-git.txt"
	// stoppedGitStatus is how the copy ends on Windows, where a process has no signals.
	stoppedGitStatus = 3
)

func init() {
	if name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"); name != "git" {
		return
	}
	settings, err := os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]), stoppedGitFile))
	if err != nil {
		return
	}
	realGit, stopAt, _ := strings.Cut(string(settings), "\n")
	if slices.Contains(os.Args[1:], stopAt) {
		if self, err := os.FindProcess(os.Getpid()); err == nil && runtime.GOOS != "windows" {
			_ = self.Kill()
			select {}
		}
		os.Exit(stoppedGitStatus)
	}
	command := exec.Command(realGit, os.Args[1:]...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	var exit *exec.ExitError
	if err := command.Run(); err != nil && !errors.As(err, &exit) {
		os.Exit(stoppedGitStatus)
	}
	os.Exit(command.ProcessState.ExitCode())
}

// stopGitAt puts a git on PATH that ends without an answer where it is given argument.
func stopGitAt(t *testing.T, realGit, argument string) {
	t.Helper()
	folder, name := t.TempDir(), "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	copyExecutable(t, self, filepath.Join(folder, name))
	if err := os.WriteFile(filepath.Join(folder, stoppedGitFile), []byte(realGit+"\n"+argument), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder)
}

func copyExecutable(t *testing.T, from, to string) {
	t.Helper()
	source, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(target, source); err != nil {
		t.Fatal(err)
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
}

// A git that is stopped says nothing about the repository, so a check either does without that answer or fails and
// names the stop. It never calls the folder one without a repository or commit, and never reports less.
func TestAStoppedGitIsNoMissingRepository(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	const schema = "type Query { order: String user: String }\n"
	files := map[string]string{
		"package.json":   `{"name":"p","version":"1.0.0"}`,
		"tsconfig.json":  `{"compilerOptions":{"strict":true},"include":["src"]}`,
		".gitignore":     "ignored\n",
		"ignored/x.ts":   "// loadwise-reviewed sync-fs-in-async -- not a file of the project\nexport const ignored = 1;\n",
		"src/a.ts":       "import { readFileSync } from 'node:fs';\nexport async function read() { return readFileSync('a'); }\n",
		"schema.graphql": "type Query { user: String }\n",
	}
	project := writeProject(t, files)
	commitProject(t, project, modeCase{Files: files, Committed: map[string]string{"src/a.ts": "export {};\n", "schema.graphql": schema}})
	for _, test := range []struct{ scope, argument string }{
		{"--staged", "--is-inside-work-tree"}, {"--uncommitted", "show"}, {"--report-unused-dismissals", "ls-files"},
	} {
		t.Run(test.scope+" "+test.argument, func(t *testing.T) { assertStopIsNamed(t, project, realGit, test.scope, test.argument) })
	}
}

func assertStopIsNamed(t *testing.T, project, realGit, scope, argument string) {
	t.Helper()
	args := []string{"--only", "perf,rel,sec,maint", scope}
	whole := runMode(t, project, args)
	stopGitAt(t, realGit, argument)
	result := runMode(t, project, args)
	if result.Code == whole.Code && result.Stdout == whole.Stdout {
		return
	}
	if result.Code != invalidInputCode || !strings.Contains(result.Stderr, "git was stopped before it finished") &&
		!strings.Contains(result.Stderr, "git stopped with exit code") {
		t.Errorf("exit code %d instead of %d without naming the stop\n%s\n%s", result.Code, whole.Code, result.Stdout, result.Stderr)
	}
	for _, untrue := range []string{"requires a Git repository", "not a git repository", "needs a git repository", "no commit", "Cannot resolve git ref"} {
		if strings.Contains(result.Stderr, untrue) {
			t.Errorf("stderr has %q:\n%s", untrue, result.Stderr)
		}
	}
}
