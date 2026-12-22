package checkrun

import (
	"errors"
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
	if stderr != "boom\n"+unexpectedErrorNote+"\n" {
		t.Errorf("stderr = %q", stderr)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("a run that did not opt in wrote a request: %v", err)
	}

	environment["LOADWISE_CRASH_REPORTS"] = "1"
	stderr, request = UnexpectedFailure(errors.New("boom"), []string{"check"}, getenv)
	request.Send(getenv)
	if written, err := os.ReadFile(file); stderr != "boom\n" || err != nil || string(written) != `{"crashReport":true}` {
		t.Errorf("stderr = %q, request = %q, %v", stderr, written, err)
	}
}
