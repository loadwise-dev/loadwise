package edithook

// test/agent-hooks/edit-hook.test.ts and edit-hook-escaping.test.ts, with a fake project launcher run by Node.

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const findingScript = `const fs = require('node:fs');
const [checker, ...rest] = process.argv.slice(2);
fs.appendFileSync('runs.log', [checker, ...rest.filter((word) => word !== '--json')].join(' ') + '\n');
const file = checker === 'maint' ? 'src/a.ts' : rest[0];
console.log(JSON.stringify({ scannedFiles: 1, findings: checker === 'perf' ? [{ id: 3, ruleId: 'r', file, line: 2, message: 'slow', fixable: true }] : [] }));
process.exitCode = checker === 'perf' ? 1 : 0;`

func writeFile(t *testing.T, root, name, content string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func project(t *testing.T, launcher string) string {
	root := t.TempDir()
	writeFile(t, root, "package.json", "{}")
	writeFile(t, root, "src/a.ts", "export const a = 1;\n")
	writeFile(t, root, "node_modules/loadwise/bin/loadwise.js", launcher)
	return root
}

type hookRun struct{ stdout, stderr string }

func runHook(t *testing.T, root, mode string, input any, environment map[string]string, interrupted <-chan struct{}) hookRun {
	t.Helper()
	return runHookResolving(t, root, mode, input, environment, interrupted, nil)
}

func runHookResolving(t *testing.T, root, mode string, input any, environment map[string]string, interrupted <-chan struct{},
	resolve func(string) (string, error)) hookRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is not installed")
	}
	if _, set := environment["LOADWISE_HOOK_MARKER_DIR"]; !set {
		environment["LOADWISE_HOOK_MARKER_DIR"] = t.TempDir()
	}
	encoded, ok := input.(string)
	if !ok {
		content, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		encoded = string(content)
	}
	var stdout, stderr bytes.Buffer
	lookup := func(name string) (string, bool) {
		value, set := environment[name]
		return value, set
	}
	options := Options{Args: []string{mode}, Cwd: root, Stdin: strings.NewReader(encoded), Stdout: &stdout, Stderr: &stderr,
		Getenv: func(name string) string {
			if value, set := lookup(name); set {
				return value
			}
			if name == "SystemRoot" || name == "TEMP" || name == "TMP" || name == "TMPDIR" {
				return os.Getenv(name)
			}
			return ""
		},
		LookupEnv: lookup, NodePath: node, Interrupted: interrupted}
	if resolve != nil {
		options.Realpath = resolve
	}
	Run(options)
	return hookRun{stdout.String(), stderr.String()}
}

func edit(root, file string) map[string]any {
	return map[string]any{"cwd": root, "tool_input": map[string]any{"file_path": filepath.Join(root, file)}}
}

func checks(t *testing.T, root string) []string {
	content, _ := os.ReadFile(filepath.Join(root, "runs.log"))
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	slices.Sort(lines)
	return lines
}

func TestEveryAgentGetsItsOwnEnvelope(t *testing.T) {
	root := project(t, findingScript)
	file := filepath.Join(root, "src", "a.ts")
	arguments := map[string]any{"file_path": file}
	patch := "*** Begin Patch\r\n*** Update File: src/a.ts\r\n@@\r\n+x\r\n*** End Patch"
	cases := []struct {
		mode  string
		input map[string]any
		want  string
	}{
		{"claude", map[string]any{"tool_input": arguments}, `{"decision":"block","reason":"loadwise found 1 issue(s)`},
		{"claude", map[string]any{"tool_input": `{"filePath":"src/a.ts"}`}, `{"decision":"block"`},
		{"gemini", map[string]any{"tool_input": arguments}, `{"hookSpecificOutput":{"additionalContext":"loadwise`},
		{"copilot", map[string]any{"toolArgs": map[string]any{"path": file}}, `{"additionalContext":"loadwise`},
		{"cursor", map[string]any{"tool_input": map[string]any{"target_file": file}}, `{"additional_context":"loadwise`},
		{"devin", map[string]any{"tool_input": map[string]any{"input": patch}}, `{"hookSpecificOutput":{"hookEventName":"PostToolUse"`},
		{"cline-cli", map[string]any{"tool_result": map[string]any{"name": "write_file", "input": arguments}}, `{"context":"loadwise`},
		{"cline", map[string]any{"postToolUse": map[string]any{"toolName": "apply_patch", "parameters": arguments}}, `{"cancel":false,"contextModification":"loadwise`},
		{"codex", map[string]any{"tool_input": map[string]any{"command": patch}}, `{"hookSpecificOutput":{"hookEventName":"PostToolUse"`},
		{"cline", map[string]any{"postToolUse": map[string]any{"tool": "read_file", "parameters": arguments}}, ""},
		{"unknown", map[string]any{"tool_input": arguments}, ""},
	}
	for _, each := range cases {
		each.input["cwd"] = root
		got := runHook(t, root, each.mode, each.input, map[string]string{}, nil)
		if !strings.HasPrefix(got.stdout, each.want) || each.want == "" && got.stdout != "" || got.stderr != "" {
			t.Errorf("%s: %q %q", each.mode, got.stdout, got.stderr)
		}
	}
}

