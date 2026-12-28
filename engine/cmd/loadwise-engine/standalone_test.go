package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeProjectFile(t *testing.T, root, name, content string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitProject(t *testing.T, root string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "base"}} {
		command := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		command.Dir = root
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
}

func TestContractsReportsABreakingChange(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, "schema.graphql", "type Query { a: String b: Int }\n")
	commitProject(t, root)
	writeProjectFile(t, root, "schema.graphql", "type Query { a: String }\n")

	result := contractsCommand(root, []string{"--json"})
	if result.Code != 1 || !strings.Contains(result.Stdout, `"ruleId": "api-removed-operation"`) {
		t.Errorf("%+v, want the removed operation", result)
	}
}

func TestContractsReportRootNamesTheFindings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	writeProjectFile(t, root, "schema.graphql", "type Query { a: String b: Int }\n")
	commitProject(t, root)
	writeProjectFile(t, root, "schema.graphql", "type Query { a: String }\n")

	result := contractsCommand(root, []string{"--report-root", ".."})
	if !strings.HasPrefix(result.Stdout, "project/schema.graphql:1:") {
		t.Errorf("%+v, want the path from the report root", result)
	}
}

func TestContractsWordsItsFailuresAsNodeDoes(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{nil, "--changed-since needs a git repository, and git must be on PATH.\n"},
		{[]string{"src"}, "contracts takes no paths; run it from the project folder.\n"},
		{[]string{"--nope"}, "Unknown option --nope. Run loadwise rel contracts --help"},
		{[]string{"--min-impact="}, "--min-impact must be one of low, medium, high, critical.\n"},
		{[]string{"--all-findings"}, "Unknown option --all-findings. Run loadwise rel contracts --help"},
	}
	for _, test := range cases {
		result := contractsCommand(t.TempDir(), test.args)
		if result.Code != 2 || result.Stdout != "" || !strings.HasPrefix(result.Stderr, test.want) {
			t.Errorf("args %v: %+v, want stderr starting %q", test.args, result, test.want)
		}
	}
}

func TestDockerfileChecksTheNamedFiles(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, "Dockerfile", "FROM node:latest\nUSER root\n")

	result := dockerfileCommand(root, []string{"Dockerfile", "--all-findings"})
	if result.Code != 0 || !strings.Contains(result.Stdout, "1 file(s) checked, 2 finding(s).") {
		t.Errorf("%+v, want two findings", result)
	}
}

// bin/loadwise.ts adds the crash-report hint only below a failure it does not expect.
func TestDockerfileWordsItsFailuresAsNodeDoes(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		args []string
		want string
		hint bool
	}{
		{nil, "Pass at least one Dockerfile.\n", false},
		{[]string{"missing/Dockerfile"}, "Expected an existing Dockerfile: " + filepath.Join(root, "missing", "Dockerfile") + "\n", false},
		{[]string{"--jsn"}, "Unknown option --jsn. Did you mean --json? Run loadwise sec dockerfile --help for the options.\n", false},
		{[]string{"--format="}, "--format must be text, json, sarif, github.\n", false},
	}
	for _, test := range cases {
		result := dockerfileCommand(root, test.args)
		if result.Code != 2 || !result.Threw || !strings.HasPrefix(result.Stderr, test.want) ||
			strings.Contains(result.Stderr, "Unexpected Loadwise error.") != test.hint {
			t.Errorf("args %v: %+v, want stderr starting %q", test.args, result, test.want)
		}
	}
}
