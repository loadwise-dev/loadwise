package finish

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestMaintAdvisoryOrderAndCount(t *testing.T) {
	finding := func(file, ruleID, rank string, reason any) *jsv.Object {
		entry := jsv.NewObject()
		entry.Set("file", file)
		entry.Set("ruleId", ruleID)
		entry.Set("contextualReason", reason)
		hotPath := jsv.NewObject()
		hotPath.Set("rank", rank)
		entry.Set("hotPath", hotPath)
		return entry
	}
	first := finding("a", "deprecated-node-api", "request", "")
	hidden := finding("a", "dependency-cycle", "request", "review")
	second := finding("a", "deprecated-node-api", "request", false)
	contract := finding("a", "folder-boundary", "test", "review")
	low := finding("a", "explicit-any", "request", "review")
	separator := finding("b", "deprecated-node-api", "request", true)
	last := finding("a", "dependency-cycle", "test", nil)
	source := []*jsv.Object{contract, first, hidden, low, second, separator, last}
	for _, example := range []struct {
		minImpact string
		include   bool
		count     float64
		want      []*jsv.Object
	}{
		{"", false, 3, []*jsv.Object{first, second, contract, last}},
		{"medium", false, 2, []*jsv.Object{first, second, contract, last}},
		{"medium", true, 2, []*jsv.Object{hidden, first, second, contract, separator, last}},
		{"high", false, 1, []*jsv.Object{last}},
		{"critical", false, 0, nil},
	} {
		report := jsv.NewObject()
		report.Set("findings", slices.Clone(source))
		FilterMaintAdvisories(report, example.minImpact, example.include)
		if !slices.Equal(Findings(report), example.want) {
			t.Errorf("impact %q, include %t: unexpected findings or order", example.minImpact, example.include)
		}
		count := report.Get("contextualFindingCount")
		if example.count == 0 && !jsv.IsUndefined(count) || example.count > 0 && count != example.count {
			t.Errorf("impact %q, include %t: count = %v, want %v", example.minImpact, example.include, count, example.count)
		}
	}
}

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
