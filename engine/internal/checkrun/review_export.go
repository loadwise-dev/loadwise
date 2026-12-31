package checkrun

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// ReviewFix saves the report of a finished `loadwise fix --review` for an agent, as `check --review` does, and returns
// what to print on standard error about it.
func ReviewFix(options Options, directory string, report *jsv.Object) string {
	event := jsv.NewObject()
	event.Set("version", float64(1))
	event.Set("command", "fix")
	event.Set("directory", directory)
	event.Set("cwd", options.Cwd)
	event.Set("args", jskit.AnyItems(options.Argv))
	event.Set("format", "json")
	event.Set("report", report)
	event.Set("exitCode", float64(0))
	c := &Context{Options: options, Getenv: options.Getenv, Env: StandaloneEnv(options.Cwd), check: &lwconfig.CheckOptions{Directory: directory}}
	message := c.deliverReview(jsv.MustStringify(event, 0))
	if strings.Contains(message, "Loadwise could not save a private handoff: ") {
		message += "The fix has already run. Use its original output and working diff to review the edits.\n"
	}
	return message
}

// ControlledAutoplayReview is why media with playback controls is only reviewed. An unattended fix run builds no edit for
// it and counts it as a fix to review.
const ControlledAutoplayReview = controlledAutoplayReview
