package checkrun

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const brokenSource = "export async function load(ids: string[]) {\n  for (const id of ids) await fetch(\"/u/\" + id);\n}\n"

// A config that cannot be parsed leaves the run incomplete, with one note for it and the rest of the project scanned.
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
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			project := writeProject(t, testCase.files)
			t.Chdir(project)
			note := ""
			if testCase.broken != "" {
				note = "Invalid compiler configuration " + filepath.Join(project, filepath.FromSlash(testCase.broken)) + ": " + testCase.message
			}
			for _, command := range [][]string{{"check"}, {"perf"}, {"maint"}, {"sec"}} {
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
