package checkrun

// --confidence: why each finding of the parsed reports is confirmed or contextual.

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// countedRules report a measurement against a limit, so the fact itself is certain.
var countedRules = map[string]bool{
	"large-module": true, "large-class": true, "long-parameter-list": true, "deep-control-flow": true,
	"high-branch-complexity": true,
}

var verificationChecks = map[string]string{
	"reduce-copy-accumulator":            "Check how many iterations copy the result and whether each step adds new entries. Repeated keys can keep an object small.",
	"loop-copy-accumulator":              "Check loop bounds, early exits and whether later iterations copy values added by earlier ones.",
	"array-repeated-find":                "Measure both the number of searches and the typical position of the first match.",
	"array-repeated-membership":          "Check the size and reuse of the lookup list before replacing it with a Set.",
	"orm-deep-offset":                    "Check the effective offset after option spreads and the execution plan for a representative page.",
	"orm-cartesian-include":              "Check which relations are joined and the number of children per parent.",
	"node-event-listener-leak":           "Trace emitter lifetime and removal on success, error and cancellation paths.",
	"unbounded-module-cache":             "Check key cardinality, eviction and the lifetime of the process.",
	"node-sync-compression-in-async":     "Measure input sizes and event-loop delay under representative concurrency.",
	"floating-promise":                   "Follow the selected overload and confirm who handles rejection on every path.",
	"async-callback-unhandled-rejection": "Check whether the caller awaits the callback or handles its rejected promise.",
	"async-promise-executor":             "Check that every failure settles the outer promise and that any ignored rejection is handled.",
	"unbounded-promise-all":              "Check the input bound and whether a scheduler limits work before promises are started.",
	"unguarded-boundary-access":          "Check validation and narrowing on every path from the external input to the access.",
	"unused-export":                      "Check type-only consumers, package entry points and external users before removing the export.",
	"a11y-clickable-non-interactive":     "Use the keyboard to verify that the same action is available without a pointer.",
}

var mockModuleFile = regexp.MustCompile(`(?i)\.mock\.[cm]?[jt]sx?$`)

func hasTrace(finding *jsv.Object) bool {
	switch trace := finding.Get("trace").(type) {
	case []any:
		return len(trace) > 0
	case string:
		return trace != ""
	}
	return false
}

// verification is how to check the reported fact.
func verification(finding *jsv.Object) string {
	rule := finding.Str("ruleId")
	if rule == "unused-export" && mockModuleFile.MatchString(finding.Str("file")) {
		return "Check whether this specific fixture is part of a test contract or loaded dynamically. Other exports in the same mock module may be obsolete."
	}
	if strings.HasSuffix(rule, "-query-in-loop") {
		return "Follow the runtime implementation and compare query counts for one and several items. Check for batching and cache hits."
	}
	if check, ok := verificationChecks[rule]; ok {
		return check
	}
	if hasTrace(finding) {
		return "Follow the recorded trace and check which branches are reachable with real inputs."
	}
	return "Inspect the reported location and its callers, then test the behavior with representative inputs."
}

// explainFinding adds how sure the report is of a finding and how to verify it.
func explainFinding(finding *jsv.Object) {
	contextual := finding.Get("contextualReason")
	switch {
	case finding.Get("confidence") == "confirmed" && jsv.Truthy(finding.Get("confidenceReason")) &&
		(!jsv.Truthy(contextual) || finish.IsDefaultHidingReason(contextual)):
		// The rule proved its strong-evidence condition at this site, so its own reason stays.
	case jsv.Truthy(contextual):
		finding.Set("confidence", "possible")
		finding.Set("confidenceReason", contextual)
	case countedRules[finding.Str("ruleId")]:
		finding.Set("confidence", "confirmed")
		finding.Set("confidenceReason",
			"The source measurement exceeds the configured limit. Whether to refactor remains a judgment call.")
		finding.Set("verify",
			"Compare the reported count with the project limit and review the responsibilities of the affected code.")
		return
	default:
		finding.Set("confidence", "likely")
		if hasTrace(finding) {
			finding.Set("confidenceReason",
				"The analyzer traced the reported path. Runtime inputs can affect whether it executes.")
		} else {
			finding.Set("confidenceReason",
				"The source matches this rule. Its practical impact depends on how the code is used.")
		}
	}
	finding.Set("verify", verification(finding))
}
