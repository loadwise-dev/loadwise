// Port of lib/shared/system/environment.ts.
package template

import "os"

// EditorScanVariable is set on the checker runs the language server starts, so they skip work meant for terminal runs.
const EditorScanVariable = "LOADWISE_EDITOR_SCAN"

// EditorSharedMarkupVariable: when both checkers are enabled, the editor collects their template findings in one pass.
const EditorSharedMarkupVariable = "LOADWISE_EDITOR_SHARED_MARKUP"

// EditorWatchSecurityVariable is set by the language server when its incremental watcher reports security's source
// findings: the watcher adds the security pass, and `loadwise sec` then checks only the project files beside it.
const EditorWatchSecurityVariable = "LOADWISE_EDITOR_WATCH_SECURITY"

// environmentValue reads one variable of `env`; a nil env is the TS default `process.env`.
func environmentValue(environment map[string]string, name string) string {
	if environment == nil {
		return os.Getenv(name)
	}
	return environment[name]
}

// IsEditorScan is isEditorScan; pass nil for the TS default `process.env`.
func IsEditorScan(environment map[string]string) bool {
	return environmentValue(environment, EditorScanVariable) == "1"
}

// IsEditorWatchSecurity is isEditorWatchSecurity; pass nil for the TS default `process.env`.
func IsEditorWatchSecurity(environment map[string]string) bool {
	return environmentValue(environment, EditorWatchSecurityVariable) == "1"
}
