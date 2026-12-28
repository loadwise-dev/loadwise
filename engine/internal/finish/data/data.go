// Package data embeds the static tables of the Go finisher, generated from the built CLI by
// scripts/go-engine/finish-data.mjs: fix examples and the rule registry.
package data

import (
	_ "embed"
	"encoding/json"
	"sync"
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

// Examples is the examples section.
type Examples struct {
	ExampleLanguages      map[string]string  `json:"exampleLanguages"`
	MethodPlaceholder     string             `json:"methodPlaceholder"`
	SelectPlaceholder     string             `json:"selectPlaceholder"`
	OrmOwners             []string           `json:"ormOwners"`
	Resolved              map[string]int     `json:"resolved"`
	MessageExamples       map[string]int     `json:"messageExamples"`
	Distinct              []Example          `json:"distinct"`
	MongooseIndexExamples map[string]Example `json:"mongooseIndexExamples"`
	ReliabilityRules      []string           `json:"reliabilityRules"`
	// Maintainability holds the raw JSON of each rule's example, whose fields the report copies in their order.
	Maintainability map[string]json.RawMessage `json:"maintainability"`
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
