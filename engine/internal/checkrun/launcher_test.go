package checkrun

import (
	"errors"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"os"
	"path/filepath"
	"testing"
)

func TestUnexpectedFailureAsksForAReportOnlyWhenOptedIn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "request.json")
	environment := map[string]string{launcherRequestVariable: file}
	getenv := func(name string) string { return environment[name] }

	stderr, request := UnexpectedFailure(errors.New("boom"), []string{"check"}, getenv)
	request.Send(getenv)
	if stderr != "boom\n"+debugNote+"\n"+unexpectedErrorNote+"\n" {
		t.Errorf("stderr = %q", stderr)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("a run that did not opt in wrote a request: %v", err)
	}

	environment["LOADWISE_CRASH_REPORTS"] = "1"
	stderr, request = UnexpectedFailure(errors.New("boom"), []string{"check"}, getenv)
	request.Send(getenv)
	if written, err := os.ReadFile(file); stderr != "boom\n"+debugNote+"\n" || err != nil || string(written) != `{"crashReport":true}` {
		t.Errorf("stderr = %q, request = %q, %v", stderr, written, err)
	}
}

func TestLauncherCrashOptInUsesOptionsOnly(t *testing.T) {
	for _, example := range []struct {
		args []string
		want bool
	}{
		{[]string{"check", "--", "--report-crashes"}, false},
		{[]string{"check", "--workspace", "--report-crashes"}, false},
		{[]string{"maint", "--report-crashes"}, false},
		{[]string{"--concurrency", "2", "--report-crashes", "maint"}, true},
		{[]string{"check", ".", "--all-findings", "--report-crashes"}, true},
	} {
		if got := reportsCrashes(example.args, func(string) string { return "" }); got != example.want {
			t.Errorf("reportsCrashes(%q) = %v, want %v", example.args, got, example.want)
		}
	}
}

func TestARecordedEditorHintIsPrintedAgain(t *testing.T) {
	root := hintProject(t)
	observed.Start()
	RecordLauncher(LauncherRequest{EditorHint: &EditorHint{Directory: root, ShowSetup: true}})
	record := observed.Stop()
	if len(record.Effects) != 1 || record.Effects[0].Name != LauncherEffect || record.Taint != "" {
		t.Fatalf("recorded %+v, taint %q", record.Effects, record.Taint)
	}
	variables := map[string]string{"LOADWISE_PACKAGE_ROOT": root, "TEMP": root, "TMPDIR": root}
	printed := stderrOf(t, func() {
		SendLauncher(record.Effects[0].Argument, func(name string) string { return variables[name] })
	})
	if printed != generalHint {
		t.Errorf("printed %q", printed)
	}
}

func TestACheckWithACrashedCheckerIsNotStored(t *testing.T) {
	observed.Start()
	RecordLauncher(LauncherRequest{CrashReport: true})
	if record := observed.Stop(); record.Taint == "" {
		t.Error("the record of a check with a crash is not tainted")
	}
}

// The launcher decides with crashReportsWanted of launcher-request.ts and passes on only that a report is wanted.
func TestAnExplicitChoiceAboutCrashReportsWinsOverTheDestination(t *testing.T) {
	const destination = "https://key@example.com/1"
	for _, example := range []struct {
		choice, destination string
		args                []string
		want                bool
	}{
		{"", "", nil, false}, {"", destination, nil, true}, {"1", "", nil, true}, {"true", "", nil, true},
		{"0", destination, nil, false}, {"false", destination, nil, false}, {"other", destination, nil, true},
		{"0", destination, []string{"check", "--report-crashes"}, true},
	} {
		variables := map[string]string{"LOADWISE_CRASH_REPORTS": example.choice, "LOADWISE_SENTRY_DSN": example.destination}
		if got := reportsCrashes(example.args, func(name string) string { return variables[name] }); got != example.want {
			t.Errorf("reportsCrashes with %+v = %v", example, got)
		}
	}
}
