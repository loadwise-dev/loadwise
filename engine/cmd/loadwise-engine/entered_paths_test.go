package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// enteredPathsFinding ends the path of the finding in the changed lines. A folder the user names through a symlink is
// reported relative to the current folder, so what comes before differs.
const enteredPathsFinding = `src/orders.ts",`

// A folder reached by another spelling (a Windows 8.3 name, a symlink elsewhere) still has the changed files Git
// names, instead of passing with nothing checked.
func TestChangedScopesFromAnotherSpellingOfTheFolder(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the engine many times")
	}
	engine, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(t.TempDir(), "orders-project")
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		settings := []string{"-C", project, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.autocrlf=false", "-c", "core.hooksPath="}
		if output, err := exec.Command("git", append(settings, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, output)
		}
	}
	write("tsconfig.json", `{"compilerOptions":{"strict":true},"include":["src"]}`)
	write("src/orders.ts", "export const pageSize = 50;\n")
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "--no-gpg-sign", "-m", "base")
	write("src/orders.ts", "export const pageSize = 50;\nexport function run(request: { query: { code: string } }) {\n  return eval(request.query.code);\n}\n")
	git("add", "-A")

	other := otherSpelling(t, project)
	elsewhere := t.TempDir()
	packageRootFolder, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, folder string
		args         []string
	}{
		{"uncommitted", other, []string{"check", "--uncommitted"}},
		{"staged", other, []string{"check", "--staged"}},
		{"changed since", other, []string{"check", "--changed-since", "HEAD"}},
		{"named directory", elsewhere, []string{"check", other, "--uncommitted"}},
		{"one checker", other, []string{"checker", "sec", "--staged"}},
		{"named file", project, []string{"checker", "sec", filepath.Join(other, "src", "orders.ts")}},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			command := exec.Command(engine, append(scenario.args, "--json", "--all-findings")...)
			command.Dir = scenario.folder
			// A shell leaves the spelling it used in PWD.
			command.Env = append(os.Environ(), engineRoleVariable+"=1", "PWD="+scenario.folder,
				"LOADWISE_PACKAGE_ROOT="+packageRootFolder, "LOADWISE_REPLAY=0", "LOADWISE_NO_CACHE=1")
			output, _ := command.CombinedOutput()
			if !strings.Contains(string(output), enteredPathsFinding) {
				t.Fatalf("%v in %s reports no finding in src/orders.ts:\n%s", scenario.args, scenario.folder, output)
			}
		})
	}
}
