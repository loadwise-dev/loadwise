package polyglotcli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/polyglot"
)

var packageRoot, _ = filepath.Abs("../../..")

// project writes files into a new folder, whose path is real so that it matches what the parser reports.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func requireAstGrep(t *testing.T) {
	t.Helper()
	if polyglot.Binary(packageRoot) == "" {
		t.Skip("the ast-grep binary is not installed")
	}
}

func execute(directory, pillar string, args ...string) Output {
	home := filepath.Join(directory, "..", "home")
	getenv := func(name string) string {
		switch name {
		case "HOME", "USERPROFILE", "XDG_STATE_HOME":
			return home
		case "LOADWISE_SKIP_EDITOR_REFRESH":
			return "1"
		}
		return ""
	}
	return Execute(Invocation{Pillar: pillar, Args: args, Cwd: directory, PackageRoot: packageRoot, Getenv: getenv})
}

type expectation struct {
	Code    int `json:"code"`
	Scanned int `json:"scanned"`
	// Findings are whole: message, review reason, impact, example, level and id.
	Findings []map[string]any `json:"findings"`
	// Skipped is "file: reason" of each skipped file, sorted.
	Skipped []string `json:"skipped"`
}

type projectCase struct {
	Name  string            `json:"name"`
	Files map[string]string `json:"files"`
	Perf  expectation       `json:"perf"`
	Rel   expectation       `json:"rel"`
	Sec   expectation       `json:"sec"`
	// Directories are the project's empty folders, such as the .git that turns on .gitignore.
	Directories []string `json:"directories"`
}

// The cases are the projects of the former TypeScript tests with what they reported for them: every rule's positive
// and negative shapes, parse errors and their retries, ignored paths and configured levels.
func TestProjects(t *testing.T) {
	requireAstGrep(t)
	data, err := os.ReadFile("testdata/projects.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []projectCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for index, current := range cases {
		t.Run(fmt.Sprintf("%03d %s", index, current.Name), func(t *testing.T) {
			t.Parallel()
			directory := project(t, current.Files)
			for _, name := range current.Directories {
				if err := os.MkdirAll(filepath.Join(directory, filepath.FromSlash(name)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for pillar, want := range map[string]expectation{Performance: current.Perf, Reliability: current.Rel,
				Security: current.Sec} {
				output := execute(directory, pillar, ".", "--json", "--include-contextual")
				got := read(t, output)
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s:\n got %v\nwant %v\n%s", pillar, got, want, output.Stderr)
				}
			}
		})
	}
}

func read(t *testing.T, output Output) expectation {
	got := expectation{Code: output.Code}
	if !strings.HasPrefix(output.Stdout, "{") {
		return got
	}
	var report struct {
		ScannedFiles int              `json:"scannedFiles"`
		SkippedFiles json.RawMessage  `json:"skippedFiles"`
		Findings     []map[string]any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(output.Stdout), &report); err != nil {
		t.Fatal(err)
	}
	got.Scanned, got.Findings, got.Skipped = report.ScannedFiles, report.Findings, []string{}
	var skipped []struct {
		File   string `json:"file"`
		Reason string `json:"reason"`
	}
	// A scan that skipped nothing reports 0, or nothing under `sec`.
	if json.Unmarshal(report.SkippedFiles, &skipped) == nil {
		for _, file := range skipped {
			got.Skipped = append(got.Skipped, file.File+": "+file.Reason)
		}
		slices.Sort(got.Skipped)
	}
	return got
}

func TestCommandLine(t *testing.T) {
	directory := project(t, map[string]string{"notes.txt": "text\n"})
	for _, test := range []struct {
		name, pillar string
		args         []string
		stdout       string
		stderr       string
		code         int
	}{
		{"perf help", Performance, []string{"--help"}, "Usage: loadwise perf polyglot <paths...>", "", 0},
		{"rel help", Reliability, []string{"-h"}, "Usage: loadwise rel polyglot <paths...>", "", 0},
		{"sec help", Security, []string{"--help"}, "loadwise sec polyglot <paths...> [--format", "", 0},
		{"no paths", Performance, nil, "", "Pass at least one file or directory to polyglot.", 2},
		{"no paths, sec", Security, []string{"--json"}, "", "Pass at least one file or directory to polyglot.", 2},
		{"missing", Performance, []string{"missing.rs"}, "", "Polyglot input does not exist: ", 2},
		{"unsupported", Performance, []string{"notes.txt"}, "",
			"Expected a directory or a .py, .go, .java, .cs, .rs, .php or .rb file: ", 2},
		{"reliability types", Reliability, []string{"notes.txt"}, "", ".cs, .rs, .kt or .kts file: ", 2},
		{"security types", Security, []string{"notes.txt"}, "", ".java, .cs or .rs file: ", 2},
		{"unknown option", Performance, []string{"--jsn", "."}, "",
			"Unknown option --jsn. Did you mean --json? Run loadwise perf polyglot --help for the options.", 2},
		{"impact", Reliability, []string{".", "--min-impact", "huge"}, "", "--min-impact must be one of", 2},
		{"format", Security, []string{".", "--format", "xml"}, "", "--format", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			output := execute(directory, test.pillar, test.args...)
			if output.Code != test.code || !strings.Contains(output.Stdout, test.stdout) ||
				!strings.Contains(output.Stderr, test.stderr) {
				t.Errorf("code %d\nstdout %q\nstderr %q", output.Code, output.Stdout, output.Stderr)
			}
		})
	}
}

func TestAMissingBinarySkipsTheInputs(t *testing.T) {
	directory := project(t, map[string]string{"clean.py": "def ok(): return 1\n"})
	t.Setenv("LOADWISE_AST_GREP_DIR", "")
	for _, pillar := range []string{Performance, Reliability, Security} {
		output := Execute(Invocation{Pillar: pillar, Args: []string{"clean.py", "--json"}, Cwd: directory,
			PackageRoot: directory, Getenv: func(string) string { return "" }})
		got := read(t, output)
		want := expectation{Code: 2, Findings: []map[string]any{}, Skipped: []string{"clean.py: " + unavailableReason}}
		if !reflect.DeepEqual(got, want) || !strings.Contains(output.Stderr, "npm install --include=optional") {
			t.Errorf("%s: %+v\n%s\n%s", pillar, got, output.Stdout, output.Stderr)
		}
	}
}

func TestDirectoryInputsAvoidUnnecessaryWalks(t *testing.T) {
	// Stop at binary lookup to distinguish the CLI's directory reads from the parser's.
	t.Setenv("LOADWISE_AST_GREP_DIR", "")
	directory := project(t, map[string]string{
		"generated/nested/README.md": "No sources here.",
		"ignored.json":               `{"ignore":["generated"]}`,
		"empty.json":                 `{"ignore":[]}`,
	})
	for _, test := range []struct {
		config   string
		wantCode int
	}{
		{"empty.json", 2},
		{"ignored.json", 0},
	} {
		observed.Start()
		output := Execute(Invocation{Pillar: Performance, Cwd: directory, PackageRoot: directory,
			Args: []string{"generated", "--json", "--loadwise-config", test.config}, Getenv: func(string) string { return "" }})
		record := observed.Stop()
		if output.Code != test.wantCode || output.Threw {
			t.Errorf("%s: %+v", test.config, output)
		}
		if record.Paths[filepath.Join(directory, "generated")]&observed.Content != 0 {
			t.Errorf("%s: listed the input directory", test.config)
		}
	}
}

func TestExclusionBatches(t *testing.T) {
	for _, test := range []struct {
		name     string
		items    []string
		excluded []string
		budget   int
		want     [][]string
	}{
		{"one batch", []string{"a.py"}, []string{"b[1].py", "c?.py"}, 1000,
			[][]string{{`--globs=!/b\[1\].py`, `--globs=!/c\?.py`}}},
		// The half whose names are all excluded needs no process; the other keeps it out with its prefix.
		{"split by prefix", []string{"keep.py"}, []string{"aaaaaaaaaa.py", "bbbbbbbbbb.py"}, 45,
			[][]string{{"--globs=!/a*", "--globs=!/bbbbbbbbbb.py"}}},
		{"nothing fits", []string{"a.py"}, []string{"b.py"}, 5, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := exclusionBatches("/p", test.items, test.excluded, test.budget)
			if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", test.want) {
				t.Errorf("got %q", got)
			}
		})
	}
}

