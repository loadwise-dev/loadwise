package checkrun

// What follows a check the Go CLI ran itself: the editor setup hint, and the crash report, which the Node launcher sends
// because only it knows the user's destination (lib/shared/system/sentry.ts).

import (
	"encoding/json"
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

// launcherRequestVariable names the file the launcher reads the request from (lib/shared/system/launcher-request.ts).
const launcherRequestVariable = "LOADWISE_LAUNCHER_REQUEST"

// LauncherRequest is what is left to do once the check has printed; the zero value asks for nothing.
type LauncherRequest struct {
	EditorHint *EditorHint `json:"editorHint,omitempty"`
	// CrashReport is set for an unexpected failure of a run that opted in to crash reports. A report never carries
	// the error's text, so none is handed over.
	CrashReport bool `json:"crashReport,omitempty"`
}

// EditorHint is what the editor setup hint is about.
type EditorHint struct {
	Directory string `json:"directory"`
	ShowSetup bool   `json:"showSetup"`
}

// Send prints the hint and writes the crash request for the launcher; an engine run without a launcher has nowhere to
// write it. A failure to write must not change the check's result.
func (request LauncherRequest) Send(getenv func(string) string) {
	if request.EditorHint != nil {
		printEditorHint(*request.EditorHint, getenv)
	}
	file := getenv(launcherRequestVariable)
	if file == "" || !request.CrashReport {
		return
	}
	if encoded, err := json.Marshal(LauncherRequest{CrashReport: true}); err == nil {
		_ = os.WriteFile(file, encoded, 0o600)
	}
}

// UnexpectedFailure is what a check that failed unexpectedly prints before it exits with 2.
func UnexpectedFailure(failure error, argv []string, getenv func(string) string) (string, LauncherRequest) {
	stderr := text.TerminalSafe(failure.Error()) + "\n"
	if isExpectedCheckerError(failure.Error()) {
		return stderr, LauncherRequest{}
	}
	stderr += debugNote + "\n"
	if reportsCrashes(argv, getenv) {
		return stderr, LauncherRequest{CrashReport: true}
	}
	return stderr + unexpectedErrorNote + "\n", LauncherRequest{}
}
