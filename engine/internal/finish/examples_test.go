package finish

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// The capture leaves the per-finding attachExample and addExample calls unrecorded, so these tests read the reports
// the printers received: the source printers get findings with their examples attached, and the maintainability
// printer attaches them itself to the report it was given.

func TestAttachExampleMatchesRecordings(t *testing.T) {
	for _, stage := range []string{
		"performance/cli/cli-output.js#printSourceOutput",
		"shared/reporting/source-report.js#printSourceReport",
	} {
		eachRecording(t, stage, func(t *testing.T, call recorded) {
			report, _ := call.Args[0].(*jsv.Object)
			env := testEnv(call.Cwd)
			for _, want := range Findings(report) {
				finding := jsv.Clone(want).(*jsv.Object)
				// attachExample runs after `fixable` is set; an example before it came with the finding and stays.
				keys := finding.Keys()
				if len(keys) > 0 && keys[len(keys)-1] == "example" {
					finding.Delete("example")
				}
				env.AttachExample(finding)
				sameJSON(t, "finding", finding, want)
			}
		})
	}
}

func TestMessageExamples(t *testing.T) {
	cases := []struct{ rule, message, want string }{
		{"node-sync-fs-in-async", "fs.fstatSync blocks the event loop", "const fstatAsync = promisify(require('node:fs').fstat);"},
		{"typeorm-wide-projection", "Consider select: { id: true } to avoid loading", "select: { id: true } });"},
		{"orm-count-materialization", "Model.countDocuments() loads", "Model.countDocuments(filter)"},
		{"typeorm-transaction-in-loop", "", "writeBatches(manager, batches)"},
	}
	for _, test := range cases {
		example, ok := ExampleFor(test.rule, "typescript", test.message)
		if !ok || !strings.Contains(example.Code, test.want) {
			t.Errorf("%s %q: code %q lacks %q", test.rule, test.message, example.Code, test.want)
		}
	}
}
