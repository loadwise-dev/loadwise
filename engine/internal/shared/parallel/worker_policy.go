// Port of lib/performance/parallel/worker-policy.ts.
package parallel

import (
	"slices"

	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// performanceRuleScope is which performance rules a scan that runs other checkers beside performance still reports.
type performanceRuleScope struct {
	RunsPerformance bool
	Ignore          []string
	// Directory is the scan folder that rule overrides match files against.
	Directory string
	Watch     bool
}

// policyRecipe is how a worker thread rebuilds the policy's functions, which cannot cross a thread: they close over
// the Loadwise settings, so the worker loads the same settings file and wraps it the same way. The engine's
// equivalent is protocol.Policy.RuleSettings and Recipe, which engine.policyOf and newRuleSettings read.
type policyRecipe struct {
	SettingsDirectory string
	// ExplicitConfig is empty when undefined.
	ExplicitConfig string
	// PerformanceRules is nil when undefined.
	PerformanceRules *performanceRuleScope
}

// performanceRuleFilter reads settings.IsIgnored (nil when undefined; the TypeScript call passes no `subtree`
// argument) and settings.IsRuleEnabledByBase (the three-argument isRuleEnabled).
func performanceRuleFilter(settings *model.LoadwiseSettings, scope performanceRuleScope) func(ruleID string, filename string) bool {
	return func(ruleID string, filename string) bool {
		return scope.RunsPerformance &&
			!slices.Contains(scope.Ignore, ruleID) &&
			// One-shot scans already omit ignored roots before running any source analyzer.
			(!scope.Watch || settings.IsIgnored == nil || !settings.IsIgnored(scope.Directory, filename, false)) &&
			settings.IsRuleEnabledByBase(ruleID, scope.Directory, filename)
	}
}

// describePolicy, policyRecipeOf, portablePolicy and rebuildPolicy have no Go counterpart: they split a policy for a
// structured clone and rebuild its functions in a thread. Node sends the split policy as protocol.Policy (data,
// function names, recipe and the rule settings its functions answer from), and the engine rebuilds the functions
// from those settings (engine/policy_settings.go).
