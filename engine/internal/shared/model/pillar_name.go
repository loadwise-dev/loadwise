// Port of lib/shared/types/pillar-name.ts.
package model

// PillarName is a pillar name reports and baselines key their sections by (not the `perf`/`rel`/`maint`/`sec`/`a11y`
// flags).
type PillarName string

const (
	PillarNamePerformance     PillarName = "performance"
	PillarNameReliability     PillarName = "reliability"
	PillarNameMaintainability PillarName = "maintainability"
	PillarNameSecurity        PillarName = "security"
	PillarNameAccessibility   PillarName = "accessibility"
)
