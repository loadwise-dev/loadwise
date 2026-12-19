// Port of lib/performance/parallel/finding-plans.ts.
package parallel

import (
	"github.com/microsoft/typescript-go/loadwise/internal/protocol"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// In the TypeScript a finding holds its fix plans under symbol keys (errorCausePlan, throwStringPlan), which a
// structured clone drops, so detachPlans lists them by finding index and attachPlans puts them back. A Go finding
// keeps them in rule.Finding.Plans, an ordered object of the plans by name ("errorCause", "throwString"), and the
// protocol carries them as protocol.Plan values. The throw-string plan's shared source object (a structured-clone
// saving) and the UnportableFinding error (a finding with an unknown symbol key) have no counterpart: a Go finding
// holds no data under a key the reply cannot carry.

// detachPlans is the plans of each finding that has any, by index, so the findings themselves can be sent apart.
func detachPlans(findings []*rule.Finding) []protocol.Plan {
	detached := []protocol.Plan{}
	for index, finding := range findings {
		if finding.Plans == nil {
			continue
		}
		detached = append(detached, protocol.Plan{Finding: index, Plans: finding.Plans})
	}
	return detached
}

func attachPlans(findings []*rule.Finding, plans []protocol.Plan) {
	for _, plan := range plans {
		finding := findings[plan.Finding]
		if finding.Plans == nil {
			finding.Plans = rule.NewObject()
		}
		finding.Plans.Assign(plan.Plans)
	}
}