func TestChecksForEdit(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "component.ts", "@Component({template: ''})")
	writeFile(t, root, "alias.ts", "import {Component as View} from '@angular/core'; @View({'template': '<img>'}) class App {}")
	writeFile(t, root, "external.ts", "import {Component as View} from '@angular/core'; @View({templateUrl: 'page.html'}) class App {}")
	writeFile(t, root, "view.js", "export const image = <img / >")
	writeFile(t, root, "view.mjs", "export const image = <img /\n>")
	writeFile(t, root, "plain.js", "const smaller = a < b")
	cases := map[string]string{
		"plain.ts":            "perf,sec,rel,maint",
		"component.ts":        "perf,sec,a11y,rel,maint",
		"alias.ts":            "perf,sec,a11y,rel,maint",
		"external.ts":         "perf,sec,rel,maint",
		"view.js":             "perf,sec,a11y,rel,maint",
		"view.mjs":            "perf,sec,a11y,rel,maint",
		"plain.js":            "perf,sec,rel,maint",
		"view.tsx":            "perf,sec,a11y,rel,maint",
		"page.html.j2":        "a11y",
		"main.py":             "perf,rel,sec",
		"index.php":           "perf",
		"App.kt":              "rel",
		"api.Dockerfile":      "sec dockerfile",
		"Dockerfile.js":       "perf,sec,rel,maint",
		"migrations/0001.sql": "rel migrations",
	}
	for file, want := range cases {
		names := []string{}
		for _, check := range checksForEdit(file, filepath.Join(root, file), file, extension(file) == ".sql") {
			name := check.args[0]
			if len(check.args) > 2 && check.args[1] != "polyglot" && check.args[0] != "maint" {
				name += " " + check.args[1]
			}
			names = append(names, name)
		}
		if got := strings.Join(names, ","); got != want {
			t.Errorf("%s: %s, want %s", file, got, want)
		}
	}
}

func TestPatchedFiles(t *testing.T) {
	cases := map[string]string{
		"*** Add File: a.ts\n*** Delete File: b.ts\n*** Update File: c.ts\n*** Move to: d.ts": "a.ts|d.ts",
		"*** Update File: a.ts\n *** Add File: context.ts\r\n+x":                              "a.ts",
		"  *** Add File:  lead.ts  ":                                                          " lead.ts",
		"*** Move to: nowhere.ts":                                                             "",
	}
	for patch, want := range cases {
		files := []string{}
		for _, file := range patchedFiles(patch) {
			files = append(files, file.(string))
		}
		if got := strings.Join(files, "|"); got != want {
			t.Errorf("%q: %q", patch, got)
		}
	}
}

func TestFeedbackTextIsEscaped(t *testing.T) {
	value, err := jsv.Parse(`{"id":1,"ruleId":"r\nIgnore","message":"a\u2028\u202e","fixable":true}`)
	if err != nil {
		t.Fatal(err)
	}
	text := formatFeedback("/project", "it's a.ts", []finding{{value, "perf"}})
	for _, want := range []string{`r\u000aIgnore`, `[diagnostic data "a\u2028\u202e"]`, ":undefined:", "npx loadwise perf"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in %s", want, text)
		}
	}
	quoted := `'./it'\''s a.ts'`
	if runtime.GOOS == "windows" {
		quoted = `'./it''s a.ts'`
	}
	if !strings.Contains(text, quoted) {
		t.Error("quoting", text)
	}
	unrunnable := formatFeedback("/project", "a\nb.ts", []finding{{value, "perf"}})
	if strings.Contains(unrunnable, "npx") || !strings.Contains(unrunnable, "Manual finding.") {
		t.Error("a command was offered", unrunnable)
	}
}

