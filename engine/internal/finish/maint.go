package finish

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func isMaintContract(finding *jsv.Object) bool {
	return slices.Contains(rules().Pillars["maintainability"].ContractRules, JSString(finding.Get("ruleId")))
}

// FilterMaintAdvisories is maintainability/cli filterAdvisories: impact levels, --min-impact ("" for undefined) and the
// impact order, then the contextual findings outside the contract rules count and stay hidden unless
// --include-contextual.
func FilterMaintAdvisories(report *jsv.Object, minImpact string, includeContextual bool) {
	findings := AnnotateImpact(Findings(report), rules().Pillars["maintainability"].ImpactByRule)
	findings = SortByImpactWithinFiles(FilterMinImpact(findings, minImpact))
	isContextual := func(finding *jsv.Object) bool {
		return jsv.Truthy(finding.Get("contextualReason")) && !isMaintContract(finding)
	}
	if count := countWhere(findings, isContextual); count > 0 {
		report.Set("contextualFindingCount", float64(count))
		if !includeContextual {
			findings = slices.DeleteFunc(findings, isContextual)
		}
	}
	SetFindings(report, findings)
}

// CountMaintContracts is the no-baseline end of maintainability/cli processBaseline: report.contractFindingCount.
func CountMaintContracts(report *jsv.Object) {
	report.Set("contractFindingCount", float64(countWhere(Findings(report), isMaintContract)))
}

// MaintExitCode is the maintainability exit status before skips: 1 when a finding counts toward --fail-on.
func MaintExitCode(report *jsv.Object, settings *Settings, failOnAll bool) int {
	isContract := isMaintContract
	if failOnAll {
		isContract = nil
	}
	if settings.ExitCount(Findings(report), isContract, isMaintContract) > 0 {
		return 1
	}
	return 0
}

func countWhere(findings []*jsv.Object, keep func(*jsv.Object) bool) int {
	count := 0
	for _, finding := range findings {
		if keep(finding) {
			count++
		}
	}
	return count
}
