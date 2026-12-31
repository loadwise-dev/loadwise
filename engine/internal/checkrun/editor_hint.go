package checkrun

import (
	"fmt"
	"os"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/editorsetup"
)

// processStarted stands for the start of the check: a watch that re-armed its signal since then has seen the change.
var processStarted = time.Now()

// printEditorHint words the editor setup hint. Only a check on a terminal has one.
func printEditorHint(hint EditorHint, getenv func(string) string) {
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	env := &editorsetup.Env{Cwd: cwd, PackageRoot: getenv("LOADWISE_PACKAGE_ROOT"), RegisteredSignals: registeredSignals,
		SignalDirectory: func(root string) (string, bool) { return EditorSignalDirectory(root, getenv) }}
	if text := env.SetupHint(hint.Directory, processStarted, hint.ShowSetup); text != "" {
		fmt.Fprintln(os.Stderr, text)
	}
}