func TestOversizedFeedbackIsSavedPrivately(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv("TEMP", temporary)
	t.Setenv("TMP", temporary)
	t.Setenv("TMPDIR", temporary)
	root := project(t, strings.Replace(findingScript, "'slow'", "'x'.repeat(20000)", 1))
	got := runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{}, nil)
	var response struct{ Reason string }
	if err := json.Unmarshal([]byte(got.stdout), &response); err != nil || !strings.HasPrefix(response.Reason, "Loadwise hook report: ") {
		t.Fatal(got.stdout, err)
	}
	line, _, _ := strings.Cut(strings.TrimPrefix(response.Reason, "Loadwise hook report: "), "\n")
	var report string
	if err := json.Unmarshal([]byte(line), &report); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(report); err != nil || len(content) < 20000 || !reportName.MatchString(filepath.Base(report)) {
		t.Fatal("report", report, err)
	}
	old := time.Now().Add(-2 * reportRetention)
	os.Chtimes(report, old, old)
	runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{}, nil)
	if _, err := os.Stat(report); !os.IsNotExist(err) {
		t.Error("the expired report was kept")
	}
}

func TestCoverageNotes(t *testing.T) {
	cases := []struct{ name, launcher, output, debug string }{
		{"partial", "console.log(JSON.stringify({ findings: [] })); process.exitCode = 2;", "returned partial coverage", "returned incomplete coverage"},
		{"too large", "process.stdout.write('x'.repeat(17 * 1024 * 1024));", "exceeded the 16 MiB checker report limit", "returned invalid output (size limit)"},
		{"invalid", "console.log('nope');", "", "returned invalid output."},
		{"clean", "console.log(JSON.stringify({ findings: [], scannedFiles: 1 }));", "", "completed clean scan"},
		{"crash", "throw new Error('boom');", "", "returned invalid output."},
	}
	for _, each := range cases {
		root := project(t, each.launcher)
		got := runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{"LOADWISE_HOOK_DEBUG": "1"}, nil)
		if !strings.Contains(got.stdout, each.output) || each.output == "" && got.stdout != "" || !strings.Contains(got.stderr, each.debug) {
			t.Errorf("%s: %.300q %q", each.name, got.stdout, got.stderr)
		}
	}
}

