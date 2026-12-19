package rule

import "encoding/json"

// Policy is the project policy of the scan (PerformancePolicy in the TypeScript engine). Data holds its plain values
// as Node sent them; the three functions a policy can carry are answered from the rule settings Node resolved.
type Policy struct {
	// Data is the policy's own enumerable non-function properties, by key.
	Data map[string]json.RawMessage
	// Functions names the function-valued keys the policy had: ruleOptions, isRuleEnabled, performanceRuleEnabled.
	Functions map[string]bool
	// Settings answers those functions. Nil until Node sends rule settings (unit H-policy); the defaults then apply.
	Settings RuleSettings
}

// RuleSettings is lib/shared/config.ts createSettings as far as rules read it.
type RuleSettings interface {
	RuleOptions(ruleID string, relativeFile string) map[string]json.RawMessage
	IsRuleEnabled(ruleID string, fileName string) bool
	PerformanceRuleEnabled(ruleID string, fileName string) bool
}

// String returns a string value of the policy data, or "" when it is absent.
func (p *Policy) String(key string) string {
	if p == nil {
		return ""
	}
	var text string
	if raw, ok := p.Data[key]; ok && json.Unmarshal(raw, &text) == nil {
		return text
	}
	return ""
}

// Strings returns a string list of the policy data, or nil when it is absent.
func (p *Policy) Strings(key string) []string {
	if p == nil {
		return nil
	}
	var list []string
	if raw, ok := p.Data[key]; ok {
		_ = json.Unmarshal(raw, &list)
	}
	return list
}

// Has reports whether the policy carries the key with a value other than null.
func (p *Policy) Has(key string) bool {
	if p == nil {
		return false
	}
	raw, ok := p.Data[key]
	return ok && string(raw) != "null"
}

// Decode reads a value of the policy data into target, as encoding/json does, and reports whether the policy carries
// the key with a value other than null that fits. A rule reads a structured policy value (prismaScopes,
// parallelReads) into a type of its own this way.
func (p *Policy) Decode(key string, target any) bool {
	return p.Has(key) && json.Unmarshal(p.Data[key], target) == nil
}

// ProjectDirectory is policy.projectDirectory.
func (p *Policy) ProjectDirectory() string {
	return p.String("projectDirectory")
}

// RuleOptions is `policy?.ruleOptions?.(ruleId, relativeFile)`; nil stands for undefined.
func (p *Policy) RuleOptions(ruleID string, relativeFile string) map[string]json.RawMessage {
	if p == nil || !p.Functions["ruleOptions"] || p.Settings == nil {
		return nil
	}
	return p.Settings.RuleOptions(ruleID, relativeFile)
}

// PerformanceRuleEnabled is `policy?.performanceRuleEnabled?.(ruleId, fileName) !== false`.
func (p *Policy) PerformanceRuleEnabled(ruleID string, fileName string) bool {
	if p == nil || !p.Functions["performanceRuleEnabled"] || p.Settings == nil {
		return true
	}
	return p.Settings.PerformanceRuleEnabled(ruleID, fileName)
}

// IsRuleEnabled is `policy?.isRuleEnabled?.(ruleId, fileName) !== false`.
func (p *Policy) IsRuleEnabled(ruleID string, fileName string) bool {
	if p == nil || !p.Functions["isRuleEnabled"] || p.Settings == nil {
		return true
	}
	return p.Settings.IsRuleEnabled(ruleID, fileName)
}
