package checkrun

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
)

// What a command the engine runs whole (internal/polyglotcli) takes from the finishing of a check.

// CommandEnv is the finisher's environment of a command run in cwd, with the verdicts agents saved. announcement is
// what remembered-verdicts.ts prints as the process ends, "" when it hid nothing.
func CommandEnv(cwd string, getenv func(string) string) (env *finish.Env, announcement func() string) {
	context := newScanContext(Options{Cwd: cwd, reuseSession: engine.NewSession()}, getenv)
	return context.context.Env, context.verdicts.Announcement
}

// NotifyEditor asks a listening editor to refresh after a command run in cwd.
func NotifyEditor(cwd, input string, getenv func(string) string) {
	(&Context{Options: Options{Cwd: cwd}, Getenv: getenv}).notifyEditor(input)
}

// SupportsColor is supportsColor of terminal-style.ts for this process's output.
func SupportsColor(stdoutTTY bool) bool {
	return (&Context{Options: Options{StdoutTTY: stdoutTTY}, Getenv: os.Getenv}).supportsColor()
}