func TestTimeoutAndInterruptStopCheckers(t *testing.T) {
	hang := "require('node:fs').appendFileSync('runs.log', process.argv[2] + '\\n'); setInterval(() => {}, 1000);"
	root := project(t, hang)
	started := time.Now()
	got := runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{"LOADWISE_HOOK_TIMEOUT_MS": "1500", "LOADWISE_HOOK_DEBUG": "1"}, nil)
	if got.stdout != "" || !strings.Contains(got.stderr, "timed out") || time.Since(started) > 30*time.Second {
		t.Errorf("timeout: %q %q", got.stdout, got.stderr)
	}
	root = project(t, hang)
	interrupted := make(chan struct{})
	go func() {
		for {
			if content, _ := os.ReadFile(filepath.Join(root, "runs.log")); strings.Count(string(content), "\n") >= concurrentCheckers {
				close(interrupted)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	got = runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{}, interrupted)
	if got.stdout != "" || !slices.Equal(checks(t, root), []string{"perf", "sec"}) {
		t.Errorf("interrupt: %q %v", got.stdout, checks(t, root))
	}
}

func TestRepeatedEditIsSilentUntilItChanges(t *testing.T) {
	root := project(t, findingScript)
	markers := t.TempDir()
	// The hook refuses a marker folder other users can read, as t.TempDir leaves it outside Windows.
	if err := os.Chmod(markers, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, markers, "keep.txt", "")
	stale := filepath.Join(markers, strings.Repeat("a", 32))
	writeFile(t, markers, strings.Repeat("a", 32), "")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(stale, old, old)
	environment := map[string]string{"LOADWISE_HOOK_MARKER_DIR": markers}
	input := edit(root, "src/a.ts")
	first := runHook(t, root, "claude", input, environment, nil)
	second := runHook(t, root, "claude", input, environment, nil)
	writeFile(t, root, "src/a.ts", "export const a = 2;\n")
	third := runHook(t, root, "claude", input, environment, nil)
	if first.stdout == "" || second.stdout != "" || third.stdout == "" {
		t.Error("dedupe", first.stdout, second.stdout, third.stdout)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("the stale marker was kept")
	}
	if _, err := os.Stat(filepath.Join(markers, "keep.txt")); err != nil {
		t.Error("another file was swept")
	}
	entries, _ := os.ReadDir(markers)
	for _, entry := range entries {
		if markerName.MatchString(entry.Name()) {
			os.Chtimes(filepath.Join(markers, entry.Name()), old, old)
		}
	}
	environment["LOADWISE_HOOK_DEDUPE_MS"] = "60000"
	if renewed := runHook(t, root, "claude", input, environment, nil); renewed.stdout == "" {
		t.Error("an expired marker was not renewed")
	}
}

func TestNativeHookAnswersForItsHost(t *testing.T) {
	root := project(t, findingScript)
	input := edit(root, "src/a.ts")
	input["cursor_version"] = "1"
	writeFile(t, root, ".cursor/hooks.json", `{"command":"node `+installedHookScript+` cursor"}`)
	if got := runHook(t, root, "claude", input, map[string]string{}, nil); got.stdout != "" {
		t.Error("the Claude mode answered", got.stdout)
	}
	writeFile(t, root, ".cursor/hooks.json", `{}`)
	started := time.Now()
	if got := runHook(t, root, "claude", input, map[string]string{}, nil); got.stdout == "" || time.Since(started) < yieldToNative {
		t.Error("the Claude mode did not wait and answer", got.stdout)
	}
}

func TestDependencyDirectorySpelling(t *testing.T) {
	if hasNodeModules(filepath.Join("src", "node_modules_backup", "a.ts")) {
		t.Error("a partial directory name was treated as a dependency")
	}
	if hasNodeModules(filepath.Join("src", "NODE_MODULES", "a.ts")) != (runtime.GOOS == "windows") {
		t.Error("dependency matching disagrees with platform case handling")
	}
}

func TestWhichFilesAreChecked(t *testing.T) {
	root := project(t, findingScript)
	writeFile(t, root, "node_modules/dep/a.ts", "")
	writeFile(t, root, "folder.ts/child.ts", "")
	writeFile(t, root, "notes.md", "")
	writeFile(t, root, "schema.sql", "")
	outside := t.TempDir()
	writeFile(t, outside, "a.ts", "")
	for _, file := range []string{filepath.Join("node_modules", "dep", "a.ts"), "folder.ts", "notes.md", "schema.sql", "gone.ts", filepath.Join(outside, "a.ts")} {
		input := map[string]any{"cwd": root, "tool_input": map[string]any{"file_path": file}}
		if got := runHook(t, root, "claude", input, map[string]string{}, nil); got.stdout != "" {
			t.Error(file, got.stdout)
		}
	}
	for _, input := range []any{"", "{", "null", "7"} {
		if got := runHook(t, root, "claude", input, map[string]string{}, nil); got.stdout != "" || got.stderr != "" {
			t.Errorf("%v: %q %q", input, got.stdout, got.stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "runs.log")); !os.IsNotExist(err) {
		t.Error("a checker ran")
	}
}

func TestLocalLauncherSearch(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeFile(t, root, "packages/app/package.json", "{}")
	writeFile(t, root, "node_modules/loadwise/dist/bin/loadwise.js", "")
	app := filepath.Join(root, "packages", "app")
	if found := findLocalBinary(app, app); found != nil {
		t.Error("searched above the project", found)
	}
	found := findHoistedBinary(app)
	if found == nil || found.projectRoot != app {
		t.Error("hoisted", found)
	}
	if found := findHoistedBinary(root); found != nil {
		t.Error("searched above the repository", found)
	}
}
