package formats

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
)

// formatTables is the `formats` section of finish-data.json (scripts/go-engine/finish-data/formats.mjs).
type formatTables struct {
	ToolVersion              string              `json:"toolVersion"`
	RepositoryURL            string              `json:"repositoryUrl"`
	SarifSchema              string              `json:"sarifSchema"`
	FingerprintKey           string              `json:"fingerprintKey"`
	SourceRootID             string              `json:"sourceRootId"`
	SecuritySeverityByImpact map[string]string   `json:"securitySeverityByImpact"`
	SecurityCwe              map[string][]string `json:"securityCwe"`
	WcagCriteriaByRule       map[string][]string `json:"wcagCriteriaByRule"`
	ScanRootFallbackFiles    []string            `json:"scanRootFallbackFiles"`
	NoSourceConfigReason     string              `json:"noSourceConfigReason"`
	IncompleteReasonText     map[string]string   `json:"incompleteReasonText"`
	GitlabSeverity           map[string]string   `json:"gitlabSeverity"`
	CoverageSource           string              `json:"coverageSource"`
	ImpactRank               map[string]float64  `json:"impactRank"`
	UnrankedImpact           float64             `json:"unrankedImpact"`
	CommandNames             map[string]string   `json:"commandNames"`
	MaxAnnotationsPerLevel   int                 `json:"maxAnnotationsPerLevel"`

	rules     *data.Rules
	contracts map[string]map[string]bool
}

var loadTables = sync.OnceValue(func() *formatTables {
	tables := &formatTables{}
	if !data.Section("formats", tables) {
		panic("finish/formats: finish-data.json has no formats section; run scripts/go-engine/finish-data.mjs")
	}
	tables.rules = &data.Get().Rules
	tables.contracts = map[string]map[string]bool{}
	for pillar, rules := range tables.rules.Pillars {
		set := make(map[string]bool, len(rules.ContractRules))
		for _, ruleID := range rules.ContractRules {
			set[ruleID] = true
		}
		tables.contracts[pillar] = set
	}
	return tables
})

// isContractRule is contractRules[pillar].has(ruleId).
func (t *formatTables) isContractRule(pillar string, ruleID string) bool {
	return t.contracts[pillar][ruleID]
}

// ruleDocURL is ruleDocUrl: the documentation page of a registered rule.
func (t *formatTables) ruleDocURL(ruleID string) (string, bool) {
	info, ok := t.rules.ByRule[ruleID]
	if !ok || info.DocURL == nil {
		return "", false
	}
	return *info.DocURL, true
}

// registeredImpact is rulesByPillar[pillar].impactByRule[ruleId].
func (t *formatTables) registeredImpact(pillar string, ruleID string) (string, bool) {
	impact, ok := t.rules.Pillars[pillar].ImpactByRule[ruleID]
	return impact, ok
}

// registeredDescription is rulesByPillar[pillar].descriptionByRule[ruleId].
func (t *formatTables) registeredDescription(pillar string, ruleID string) (string, bool) {
	description, ok := t.rules.Pillars[pillar].DescriptionByRule[ruleID]
	return description, ok
}
