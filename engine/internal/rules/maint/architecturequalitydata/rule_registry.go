// Port of lib/shared/rule-registry.ts.
package architecturequalitydata

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/architecture"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreproject"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource2"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

type PillarRules struct {
	// The ids the config file and --ignore may name.
	KnownRules *jskit.Set[string]
	// Every id a finding of the pillar can carry, including standalone subcommand and polyglot rules.
	ImpactByRule      *jskit.Map[string, model.ImpactLevel]
	DescriptionByRule *jskit.Map[string, string]
	// Rules that default to an error under --fail-on contract.
	ContractRules *jskit.Set[string]
}

// RulesByPillar and SubcommandScanRules are read-only tables (TS module constants), built once when the package loads.
// Every pillar's rule tables in one place, keyed by the report name. Baselines, report formats, explain and fix
// presentation read rule impacts and descriptions from here, so a new pillar registers its tables once.
var (
	RulesByPillar       = buildRulesByPillar()
	SubcommandScanRules = buildSubcommandScanRules()
)

// pillarOrder is pillarOrder of lib/shared/reporting/checker-names.ts (which stays in Node): Object.values(reportNames),
// the insertion order of that table.
func pillarOrder() []model.PillarName {
	return []model.PillarName{
		model.PillarNamePerformance,
		model.PillarNameReliability,
		model.PillarNameMaintainability,
		model.PillarNameSecurity,
		model.PillarNameAccessibility,
	}
}

// sortedImpacts keeps the order the TS record lists its keys in: every record of the maintainability pillar is kept
// sorted by rule id (test/shared/registry-order.test.ts checks it), and the Go table is a map.
func sortedImpacts(impacts map[string]model.ImpactLevel) *jskit.Map[string, model.ImpactLevel] {
	ruleIds := make([]string, 0, len(impacts))
	for ruleId := range impacts {
		ruleIds = append(ruleIds, ruleId)
	}
	jskit.SortStrings(ruleIds)
	ordered := jskit.NewMap[string, model.ImpactLevel]()
	for _, ruleId := range ruleIds {
		ordered.Set(ruleId, impacts[ruleId])
	}
	return ordered
}

// sortedDescriptions is sortedImpacts for the description record.
func sortedDescriptions(descriptions map[string]string) *jskit.Map[string, string] {
	ruleIds := make([]string, 0, len(descriptions))
	for ruleId := range descriptions {
		ruleIds = append(ruleIds, ruleId)
	}
	jskit.SortStrings(ruleIds)
	ordered := jskit.NewMap[string, string]()
	for _, ruleId := range ruleIds {
		ordered.Set(ruleId, descriptions[ruleId])
	}
	return ordered
}

func buildRulesByPillar() map[model.PillarName]PillarRules {
	performance := perfmisc.RuleIDs()
	reliability := coreresource2.RuleIDs()
	security := coreproject.RuleIDs()
	return map[model.PillarName]PillarRules{
		model.PillarNamePerformance: {
			KnownRules:        performance.KnownRules,
			ImpactByRule:      performance.ImpactByRule,
			DescriptionByRule: performance.DescriptionByRule,
			ContractRules:     jskit.NewSet[string](),
		},
		model.PillarNameReliability: {
			KnownRules:        reliability.KnownRules,
			ImpactByRule:      reliability.ImpactByRule,
			DescriptionByRule: reliability.DescriptionByRule,
			ContractRules:     jskit.NewSet("pg-transaction-on-pool"),
		},
		model.PillarNameMaintainability: {
			KnownRules:        jskit.NewSet(architecture.KnownRules()...),
			ImpactByRule:      sortedImpacts(architecture.ImpactByRule()),
			DescriptionByRule: sortedDescriptions(architecture.DescriptionByRule()),
			ContractRules: jskit.NewSet(
				"file-placement", "folder-boundary", "data-access-boundary", "query-mutates-state",
			),
		},
		model.PillarNameSecurity: {
			KnownRules: jskit.NewSet(append(
				append([]string{}, security.SecurityRules...),
				"csharp-binaryformatter-request-deserialization",
				"java-des-cipher",
				"java-objectinputstream-request-deserialization",
			)...),
			ImpactByRule:      security.ImpactByRule,
			DescriptionByRule: securityDescriptions(),
			ContractRules:     security.ContractRules,
		},
		model.PillarNameAccessibility: {
			KnownRules:        template.KnownRules,
			ImpactByRule:      template.ImpactByRule,
			DescriptionByRule: template.DescriptionByRule,
			ContractRules:     jskit.NewSet[string](),
		},
	}
}

// Rules reported only by subcommands the user runs by name: `rel migrations` and the API contract scans.
func buildSubcommandScanRules() *jskit.Set[string] {
	reliability := coreresource2.RuleIDs()
	return jskit.NewSet(append(append([]string{}, reliability.MigrationRules...), reliability.ContractRules...)...)
}

// PillarOfRule returns the pillar whose tables list ruleId, or ok=false for an id no pillar registers.
func PillarOfRule(ruleId string) (model.PillarName, bool) {
	for _, pillar := range pillarOrder() {
		if RulesByPillar[pillar].ImpactByRule.Has(ruleId) {
			return pillar, true
		}
	}
	return "", false
}

// The pillar a finding of the shared source pass belongs to: its analyzer's, except that reliability rules still found
// by the performance analyzer belong to reliability.
func SourcePillarOf(ruleId string, analyzerPillar model.PillarName) model.PillarName {
	if pillar, found := PillarOfRule(ruleId); found && pillar == model.PillarNameReliability {
		return model.PillarNameReliability
	}
	return analyzerPillar
}
