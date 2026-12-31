package agentcmd

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	// The rules the engine runs.
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
)

// A scan of local changes in a real repository, run by the engine in this process in place of a process of its own.
func TestMCPChecksUncommittedChanges(t *testing.T) {
	packageRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	slow, err := os.ReadFile(filepath.Join(packageRoot, "examples", "slow.ts"))
	if err != nil {
		t.Fatal(err)
	}
	// git names files by their long paths, so the project is named the same way.
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Neither the account's git settings nor its caches decide the result.
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, home)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		command := exec.Command("git", append([]string{"-c", "user.email=test@example.invalid", "-c", "user.name=Test", "-c", "core.autocrlf=false"}, args...)...)
		command.Dir = project
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, output)
		}
	}
	write("package.json", "{}")
	write("tsconfig.json", `{"include":["*.ts"]}`)
	write("loadwise.config.json", `{"showUnprovenRules":true}`)
	write("existing.ts", string(slow))
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "base")
	write("changed.ts", string(slow))

	var flags []string
	scanner := func(_ context.Context, directory string, given []string) (scanResult, error) {
		flags = given
		result, err := checkrun.Run(checkrun.Options{Cwd: directory, PackageRoot: packageRoot,
			Argv:   append([]string{"check", "--json", "--include-contextual"}, given...),
			Getenv: func(name string) string { return map[string]string{"NO_COLOR": "1", "LOADWISE_NO_CACHE": "1"}[name] }})
		if err != nil {
			return scanResult{}, err
		}
		return scanResult{code: result.Code, stdout: result.Stdout, stderr: result.Stderr}, nil
	}
	server, output, log := testServer(project, scanner)
	replies := exchange(t, server, output, initialize("2025-11-25"), toolCall(2, checkName, `{"uncommitted":true,"checkers":["performance"]}`))
	if len(replies) != 2 {
		t.Fatal("replies", len(replies), log.lines())
	}
	result := replies[1].Result
	if result.IsError || len(flags) != 3 || flags[2] != "--uncommitted" {
		t.Fatal(flags, result, log.lines())
	}
	document := result.Content[0].Text
	var event struct {
		Report map[string]struct {
			Findings []struct{ File string } `json:"findings"`
		} `json:"report"`
	}
	// The report may hold entries of other shapes beside the checkers.
	_ = json.Unmarshal([]byte(document), &event)
	findings := event.Report["performance"].Findings
	if len(findings) == 0 {
		t.Fatal("no findings", document)
	}
	for _, finding := range findings {
		if filepath.Base(finding.File) != "changed.ts" {
			t.Error("an unchanged file was reported", finding.File)
		}
	}
}
