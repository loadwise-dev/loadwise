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

func TestARecordedLauncherRequestIsAskedAgain(t *testing.T) {
	file := filepath.Join(t.TempDir(), "request.json")
	getenv := func(string) string { return file }
	observed.Start()
	RecordLauncher(LauncherRequest{EditorHint: &EditorHint{Directory: "project", ShowSetup: true}})
	record := observed.Stop()
	if len(record.Effects) != 1 || record.Effects[0].Name != LauncherEffect || record.Taint != "" {
		t.Fatalf("recorded %+v, taint %q", record.Effects, record.Taint)
	}
	SendLauncher(record.Effects[0].Argument, getenv)
	written, err := os.ReadFile(file)
	if err != nil || string(written) != `{"editorHint":{"directory":"project","showSetup":true}}` {
		t.Errorf("request = %q, %v", written, err)
	}
}

func TestACheckWithACrashedCheckerIsNotStored(t *testing.T) {
	observed.Start()
	RecordLauncher(LauncherRequest{CrashReport: true})
	if record := observed.Stop(); record.Taint == "" {
		t.Error("the record of a check with a crash is not tainted")
	}
}
