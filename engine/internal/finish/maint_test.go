package finish

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestFilterMaintAdvisoriesMatchesRecordings(t *testing.T) {
	eachRecordedCall(t, "maintainability/cli.js#filterAdvisories", func(t *testing.T, call recorded) {
		report := cloned(call.Args[0]).(*jsv.Object)
		minImpact, _ := call.Args[1].(string)
		FilterMaintAdvisories(report, minImpact, jsv.Truthy(call.Args[2]))
		sameJSON(t, "report", report, call.After[0])
	})
}

func TestCountMaintContractsMatchesRecordings(t *testing.T) {
	eachRecordedCall(t, "maintainability/cli.js#processBaseline", func(t *testing.T, call recorded) {
		options, _ := call.Args[2].(*jsv.Object)
		flags := options.Object("baselineOptions")
		if flags != nil && (jsv.Truthy(flags.Get("baseline")) || jsv.Truthy(flags.Get("writeBaseline"))) {
			t.Skip("baseline options fall back to JavaScript")
		}
		report := cloned(call.Args[0]).(*jsv.Object)
		CountMaintContracts(report)
		sameJSON(t, "report", report, call.After[0])
		if !jsv.IsUndefined(call.Returned) {
			t.Errorf("returned %v", call.Returned)
		}
	})
}
