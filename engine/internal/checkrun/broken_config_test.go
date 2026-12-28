package checkrun

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const brokenSource = "export async function load(ids: string[]) {\n  for (const id of ids) await fetch(\"/u/\" + id);\n}\n"

// A config that cannot be parsed, or that names a base or project that yields nothing, leaves the run incomplete, with one note for it and the rest of the project scanned.
func TestBrokenConfigLeavesRunIncomplete(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"fixture"}`
	workspaces := `{"name":"fixture","private":true,"workspaces":["packages/*"]}`
	cases := []struct {
		name  string
		files map[string]string
		// broken is the config the note names, slash separated; empty when every config is valid.
		broken, message string
		scanned         int
		// commands default to every kind of run; maintainability reads no project references.
		commands []string
	}{
		{name: "only a brace", files: map[string]string{"package.json": manifest, "tsconfig.json": "{\n", "src/a.ts": brokenSource},
			broken: "tsconfig.json", message: "'}' expected.", scanned: 1},
		{name: "unclosed include", files: map[string]string{"package.json": manifest,
			"tsconfig.json": `{ "compilerOptions": { "strict": true, }, "include": ["src" `, "src/a.ts": brokenSource},
			broken: "tsconfig.json", message: "']' expected.", scanned: 1},
		{name: "no usable file list", files: map[string]string{"package.json": manifest, "tsconfig.json": `{"files":[],`,
			"src/a.ts": brokenSource}, broken: "tsconfig.json", message: "'}' expected.", scanned: 1},
		{name: "jsconfig", files: map[string]string{"package.json": manifest, "jsconfig.json": `{"include":["src"`,
			"src/a.js": "export const a = 1;\n"}, broken: "jsconfig.json", message: "']' expected.", scanned: 1},
		{name: "base", files: map[string]string{"package.json": manifest, "tsconfig.json": `{"extends":"./base.json","include":["src"]}`,
			"base.json": `{ "compilerOptions": { "strict": tr`, "src/a.ts": brokenSource},
			broken: "base.json", message: "'}' expected.", scanned: 1},
		{name: "referenced project", files: map[string]string{"package.json": manifest,
			"tsconfig.json": `{"files":[],"references":[{"path":"./tsconfig.app.json"}]}`, "tsconfig.app.json": `{"include":["src"`,
			"src/a.ts": brokenSource}, broken: "tsconfig.app.json", message: "']' expected.", scanned: 1},
		{name: "one workspace package", files: map[string]string{"package.json": workspaces,
			"packages/a/package.json": `{"name":"a"}`, "packages/a/tsconfig.json": `{"include":["src"`, "packages/a/src/a.ts": brokenSource,
			"packages/b/package.json": `{"name":"b"}`, "packages/b/tsconfig.json": `{"include":["src"]}`, "packages/b/src/b.ts": brokenSource},
			broken: "packages/a/tsconfig.json", message: "']' expected.", scanned: 2},
		{name: "comments and trailing commas", files: map[string]string{"package.json": manifest,
			"tsconfig.json": "// a\n{ \"compilerOptions\": { \"strict\": true, /* b */ }, \"include\": [\"src\",], }\n", "src/a.ts": brokenSource},
			scanned: 1},
		{name: "missing base", files: map[string]string{"package.json": manifest,
			"tsconfig.json": `{"extends":"../tsconfig.missing.json","include":["src"]}`, "src/a.ts": brokenSource},
			broken: "tsconfig.json", message: "Cannot read file '{parent}tsconfig.missing.json'.", scanned: 1},
		{name: "missing base without extension", files: map[string]string{"package.json": manifest,
			"tsconfig.json": `{"extends":"./missing","include":["src"]}`, "src/a.ts": brokenSource},
			broken: "tsconfig.json", message: "File './missing' not found.", scanned: 1},
		{name: "missing base of a referenced project", files: map[string]string{"package.json": manifest,
			"tsconfig.json":     `{"files":[],"references":[{"path":"./src"},{"path":"./web"}]}`,
			"src/tsconfig.json": `{}`, "src/a.ts": brokenSource,
			"web/tsconfig.json": `{"extends":"./missing.json"}`, "web/b.ts": brokenSource},
			broken: "web/tsconfig.json", message: "Cannot read file '{project}web/missing.json'.", scanned: 2},
		{name: "missing referenced project", files: map[string]string{"package.json": manifest,
			"tsconfig.json":     `{"files":[],"references":[{"path":"./src"},{"path":"./gone"}]}`,
			"src/tsconfig.json": `{}`, "src/a.ts": brokenSource},
			broken: "tsconfig.json", message: "Cannot read file '{project}gone/tsconfig.json'.", scanned: 1,
			commands: []string{"check", "perf", "sec"}},
		{name: "extends cycle", files: map[string]string{"package.json": manifest,
			"tsconfig.json": `{"extends":"./base.json","include":["src"]}`, "base.json": `{"extends":"./tsconfig.json"}`,
			"src/a.ts": brokenSource},
			broken: "base.json", message: "Circularity detected while resolving configuration: {slashed}tsconfig.json -> {slashed}base.json -> {slashed}tsconfig.json", scanned: 1},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			project := writeProject(t, testCase.files)
			t.Chdir(project)
			note := ""
			if testCase.broken != "" {
				message := strings.NewReplacer(
					"{parent}tsconfig.missing.json", filepath.Join(project, "..", "tsconfig.missing.json"),
					"{project}web/missing.json", filepath.Join(project, "web", "missing.json"),
					"{project}gone/tsconfig.json", filepath.Join(project, "gone", "tsconfig.json"),
					"{slashed}", filepath.ToSlash(project)+"/").Replace(testCase.message)
				note = "Invalid compiler configuration " + filepath.Join(project, filepath.FromSlash(testCase.broken)) + ": " + message
			}
			commands := testCase.commands
			if commands == nil {
				commands = []string{"check", "perf", "maint", "sec"}
			}
			for _, name := range commands {
				command := []string{name}
				for _, format := range [][]string{nil, {"--json"}} {
					argv := append(append([]string{}, command...), format...)
					run := RunStandalone
					if command[0] == "check" {
						run = Run
					}
					result, err := run(Options{Cwd: project, Argv: argv, PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir())})
					if err != nil {
						t.Fatal(argv, err)
					}
					printed := result.Stdout + result.Stderr
					if note == "" {
						if strings.Contains(printed, "Invalid compiler") || result.Code == invalidInputCode {
							t.Errorf("%v: exit %d for a valid config:\n%s", argv, result.Code, printed)
						}
						continue
					}
					if result.Code != invalidInputCode {
						t.Errorf("%v: exit %d, want %d:\n%s", argv, result.Code, invalidInputCode, printed)
					}
					if count := strings.Count(result.Stderr, "Note: "+note+"\n"); count != 1 {
						t.Errorf("%v: %d notes, want one %q:\n%s", argv, count, note, result.Stderr)
					}
					if format != nil && !strings.Contains(result.Stdout, `"file": "`+testCase.broken+`"`) {
						t.Errorf("%v: the report does not list %s as skipped:\n%s", argv, testCase.broken, result.Stdout)
					}
					if command[0] == "perf" && format != nil && !strings.Contains(result.Stdout, `"scannedFiles": `+strconv.Itoa(testCase.scanned)) {
						t.Errorf("%v: want %d scanned files:\n%s", argv, testCase.scanned, result.Stdout)
					}
				}
			}
		})
	}
}

// The project the user names with -p must be sound: a missing base or reference of its own stops the checker.
func TestNamedConfigWithoutItsBaseFails(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	for name, testCase := range map[string]struct{ config, message string }{
		"base":      {`{"extends":"./missing.json","include":["src"]}`, "Cannot read file"},
		"reference": {`{"files":[],"references":[{"path":"./gone"}]}`, "Project config does not exist"},
	} {
		t.Run(name, func(t *testing.T) {
			project := writeProject(t, map[string]string{"package.json": `{"name":"fixture"}`,
				"tsconfig.json": testCase.config, "src/a.ts": brokenSource})
			t.Chdir(project)
			result, err := RunStandalone(Options{Cwd: project, Argv: []string{"perf", "-p", "tsconfig.json"},
				PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir())})
			printed := result.Stderr
			if err != nil {
				printed += err.Error()
			}
			if result.Stdout != "" || !strings.Contains(printed, testCase.message) {
				t.Errorf("want a failure naming %q, got exit %d:\n%s%s", testCase.message, result.Code, result.Stdout, printed)
			}
		})
	}
}

// The planner and maintainability both read a config, and a missing base of it is noted once.
func TestMissingBaseIsNotedOnce(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{"./.nuxt/tsconfig.json", "./.wxt/tsconfig", "@org/tsconfig/base.json"} {
		project := writeProject(t, map[string]string{"package.json": `{"name":"fixture"}`,
			"tsconfig.json": `{"extends":"` + base + `","include":["src"]}`, "src/a.ts": brokenSource})
		t.Chdir(project)
		for _, argv := range [][]string{{}, {"--json"}, {"--only", "maint"}, {"--only", "perf"}} {
			result, err := Run(Options{Cwd: project, Argv: append([]string{"check"}, argv...), PackageRoot: packageRoot,
				Getenv: modeEnvironment(t.TempDir())})
			if err != nil {
				t.Fatal(argv, err)
			}
			if count := strings.Count(result.Stderr, "until it is installed."); count != 1 {
				t.Errorf("%s %v: %d notes, want one:\n%s", base, argv, count, result.Stderr)
			}
		}
	}
}
