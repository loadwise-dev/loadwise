// Package data holds the static tables of the Go finisher: those generated from the built CLI by
// scripts/go-engine/finish-data.mjs, and the rule registry derived from the rule data of engine/internal/ruledata.
package data

import (
	_ "embed"
	"encoding/json"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
)

//go:embed finish-data.json
var finishData []byte

// Example is a generic fix example (the JavaScript FixExample and maintainability RuleExample).
type Example struct {
	Language string  `json:"language"`
	Code     string  `json:"code"`
	Note     *string `json:"note"`
	Inline   *string `json:"inline"`
	Review   *string `json:"review"`
	Before   *string `json:"before"`
}

// Examples is what a report needs to attach examples: the finisher's language table and the maintainability report
// examples. The fix examples themselves are looked up in ruledata.
type Examples struct {
	ExampleLanguages map[string]string `json:"exampleLanguages"`
	// Maintainability holds the raw JSON of each rule's example, whose fields the report copies in their order.
	Maintainability map[string]json.RawMessage `json:"-"`
}

// PillarRules is one pillar's rule tables.
type PillarRules struct {
	KnownRules        []string          `json:"knownRules"`
	ImpactByRule      map[string]string `json:"impactByRule"`
	DescriptionByRule map[string]string `json:"descriptionByRule"`
	ContractRules     []string          `json:"contractRules"`
}

// RuleInfo is what the registry says about one rule id.
type RuleInfo struct {
	Pillar          *string `json:"pillar"`
	HiddenByDefault bool    `json:"hiddenByDefault"`
	DocURL          *string `json:"docUrl"`
}

// Rules is the rules section.
type Rules struct {
	PillarOrder                []string               `json:"pillarOrder"`
	Pillars                    map[string]PillarRules `json:"pillars"`
	ConfiguredRuleIDs          []string               `json:"configuredRuleIds"`
	SubcommandScanRules        []string               `json:"subcommandScanRules"`
	ByRule                     map[string]RuleInfo    `json:"byRule"`
	DefaultAdmittedRules       []string               `json:"defaultAdmittedRules"`
	ReviewFirstRules           []string               `json:"reviewFirstRules"`
	StrictPillars              []string               `json:"strictPillars"`
	SecretRules                []string               `json:"secretRules"`
	DependencyRule             string                 `json:"dependencyRule"`
	ReviewFirstReason          string                 `json:"reviewFirstReason"`
	UnprovenRuleReason         string                 `json:"unprovenRuleReason"`
	ProviderTokenEvidence      string                 `json:"providerTokenEvidence"`
	CompletePrivateKeyEvidence string                 `json:"completePrivateKeyEvidence"`
	SkippedRulesNote           string                 `json:"skippedRulesNote"`
	ImpactLevels               []string               `json:"impactLevels"`
	SecurityCwe                map[string][]string    `json:"-"`
	WcagCriteriaByRule         map[string][]string    `json:"-"`
}

// Tables is the whole generated file.
type Tables struct {
	Examples Examples `json:"examples"`
	Rules    Rules    `json:"rules"`
	// Raw holds every section undecoded, including sections other packages add.
	Raw map[string]json.RawMessage `json:"-"`
}

var load = sync.OnceValue(decodeTables)

func decodeTables() *Tables {
	tables := &Tables{}
	// The outer pass only splits the file, so each section is decoded once.
	mustDecode("the file", finishData, &tables.Raw)
	mustDecode("section examples", tables.Raw["examples"], &tables.Examples)
	mustDecode("section rules", tables.Raw["rules"], &tables.Rules)
	tables.Examples.Maintainability = ruledata.ReportExamples()
	fillRules(&tables.Rules)
	return tables
}

func mustDecode(what string, raw []byte, target any) {
	if err := json.Unmarshal(raw, target); err != nil {
		panic("finish/data: " + what + ": " + err.Error())
	}
}

// Get returns the embedded tables, parsed once per process.
func Get() *Tables { return load() }

// Section decodes a named section into target; it reports false when the file has no such section.
func Section(name string, target any) bool {
	raw, ok := load().Raw[name]
	if !ok {
		return false
	}
	mustDecode("section "+name, raw, target)
	return true
}

// PillarOf is pillarOfRule: the first pillar in report order whose impact table lists the rule.
func (r *Rules) PillarOf(ruleID string) string {
	for _, pillar := range r.PillarOrder {
		if _, ok := r.Pillars[pillar].ImpactByRule[ruleID]; ok {
			return pillar
		}
	}
	return ""
}
