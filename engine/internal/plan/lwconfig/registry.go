package lwconfig

import (
	_ "embed"
	"encoding/json"
	"slices"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

// registry.json holds the rule tables the Node CLI builds from every checker's rule-ids module. It is generated, not
// written: `node engine/internal/plan/lwconfig/gen_registry.mjs` after `npm run build`.
//
//go:embed registry.json
var registryJSON []byte

// PillarOrder is pillarOrder of lib/shared/reporting/checker-names.ts: the report names in report order.
var PillarOrder = []string{"performance", "reliability", "maintainability", "security", "accessibility"}

// CheckerNames are the checker names `--only` and `--skip` take, in the same order as PillarOrder.
var CheckerNames = []string{"perf", "rel", "maint", "sec", "a11y"}

type pillarTables struct {
	Name          string   `json:"name"`
	KnownRules    []string `json:"knownRules"`
	ImpactRules   []string `json:"impactRules"`
	ContractRules []string `json:"contractRules"`
}

type optionSpec struct {
	Type   string   `json:"type"`
	Min    *float64 `json:"min"`
	Max    *float64 `json:"max"`
	Values []string `json:"values"`
}

type checkOption struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Short    string `json:"short"`
	Multiple bool   `json:"multiple"`
}

type registryData struct {
	Pillars                         []pillarTables                   `json:"pillars"`
	SubcommandScanRules             []string                         `json:"subcommandScanRules"`
	ConfiguredRuleIDs               []string                         `json:"configuredRuleIds"`
	MaintainabilityChangedModeRules []string                         `json:"maintainabilityChangedModeRules"`
	DefaultAdmittedRules            []string                         `json:"defaultAdmittedRules"`
	ReviewFirstRules                []string                         `json:"reviewFirstRules"`
	RuleOptionSchemas               map[string]map[string]optionSpec `json:"ruleOptionSchemas"`
	RuleOptionOrder                 map[string][]string              `json:"-"`
	CheckOptions                    []checkOption                    `json:"checkOptions"`
	FixOptionNames                  []string                         `json:"fixOptionNames"`
	ExpectedCliError                string                           `json:"expectedCliError"`

	known      map[string]map[string]bool
	impact     map[string]map[string]bool
	configured map[string]bool
	requested  map[string]bool
}

var registry = sync.OnceValue(func() *registryData {
	data := &registryData{}
	if err := json.Unmarshal(registryJSON, data); err != nil {
		panic("lwconfig: invalid registry.json: " + err.Error())
	}
	data.RuleOptionOrder = optionOrder(registryJSON)
	data.known = map[string]map[string]bool{}
	data.impact = map[string]map[string]bool{}
	data.requested = jskit.SetOf(data.SubcommandScanRules...)
	for _, pillar := range data.Pillars {
		data.known[pillar.Name] = jskit.SetOf(pillar.KnownRules...)
		data.impact[pillar.Name] = jskit.SetOf(pillar.ImpactRules...)
		for _, ruleID := range pillar.ContractRules {
			data.requested[ruleID] = true
		}
	}
	data.configured = jskit.SetOf(data.ConfiguredRuleIDs...)
	return data
})

// optionOrder keeps the declaration order of each rule's options, which the "did you mean" suggestion follows.
func optionOrder(source []byte) map[string][]string {
	value, err := parseJSON(string(source))
	if err != nil {
		panic("lwconfig: invalid registry.json: " + err.Error())
	}
	root, _ := asObject(value)
	schemas, _ := asObject(get(root, "ruleOptionSchemas"))
	order := map[string][]string{}
	for _, ruleID := range ownKeys(schemas) {
		schema, _ := asObject(get(schemas, ruleID))
		order[ruleID] = ownKeys(schema)
	}
	return order
}

// PillarOfRule is pillarOfRule of lib/shared/rule-registry.ts: the first pillar whose impact table lists the rule, or
// "" for an id no pillar registers.
func PillarOfRule(ruleID string) string {
	data := registry()
	for _, pillar := range PillarOrder {
		if data.impact[pillar][ruleID] {
			return pillar
		}
	}
	return ""
}

// KnownRules are the ids of a pillar (by report name) the config and --ignore may name, in registry order.
func KnownRules(pillar string) []string {
	for _, tables := range registry().Pillars {
		if tables.Name == pillar {
			return slices.Clone(tables.KnownRules)
		}
	}
	return nil
}

// ConfiguredRuleIDs is configuredRuleIds of lib/shared/reporting/pillar-rules.ts, in its insertion order.
func ConfiguredRuleIDs() []string { return slices.Clone(registry().ConfiguredRuleIDs) }

var strictPillars = map[string]bool{"performance": true, "reliability": true, "security": true}

const dependencyRule = "dependency-known-vulnerability"

var secretRules = map[string]bool{"hardcoded-secret": true, "committed-secret": true}

// isRuleHiddenByDefault is isRuleHiddenByDefault of lib/shared/review-first-rules.ts.
func isRuleHiddenByDefault(ruleID string) bool {
	data := registry()
	if slices.Contains(data.ReviewFirstRules, ruleID) {
		return true
	}
	pillar := PillarOfRule(ruleID)
	if pillar == "" || !strictPillars[pillar] || slices.Contains(data.DefaultAdmittedRules, ruleID) ||
		data.requested[ruleID] {
		return false
	}
	return data.configured[ruleID]
}

// ProofOnlyRules leaves opt-ins and every full-report mode on the complete analysis path.
func ProofOnlyRules(options *CheckOptions, getenv func(string) string) map[string]bool {
	if !SkipsHiddenRules(options, getenv) {
		return nil
	}
	proofs := make(map[string]bool)
	for ruleID := range ruleproof.ShownWhenConfirmed {
		if isRuleHiddenByDefault(ruleID) && !options.Settings.MayShowHiddenRule(ruleID) {
			proofs[ruleID] = true
		}
	}
	return proofs
}

// unrunnableHiddenRules is unrunnableHiddenRules of lib/shared/review-first-rules.ts, in configuredRuleIds order.
func unrunnableHiddenRules(mayShowHiddenRule func(ruleID string) bool) []string {
	rules := []string{}
	for _, ruleID := range registry().ConfiguredRuleIDs {
		pillar := PillarOfRule(ruleID)
		if pillar != "" && strictPillars[pillar] && isRuleHiddenByDefault(ruleID) && !secretRules[ruleID] &&
			ruleID != dependencyRule && ruleproof.ShownWhenConfirmed[ruleID] == "" && !mayShowHiddenRule(ruleID) {
			rules = append(rules, ruleID)
		}
	}
	return rules
}
