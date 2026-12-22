package finish

import "github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"

// UnportedFixRules lists, in first-seen order, the rules of findings without a fix whose builder needsJavaScript
// reports: the checker's report must then be finished in JavaScript to print the same fixes. Nil needsJavaScript means
// every builder is ported.
func UnportedFixRules(findings []*jsv.Object, needsJavaScript func(ruleID string) bool) []string {
	if needsJavaScript == nil {
		return nil
	}
	var rules []string
	seen := map[string]bool{}
	for _, finding := range findings {
		ruleID := JSString(finding.Get("ruleId"))
		if seen[ruleID] || jsv.Truthy(finding.Get("fix")) {
			continue
		}
		seen[ruleID] = true
		if needsJavaScript(ruleID) {
			rules = append(rules, ruleID)
		}
	}
	return rules
}

// PortedExcept is a NeedsJavaScriptFix for a JavaScript builder list and the ported registry's rule ids.
func PortedExcept(javaScriptRules []string, ported func(ruleID string) bool) func(ruleID string) bool {
	javaScript := make(map[string]bool, len(javaScriptRules))
	for _, ruleID := range javaScriptRules {
		javaScript[ruleID] = true
	}
	return func(ruleID string) bool { return javaScript[ruleID] && !ported(ruleID) }
}
