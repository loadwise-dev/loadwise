package checkrun

import (
	"runtime"
	"strings"
	"testing"
)

func TestParserFailureKeepsTypeScriptAndMarksCheckIncomplete(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json": `{"name":"fixture"}`,
		"src/good.ts":  "export function load(value: any) { return value; }\n",
		"a.py":         "print('hello')\n",
	})
	binary := "ast-grep"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	// A file that cannot execute simulates a failed parser without launching a process.
	t.Setenv("LOADWISE_AST_GREP_DIR", writeProject(t, map[string]string{binary: "invalid executable"}))
	result, err := Run(Options{Cwd: project, Argv: []string{"check", "--only", "maint", "--json"},
		PackageRoot: t.TempDir(), Getenv: modeEnvironment(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	if result.Code != 2 || !strings.Contains(result.Stdout, "explicit-any") ||
		!strings.Contains(result.Stdout, "src/good.ts") || !strings.Contains(result.Stdout, `"status": "incomplete"`) ||
		!strings.Contains(result.Stderr, "a.py: The Python parser failed") ||
		!strings.Contains(result.Stderr, ". Skipped that file.") || strings.Contains(result.Stderr, "does not parse") {
		t.Fatalf("exit %d, stdout %.1500s, stderr %.500s", result.Code, result.Stdout, result.Stderr)
	}
}
