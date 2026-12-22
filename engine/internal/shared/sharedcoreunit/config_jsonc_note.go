// Port of lib/shared/config-jsonc-note.ts.
package sharedcoreunit

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// loadwise.config.jsonc is loaded only when it is the folder's sole config, so beside a loadwise.config.json it would
// silently lose its policy. One stderr note says which file was ignored and how to select it.

// collectFixSignals of reporting/automatic-fix-signal.ts, which stays in Node.
const collectFixSignals = "LOADWISE_INTERNAL_COLLECT_FIX_SIGNALS"

// `loadwise check` starts one child process per checker and relays their stderr, and the children
// carry this variable; only the parent run speaks so the note appears once.
func isCheckerChild() bool {
	_, isSet := os.LookupEnv(collectFixSignals)
	return isSet
}

func isFile(fileSystem vfs.FS, filename string) bool {
	info := fileSystem.Stat(filename)
	return info != nil && info.Mode().IsRegular()
}

// noteIgnoredJsoncConfig: notedDirectories of the TS is a module-level set; the Go side has no package-level state, so
// the caller owns the set (one per loadSettings call).
func noteIgnoredJsoncConfig(fileSystem vfs.FS, notedDirectories *jskit.Set[string], directory string, jsonFileName string, jsoncFileName string, configFlag string) {
	if isCheckerChild() || notedDirectories.Has(directory) {
		return
	}
	if !isFile(fileSystem, nodeJoin(directory, jsonFileName)) || !isFile(fileSystem, nodeJoin(directory, jsoncFileName)) {
		return
	}
	notedDirectories.Add(directory)
	observed.Stderr("Note: " + jsoncFileName + " is ignored because " + jsonFileName + " in the same folder takes precedence. " +
		"Remove one of them, or select " + jsoncFileName + " with " + configFlag + " " + jsoncFileName + ".")
}
