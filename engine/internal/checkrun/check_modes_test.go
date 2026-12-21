package checkrun

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan"
)

// modeCase is one `loadwise check` of the Node CLI on a small project, recorded from the JavaScript engine with the
// project folder written as <project>.
type modeCase struct {
	Files  map[string]string `json:"files"`
	Args   []string          `json:"args"`
	Code   int               `json:"code"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	// Baseline is the loadwise-baseline.json the run wrote.
	Baseline string `json:"baseline"`
}

func modeEnvironment(state string) func(string) string {
	return func(name string) string {
		switch name {
		case "LOADWISE_ENGINE":
			return "go"
		case "LOADWISE_NO_CACHE", "LOADWISE_SKIP_EDITOR_REFRESH", "LOADWISE_INTERNAL_RUN_HIDDEN_RULES":
			return "1"
		case "LOCALAPPDATA", "XDG_STATE_HOME":
			return state
		case "TEMP", "TMPDIR":
			return os.TempDir()
		}
		return ""
	}
}

func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	project, ok := realpath(t.TempDir())
	if !ok {
		t.Fatal("the temporary folder does not resolve")
	}
	for name, contents := range files {
		contents = strings.ReplaceAll(contents, "__DUMMY_STRIPE_LIVE__", "sk_"+"live_"+"4eC39HqLyjWZpkFakeFake1234")
		file := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return project
}

func runMode(t *testing.T, project string, args []string) *Result {
	t.Helper()
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	result, err := Run(Options{Cwd: project, Argv: append([]string{"check"}, args...), PackageRoot: packageRoot,
		Getenv: modeEnvironment(t.TempDir())})
	if err != nil {
		if failure, ok := failureOf(err); ok {
			return &Result{Stderr: failure.Stderr(), Code: failure.ExitCode}
		}
		t.Fatal(err)
	}
	return result
}

func failureOf(err error) (*plan.Error, bool) {
	var failure *plan.Error
	return failure, errors.As(err, &failure)
}

func neutralPaths(text, project string) string {
	escaped := strings.ReplaceAll(project, `\`, `\\`)
	return strings.ReplaceAll(strings.ReplaceAll(text, escaped, "<project>"), project, "<project>")
}

// The recordings were made on Windows, whose separators the expected output holds.
func TestCheckModesMatchNode(t *testing.T) {
	if filepath.Separator != '\\' {
		t.Skip("the recordings are Windows output")
	}
	recordings, err := filepath.Glob(filepath.Join("testdata", "modes", "*.json"))
	if err != nil || len(recordings) == 0 {
		t.Fatal("no recordings", err)
	}
	for _, recording := range recordings {
		data, err := os.ReadFile(recording)
		if err != nil {
			t.Fatal(err)
		}
		var recorded modeCase
		if err := json.Unmarshal(data, &recorded); err != nil {
			t.Fatal(err)
		}
		t.Run(strings.TrimSuffix(filepath.Base(recording), ".json"), func(t *testing.T) {
			project := writeProject(t, recorded.Files)
			result := runMode(t, project, recorded.Args)
			if result.Code != recorded.Code {
				t.Errorf("exit code %d, want %d", result.Code, recorded.Code)
			}
			if difference := firstDifference(neutralPaths(result.Stdout, project), recorded.Stdout); difference != "" {
				t.Errorf("stdout %s", difference)
			}
			if difference := firstDifference(neutralPaths(result.Stderr, project), recorded.Stderr); difference != "" {
				t.Errorf("stderr %s", difference)
			}
			if recorded.Baseline == "" {
				return
			}
			written, err := os.ReadFile(filepath.Join(project, defaultBaselineFileName))
			if err != nil {
				t.Fatal(err)
			}
			if difference := firstDifference(string(written), recorded.Baseline); difference != "" {
				t.Errorf("baseline %s", difference)
			}
		})
	}
}

// The saved event is what `loadwise agent pending` of the Node CLI lists, so its file must land in the inbox.
func TestCheckReviewSavesThePendingReport(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "modes", "write-baseline.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded modeCase
	if err := json.Unmarshal(data, &recorded); err != nil {
		t.Fatal(err)
	}
	project := writeProject(t, recorded.Files)
	result := runMode(t, project, []string{"--review"})
	_, after, found := strings.Cut(result.Stderr, "Alternatively, read ")
	quoted, _, ended := strings.Cut(after, " or the attached report.json")
	var receipt string
	if !found || !ended || json.Unmarshal([]byte(quoted), &receipt) != nil {
		t.Fatalf("no saved report in %q", result.Stderr)
	}
	saved, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var event struct {
		Version  int            `json:"version"`
		Command  string         `json:"command"`
		Args     []string       `json:"args"`
		ExitCode int            `json:"exitCode"`
		Report   map[string]any `json:"report"`
	}
	if err := json.Unmarshal(saved, &event); err != nil {
		t.Fatal(err)
	}
	if event.Version != 1 || event.Command != "check" || event.ExitCode != result.Code || len(event.Args) != 1 ||
		event.Report["performance"] == nil || !strings.Contains(receipt, pendingStoreSuffix) {
		t.Errorf("unexpected event %+v in %s", event, receipt)
	}
}
