package edithook

// What the checkers inherit, which paths count as inside the project, and how they share the hook's time.

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func link(t *testing.T, name, target string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
		return
	}
	// A junction needs no privilege.
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", name, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, output)
	}
	t.Cleanup(func() { _ = os.Remove(name) })
}

func TestCheckersInheritOnlyAllowedVariables(t *testing.T) {
	t.Setenv("UNLISTED", "secret")
	t.Setenv("DATABASE_URL", "postgres://secret")
	t.Setenv("API_TOKEN", "secret")
	root := project(t, `require('node:fs').appendFileSync('env.log',
  (process.env.PATH && !('UNLISTED' in process.env) && !('DATABASE_URL' in process.env) && !('API_TOKEN' in process.env) ? 'ok' : 'leaked') + '\n');
console.log(JSON.stringify({ findings: [] }));`)
	runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{}, nil)
	content, err := os.ReadFile(filepath.Join(root, "env.log"))
	if lines := strings.Fields(string(content)); err != nil || len(lines) != 4 || slices.ContainsFunc(lines, func(line string) bool { return line != "ok" }) {
		t.Errorf("%q %v", content, err)
	}
}

func TestLinkedAndDifferentlySpelledPaths(t *testing.T) {
	root := project(t, findingScript)
	links := t.TempDir()
	alias := filepath.Join(links, "alias")
	link(t, alias, root)
	spellings := [][2]string{{alias, filepath.Join(root, "src", "a.ts")}, {root, filepath.Join(alias, "src", "a.ts")}}
	if runtime.GOOS == "windows" {
		spellings = append(spellings, [2]string{strings.ToUpper(root), filepath.Join(strings.ToLower(root), "SRC", "A.TS")})
	}
	for _, spelling := range spellings {
		input := map[string]any{"cwd": spelling[0], "tool_input": map[string]any{"file_path": spelling[1]}}
		if got := runHook(t, spelling[0], "claude", input, map[string]string{}, nil); !strings.Contains(got.stdout, "#3 r at src") {
			t.Error(spelling, got.stdout)
		}
	}
	// A link out of the project, or into node_modules, is not followed into a check.
	outside := project(t, findingScript)
	link(t, filepath.Join(root, "external"), outside)
	writeFile(t, root, "node_modules/nested/src/a.ts", "")
	writeFile(t, root, "node_modules/nested/node_modules/loadwise/bin/loadwise.js", findingScript)
	link(t, filepath.Join(links, "dependency"), filepath.Join(root, "node_modules", "nested"))
	for _, file := range []string{filepath.Join(root, "external", "src", "a.ts"), filepath.Join(links, "dependency", "src", "a.ts")} {
		input := map[string]any{"cwd": root, "tool_input": map[string]any{"file_path": file}}
		if got := runHook(t, root, "claude", input, map[string]string{}, nil); got.stdout != "" {
			t.Error(file, got.stdout)
		}
	}
}

func TestHoistedInstallIgnoresAnotherDrive(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeFile(t, root, "packages/app/package.json", "{}")
	writeFile(t, root, "packages/app/src/a.ts", "")
	writeFile(t, root, "node_modules/loadwise/bin/loadwise.js", findingScript)
	app := filepath.Join(root, "packages", "app")
	file := filepath.Join(app, "src", "a.ts")
	if got := runHook(t, app, "claude", edit(app, "src/a.ts"), map[string]string{}, nil); got.stdout == "" {
		t.Fatal("the hoisted install was not used")
	}
	away := "/elsewhere/a.ts"
	if runtime.GOOS == "windows" {
		away = `D:\external\a.ts`
		if strings.HasPrefix(strings.ToLower(app), "d:") {
			away = `C:\external\a.ts`
		}
	}
	resolve := func(path string) (string, error) {
		if path == file {
			return away, nil
		}
		return filepath.EvalSymlinks(path)
	}
	got := runHookResolving(t, app, "claude", edit(app, "src/a.ts"), map[string]string{"LOADWISE_HOOK_DEBUG": "1"}, nil, resolve)
	if got.stdout != "" || got.stderr != "" {
		t.Errorf("%q %q", got.stdout, got.stderr)
	}
}

