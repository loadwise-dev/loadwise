package checkrun

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
)

// modeCase is one `loadwise check` of the Node CLI on a small project, recorded from the JavaScript engine with the
// project folder written as <project>.
type modeCase struct {
	Files map[string]string `json:"files"`
	// Committed are the files whose text in the project's only commit differs from Files; nil without a repository.
	Committed map[string]string `json:"committed"`
	Args      []string          `json:"args"`
	Code      int               `json:"code"`
	Stdout    string            `json:"stdout"`
	Stderr    string            `json:"stderr"`
	// Baseline is the loadwise-baseline.json the run wrote.
	Baseline string `json:"baseline"`
}

func modeEnvironment(state string) func(string) string {
	return func(name string) string {
		switch name {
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

// commitProject commits the project with the Committed texts and leaves Files as uncommitted changes.
func commitProject(t *testing.T, project string, recorded modeCase) {
	t.Helper()
	write := func(files map[string]string) {
		for name, contents := range files {
			if err := os.WriteFile(filepath.Join(project, filepath.FromSlash(name)), []byte(contents), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(recorded.Committed)
	for _, arguments := range [][]string{{"init", "-q"}, {"add", "-A"},
		{"-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-q", "--no-gpg-sign", "-m", "base"}} {
		command := exec.Command("git", append([]string{"-C", project, "-c", "core.autocrlf=false", "-c", "core.hooksPath="}, arguments...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", arguments, err, output)
		}
	}
	write(recorded.Files)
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
	text = strings.ReplaceAll(strings.ReplaceAll(text, escaped, "<project>"), project, "<project>")
	// The scan notes name files with forward slashes.
	return strings.ReplaceAll(text, filepath.ToSlash(project), "<project>")
}

// forThisSystem rewrites the separators of a recorded stream, plain or JSON, for the system the test runs on.
func forThisSystem(recorded string) string {
	return winrecording.Paths(winrecording.Paths(recorded, `\\`), `\`)
}

// Keep the historical Node captures intact. Specify intentional changes only for
// the modes that exercise the new help, skipped checker or review guidance.
func currentModeOutput(name, recorded string) string {
	switch name {
	case "help":
		recorded = strings.Replace(recorded, "The scan leaves source files untouched.",
			"Source files stay unchanged unless you apply fixes in --tui.", 1)
		recorded = strings.Replace(recorded, "Browse findings interactively in the terminal (keys, search, diffs, safe fixes)",
			"Browse findings, review diffs and apply selected fixes in the terminal", 1)
		return strings.Replace(recorded, "Report loadwise-reviewed comments that dismiss nothing (full scan)",
			"Report unused loadwise-reviewed comments and dismissed.json entries (full scan)", 1)
	case "changed-no-config", "changed-staged-nothing", "no-sources", "write-baseline-skipped-checker":
		recorded = strings.Replace(recorded, "== Accessibility ==\n", "Accessibility skipped (no frontend sources).\n", 1)
	}
	switch name {
	case "markup-without-config", "no-sources":
		recorded = strings.Replace(recorded, "== Maintainability ==\nNo result: the maintainability checker failed (exit code 2); see the notes below.\n",
			"Maintainability skipped (no supported sources).\n", 1)
	}
	// Each of these folders has no script, so every checker without a run is named with that reason and no advice to add a
	// config.
	const noScripts = " skipped (no JavaScript or TypeScript files).\n"
	switch name {
	case "changed-no-config":
		recorded = strings.Replace(recorded, "\n== Reliability ==\n", "\nPerformance"+noScripts+"\n== Reliability ==\n", 1)
		recorded = strings.Replace(recorded, "\nAccessibility skipped", "\nSecurity"+noScripts+"\nAccessibility skipped", 1)
	case "file-checks-without-config":
		recorded = strings.Replace(recorded, "\n== Security ==\n", "\nPerformance"+noScripts+"\n== Security ==\n", 1)
	case "markup-without-config":
		recorded = strings.Replace(recorded, "\nMaintainability skipped (no supported sources).\n",
			"\nReliability"+noScripts+"\nMaintainability skipped (no supported sources).\n\nSecurity"+noScripts, 1)
	}
	switch name {
	case "changed-no-config", "file-checks-without-config", "markup-without-config":
		recorded = strings.Replace(recorded, "\nTo include the skipped checkers, run loadwise from the folder that holds the tsconfig.json or jsconfig.json, or add one to the project.\n", "", 1)
	}
	const lineForm = "For supported source findings, add // loadwise-reviewed <rule-id> -- <reason> on the line above. "
	otherForm := ""
	switch name {
	case "invalid-limits", "unused-dismissals":
		otherForm = "Between JSX children, write {/* loadwise-reviewed <rule-id> -- <reason> */} instead. "
	case "markup-without-config":
		otherForm = "In Vue and HTML templates, write <!-- loadwise-reviewed <rule-id> -- <reason> --> instead. "
	}
	hint := lineForm + otherForm + "To disable a rule, set it to \"off\" in the checker's rules config.\n"
	switch name {
	case "changed-only-contracts", "changed-rel-contracts", "only-a11y", "unused-dismissals":
		return strings.Replace(recorded, "\nReview the findings above.", "\n"+hint+"\nReview the findings above.", 1)
	case "changed-no-config", "invalid-limits", "markup-without-config":
		return strings.Replace(recorded, "\nTotal:", "\n"+hint+"\nTotal:", 1)
	}
	return recorded
}

func currentModeStderr(name, recorded string) string {
	const unknownReviews = "src/c.ts:4: Unknown rule \"n-plus-one\" in loadwise-reviewed comment.\n" +
		"src/c.ts:9: Unknown rule \"eval-usage\" in loadwise-reviewed comment.\n"
	switch name {
	case "markup-without-config", "no-sources":
		recorded = strings.Replace(recorded, model.NoSupportedSources+"\n",
			"Note: no source files for maintainability in <project>; skipped the maintainability checker.\n", 1)
	}
	switch name {
	case "file-checks-without-config", "markup-without-config":
		recorded = strings.Replace(recorded, "in <project>; skipped the", "in <project>, which has no JavaScript or TypeScript sources; skipped the", 1)
	}
	switch name {
	case "baseline-edited-json", "baseline-missing", "baseline", "confidence", "refresh-min-impact",
		"unused-dismissals-markdown", "unused-dismissals", "write-baseline":
		return unknownReviews + recorded
	case "only-perf-maint-workspace":
		return strings.ReplaceAll(unknownReviews, "src/c.ts", "packages/a/src/c.ts") + recorded
	case "no-sources", "only-rel-no-sources":
		return `Note: No inputs were found in config file '<project>/tsconfig.json'. Specified 'include' paths were '["src"]' and 'exclude' paths were '[]'.` + "\n" + recorded
	}
	return recorded
}

// currentModeCode is the exit status of a mode, where maintainability with nothing to check no longer fails the check.
func currentModeCode(name string, recorded int) int {
	if name == "markup-without-config" {
		return thresholdMetCode
	}
	return recorded
}

func TestCheckModesMatchNode(t *testing.T) {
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
		if err := json.Unmarshal(winrecording.Version(data), &recorded); err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(recording), ".json")
		t.Run(name, func(t *testing.T) {
			project := writeProject(t, recorded.Files)
			if recorded.Committed != nil {
				commitProject(t, project, recorded)
			}
			result := runMode(t, project, recorded.Args)
			if want := currentModeCode(name, recorded.Code); result.Code != want {
				t.Errorf("exit code %d, want %d", result.Code, want)
			}
			if difference := firstDifference(neutralPaths(result.Stdout, project), forThisSystem(currentModeOutput(name, recorded.Stdout))); difference != "" {
				t.Errorf("stdout %s", difference)
			}
			if difference := firstDifference(neutralPaths(result.Stderr, project), forThisSystem(currentModeStderr(name, recorded.Stderr))); difference != "" {
				t.Errorf("stderr %s", difference)
			}
			if recorded.Baseline == "" {
				return
			}
			written, err := os.ReadFile(filepath.Join(project, defaultBaselineFileName))
			if err != nil {
				t.Fatal(err)
			}
			if difference := firstDifference(string(written), forThisSystem(recorded.Baseline)); difference != "" {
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
