package checkrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// recordingsVariable names a folder of <mode>/<repo>.json recordings of Node's `loadwise check`: what runPillars
// resolved to, the stderr written before, and the final stdout, stderr and exit status.
const recordingsVariable = "LOADWISE_CHECK_RECORDINGS"

type recordedRun struct {
	Code              int     `json:"code"`
	Stdout            string  `json:"stdout"`
	Stderr            string  `json:"stderr"`
	HasAutomaticFixes bool    `json:"hasAutomaticFixes"`
	FindingCount      *int    `json:"findingCount"`
	NotApplicable     *string `json:"notApplicable"`
}

type recording struct {
	Cwd    string            `json:"cwd"`
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env"`
	Notes  string            `json:"notes"`
	Runs   []*recordedRun    `json:"runs"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Code   int               `json:"code"`
}

func TestCheckOutputMatchesRecordings(t *testing.T) {
	root := os.Getenv(recordingsVariable)
	if root == "" {
		t.Skip(recordingsVariable + " is not set")
	}
	files, err := filepath.Glob(filepath.Join(root, "*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	compared := 0
	for _, file := range files {
		if strings.HasSuffix(file, ".record.json") {
			continue
		}
		name := filepath.Base(filepath.Dir(file)) + "/" + strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var recorded recording
			if err := json.Unmarshal(data, &recorded); err != nil {
				t.Fatal(err)
			}
			result, err := checkOutputOf(&recorded)
			var notCovered *Unsupported
			if errors.As(err, &notCovered) {
				t.Skip(err)
			}
			if err != nil {
				t.Fatal(err)
			}
			compared++
			if result.Code != recorded.Code {
				t.Errorf("exit code %d, want %d", result.Code, recorded.Code)
			}
			if difference := firstDifference(result.Stdout, recorded.Stdout); difference != "" {
				t.Errorf("stdout %s", difference)
			}
			if difference := firstDifference(result.Stderr, recorded.Stderr); difference != "" {
				t.Errorf("stderr %s", difference)
			}
		})
	}
	if compared == 0 {
		t.Fatal("no recording was compared")
	}
}

// checkOutputOf runs checkOutput on a recording's runs, with the parsed command line and the recorded notes.
func checkOutputOf(recorded *recording) (*Result, error) {
	getenv := func(name string) string {
		switch name {
		case "LOADWISE_ENGINE":
			return "go"
		case "LOADWISE_SKIP_EDITOR_REFRESH":
			return "1"
		}
		return recorded.Env[name]
	}
	check, err := lwconfig.ParseCommandLine(recorded.Argv, recorded.Cwd, getenv)
	if err != nil {
		return nil, err
	}
	built := &plan.Plan{Check: check, Directory: check.Directory}
	if recorded.Notes != "" {
		built.Notes = []string{strings.TrimSuffix(recorded.Notes, "\n")}
	}
	context := &Context{
		Options: Options{Cwd: recorded.Cwd, Argv: recorded.Argv, Getenv: getenv},
		Plan:    built,
		Env:     newEnv(recorded.Cwd, nil),
		Getenv:  getenv,
	}
	runs := make([]*text.ChildRun, len(recorded.Runs))
	for index, run := range recorded.Runs {
		if run == nil {
			continue
		}
		if run.NotApplicable != nil {
			runs[index], err = context.notApplicableRun(check.Selected[index], *run.NotApplicable)
			if err != nil {
				return nil, err
			}
			if runs[index].Stderr != run.Stderr || runs[index].Code != run.Code || run.Stdout != "" {
				return nil, errors.New("notApplicableRun differs from the recorded run")
			}
			continue
		}
		runs[index] = &text.ChildRun{
			Code:              run.Code,
			Stdout:            run.Stdout,
			Stderr:            run.Stderr,
			HasAutomaticFixes: run.HasAutomaticFixes,
			FindingCount:      run.FindingCount,
		}
	}
	return context.checkOutput(runs, nil)
}

func firstDifference(got, want string) string {
	if got == want {
		return ""
	}
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(want, "\n")
	for index := 0; index < max(len(gotLines), len(wantLines)); index++ {
		var gotLine, wantLine string
		if index < len(gotLines) {
			gotLine = gotLines[index]
		}
		if index < len(wantLines) {
			wantLine = wantLines[index]
		}
		if gotLine != wantLine || index >= len(gotLines) || index >= len(wantLines) {
			return fmt.Sprintf("line %d\n  got:  %q\n  want: %q", index+1, gotLine, wantLine)
		}
	}
	return "differs in bytes"
}

func TestDedupeMissingBaseNotes(t *testing.T) {
	plain := "Note: File '@org/tsconfig/base.json' not found. Checked with this config's own settings until it is installed.\n"
	jsx := "Note: tsconfig.json(2,3) File '@org/tsconfig/base.json' not found. Checked with this config's own settings and JSX enabled until it is installed.\n"
	other := "Note: File 'x.json' not found. Checked with this config's own settings until it is installed.\r\n"
	runs := []*text.ChildRun{
		{Stderr: "first\n" + plain + other},
		nil,
		{Stderr: jsx + "Note: unrelated\n" + other},
		{Stderr: "mid " + plain},
	}
	got := dedupeMissingBaseNotes(runs)
	want := []string{"first\n" + jsx + other, "", "Note: unrelated\n", "mid " + plain}
	for index, run := range got {
		if run == nil {
			if runs[index] != nil {
				t.Errorf("run %d became nil", index)
			}
			continue
		}
		if run.Stderr != want[index] {
			t.Errorf("run %d stderr %q, want %q", index, run.Stderr, want[index])
		}
	}
	if got[3] != runs[3] {
		t.Error("an unchanged run was copied")
	}
}

func TestMissingBaseNoteLineEnds(t *testing.T) {
	note := "Note: File 'a' not found. Checked with this config's own settings until it is installed."
	for _, test := range []struct {
		text string
		ends []int
	}{
		{note, []int{len(note)}},
		{note + "\r\n", []int{len(note) + 2}},
		{note + "\rx", []int{len(note)}},
		{note + "\r\r", []int{len(note) + 1}},
		{note + "\u2028" + note, []int{len(note), 2*len(note) + 3}},
		{note + "x", nil},
		{"\r" + note, []int{len(note) + 1}},
	} {
		var ends []int
		for _, found := range missingBaseNotes(test.text) {
			ends = append(ends, found.end)
		}
		if !slices.Equal(ends, test.ends) {
			t.Errorf("%q: ends %v, want %v", test.text, ends, test.ends)
		}
	}
}

func TestIsAgentSession(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{}, false},
		{map[string]string{"CURSOR_AGENT": "1"}, true},
		{map[string]string{"CURSOR_AGENT": "1", "LOADWISE_AGENT": "0"}, false},
		{map[string]string{"AI_AGENT": " Disabled "}, false},
		{map[string]string{"AI_AGENT": "claude"}, true},
		{map[string]string{"CODEX_TOOL_CALL_ID": "x", "CODEX_THREAD_ID": " "}, false},
		{map[string]string{"CODEX_TOOL_CALL_ID": "x", "CODEX_THREAD_ID": "y"}, true},
	} {
		env := test.env
		context := &Context{Options: Options{Getenv: func(name string) string { return env[name] }}}
		context.Getenv = context.Options.Getenv
		if got := context.isAgentSession(); got != test.want {
			t.Errorf("%v: %v, want %v", env, got, test.want)
		}
	}
}

func TestNotifyEditorDeletesSignals(t *testing.T) {
	temp, root := t.TempDir(), t.TempDir()
	env := map[string]string{"TEMP": temp, "TMPDIR": temp}
	context := &Context{Options: Options{Cwd: root}, Getenv: func(name string) string { return env[name] }}
	signals, ok := context.signalDirectory(root)
	if !ok {
		t.Fatal("no signal directory")
	}
	if err := os.Mkdir(signals, 0o700); err != nil {
		t.Fatal(err)
	}
	signal := filepath.Join(signals, "watch-"+strings.Repeat("0a", 16))
	other := filepath.Join(signals, "watch-other")
	for _, file := range []string{signal, other} {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env["LOADWISE_SKIP_EDITOR_REFRESH"] = "1"
	context.notifyEditor(root)
	if _, err := os.Stat(signal); err != nil {
		t.Fatal("refreshed although LOADWISE_SKIP_EDITOR_REFRESH=1")
	}
	delete(env, "LOADWISE_SKIP_EDITOR_REFRESH")
	context.notifyEditor(root)
	if _, err := os.Stat(signal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("signal kept: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
}

func TestCheckOutputDeduplicatesNoFrontendSourcesNote(t *testing.T) {
	root := t.TempDir()
	getenv := func(name string) string {
		if name == "LOADWISE_SKIP_EDITOR_REFRESH" {
			return "1"
		}
		return ""
	}
	note := "Note: no frontend sources (JSX, HTML, Vue, Svelte or Angular templates) in " + root +
		"; skipped the accessibility checker."
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			argv := []string{"check", "--only", "a11y"}
			if format == "json" {
				argv = append(argv, "--json")
			}
			check, err := lwconfig.ParseCommandLine(argv, root, getenv)
			if err != nil {
				t.Fatal(err)
			}
			ctx := &Context{
				Options: Options{Cwd: root, Argv: argv, Getenv: getenv},
				Plan:    &plan.Plan{Check: check, Directory: check.Directory, Notes: []string{note}},
				Env:     newEnv(root, nil),
				Getenv:  getenv,
			}
			run, err := ctx.notApplicableRun("a11y", noFrontendSources)
			if err != nil {
				t.Fatal(err)
			}
			result, err := ctx.checkOutput([]*text.ChildRun{run}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(result.Stderr, note); got != 1 {
				t.Fatalf("note appeared %d times in stderr %q, want 1", got, result.Stderr)
			}
		})
	}
}

func TestCheckSupportedAllowsColorAndStdoutTTYButNotEditorSetup(t *testing.T) {
	root := t.TempDir()
	argv := []string{"check", "--only", "perf"}
	check, err := lwconfig.ParseCommandLine(argv, root, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		stdoutTTY bool
		stderrTTY bool
		env       map[string]string
		wantErr   bool
	}{
		{
			name:    "FORCE_COLOR=1 piped stays in Go",
			env:     map[string]string{"FORCE_COLOR": "1"},
			wantErr: false,
		},
		{
			name:    "NO_COLOR=1 piped stays in Go",
			env:     map[string]string{"NO_COLOR": "1"},
			wantErr: false,
		},
		{
			name:      "StdoutTTY only stays in Go",
			stdoutTTY: true,
			stderrTTY: false,
			wantErr:   false,
		},
		{
			name:      "StdoutTTY and StderrTTY with CI=1 stays in Go",
			stdoutTTY: true,
			stderrTTY: true,
			env:       map[string]string{"CI": "1"},
			wantErr:   false,
		},
		{
			name:      "StdoutTTY and StderrTTY interactive falls back for editor setup hint",
			stdoutTTY: true,
			stderrTTY: true,
			wantErr:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := tc.env
			getenv := func(name string) string { return env[name] }
			ctx := &Context{
				Options: Options{
					Cwd:       root,
					Argv:      argv,
					Getenv:    getenv,
					StdoutTTY: tc.stdoutTTY,
					StderrTTY: tc.stderrTTY,
				},
				Plan:   &plan.Plan{Check: check, Directory: check.Directory},
				Getenv: getenv,
			}
			err := ctx.checkSupported(check)
			if tc.wantErr && err == nil {
				t.Fatal("expected unsupported error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