func TestShellShimUsesOnlyAnEntryInsideThePackage(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the shim is run as it is")
	}
	root := t.TempDir()
	writeFile(t, root, "src/a.ts", "")
	writeFile(t, root, "node_modules/.bin/loadwise", "#!/bin/sh\nexit 1\n")
	writeFile(t, root, "node_modules/loadwise/package.json", `{"name":"loadwise","bin":{"loadwise":"cli.cjs"}}`)
	writeFile(t, root, "node_modules/loadwise/cli.cjs", findingScript)
	writeFile(t, root, "outside.cjs", findingScript)
	if got := runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{}, nil); got.stdout == "" {
		t.Error("the package entry was not used")
	}
	writeFile(t, root, "node_modules/loadwise/package.json", `{"name":"loadwise","bin":{"loadwise":"../../outside.cjs"}}`)
	got := runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{"LOADWISE_HOOK_DEBUG": "1"}, nil)
	if got.stdout != "" || !strings.Contains(got.stderr, "no local launcher") {
		t.Errorf("%q %q", got.stdout, got.stderr)
	}
}

func TestSlowChecksLeaveTimeForTheLaterOnes(t *testing.T) {
	root := project(t, `const checker = process.argv[2];
const beat = () => require('node:fs').appendFileSync(checker + '.beat', Date.now() + '\\n');
if (checker === 'perf' || checker === 'sec') { beat(); setInterval(beat, 50); }
else console.log(JSON.stringify({ findings: checker === 'rel' ? [] :
  [{ file: 'src/example.tsx', line: 1, ruleId: checker, id: checker, message: 'm' },
   { file: 'src/unrelated.tsx', line: 1, ruleId: 'other', id: 'other', message: 'm' }] }));`)
	writeFile(t, root, "src/example.tsx", `export const icon = <img src="icon" />;`)
	got := runHook(t, root, "claude", edit(root, "src/example.tsx"),
		map[string]string{"LOADWISE_HOOK_TIMEOUT_MS": "9000", "LOADWISE_HOOK_DEBUG": "1"}, nil)
	for _, want := range []string{"#a11y a11y", "#maint maint"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("missing %s: %q %q", want, got.stdout, got.stderr)
		}
	}
	if strings.Contains(got.stdout, "#other") || !strings.Contains(got.stderr, "perf timed out") || !strings.Contains(got.stderr, "sec timed out") {
		t.Errorf("%q %q", got.stdout, got.stderr)
	}
	// Both slow checks start in the first of three waves, so each gets about a third of the 9 s.
	lived := func(checker string) int64 {
		content, err := os.ReadFile(filepath.Join(root, checker+".beat"))
		beats := strings.Fields(string(content))
		if err != nil || len(beats) == 0 {
			t.Fatal(checker, "did not run", err)
		}
		first, _ := strconv.ParseInt(beats[0], 10, 64)
		last, _ := strconv.ParseInt(beats[len(beats)-1], 10, 64)
		return last - first
	}
	if perf, sec := lived("perf"), lived("sec"); perf-sec > 1500 || sec-perf > 1500 {
		t.Errorf("perf ran %d ms, sec %d ms", perf, sec)
	}
}

func TestASlowCheckUsesTheTimeOthersLeave(t *testing.T) {
	// sec answers after its own share of 4 s, once nothing else waits.
	root := project(t, `if (process.argv[2] === 'sec') setTimeout(() => console.log(JSON.stringify({ findings:
  [{ file: 'src/a.ts', line: 1, ruleId: 'bcrypt-low-cost', id: 'security', message: 'm' }] })), 5000);
else console.log(JSON.stringify({ findings: [] }));`)
	got := runHook(t, root, "claude", edit(root, "src/a.ts"), map[string]string{"LOADWISE_HOOK_TIMEOUT_MS": "8000"}, nil)
	if !strings.Contains(got.stdout, "#security bcrypt-low-cost") {
		t.Errorf("%q %q", got.stdout, got.stderr)
	}
}

func TestWindowsStopsReusingAnUnconfirmedPolyglotSlot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a process group stop is confirmed")
	}
	root := project(t, `const checker = process.argv[2];
require('node:fs').appendFileSync('runs.log', checker + '\n');
if (checker === 'perf' || checker === 'rel') setInterval(() => {}, 1000);
else console.log(JSON.stringify({ findings: [] }));`)
	writeFile(t, root, "src/example.py", "# input\n")
	// Without SystemRoot there is no taskkill to confirm that a checker's whole tree stopped.
	got := runHook(t, root, "claude", edit(root, "src/example.py"),
		map[string]string{"LOADWISE_HOOK_TIMEOUT_MS": "3000", "SystemRoot": ""}, nil)
	if got.stdout != "" || !slices.Equal(checks(t, root), []string{"perf", "rel"}) {
		t.Errorf("%q %v", got.stdout, checks(t, root))
	}
}