func TestBatchInputs(t *testing.T) {
	got := batchInputs(10, []string{"aaaa", "bbbb", "cccccccccccccccccccc", "d"})
	want := [][]string{{"aaaa", "bbbb"}, {"cccccccccccccccccccc"}, {"d"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestRuleDocuments(t *testing.T) {
	documents := splitDocuments("id: a\r\n---\r\nid: b\nignores:\n  - '**/*_test.go'\n--- \nid: c\n")
	if len(documents) != 3 {
		t.Fatalf("%q", documents)
	}
	for file, want := range map[string]bool{"C:/p/x_test.go": true, "C:/p/x.go": false} {
		if ignored, err := ignoresFile(documents[1], file); err != nil || ignored != want {
			t.Errorf("%s: %v %v", file, ignored, err)
		}
	}
}

// makeLink links a folder: a junction on Windows, which needs no privilege and which Go does not call a symlink.
func makeLink(t *testing.T, target, link string) {
	t.Helper()
	var err error
	if runtime.GOOS == "windows" {
		err = exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
	} else {
		err = os.Symlink(target, link)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestLinkedFolders(t *testing.T) {
	directory := project(t, map[string]string{"Target/a.py": "", "walked/b.py": "", "walked/skip.py": ""})
	link := filepath.Join(directory, "walked", "target-link")
	makeLink(t, filepath.Join(directory, "Target"), link)
	// A spelling through a link keeps the link's name.
	got, err := diskCasedPath(filepath.Join(link, "a.py"))
	if err != nil || got != filepath.Join(link, "a.py") {
		t.Errorf("%q %v", got, err)
	}
	// A walk for the ignore list does not go through a link.
	env, _ := checkrun.CommandEnv(directory, func(string) string { return "" })
	found, err := collectNonIgnored(ScanRequest{Env: env, Extensions: sharedExtensions,
		IsIgnored: func(file string, _ bool) bool { return filepath.Base(file) == "skip.py" }},
		filepath.Join(directory, "walked"))
	if err != nil || !slices.Equal(found.items, []string{filepath.Join(directory, "walked", "b.py")}) {
		t.Errorf("%q %v", found.items, err)
	}
}
