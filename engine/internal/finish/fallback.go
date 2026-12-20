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

// Request is what `loadwise check` was asked for, as far as the Go finisher's coverage depends on it.
type Request struct {
	// Baseline and WriteBaseline are --baseline and --write-baseline.
	Baseline, WriteBaseline bool
	// ChangedLines is --staged, --uncommitted or --changed-since.
	ChangedLines bool
	// Workspace is --workspace, which limits the maintainability findings to workspace folders.
	Workspace bool
	// Fix is --fix, --only, --fix-selection or --yes: applying fixes is JavaScript's.
	Fix bool
	// Watch is the editor's watch mode.
	Watch bool
	// UnreadVerdicts is a remembered-verdicts store the host could not hand to Env.Remembered.
	UnreadVerdicts bool
	// Format is the resolved output format; Rendered reports whether Env's caller renders it in Go.
	Format   string
	Rendered bool
}

// RequestFallbacks lists why a request needs the JavaScript finisher for every checker, empty when the Go finisher
// covers it. Per-report reasons (UnportedFixRules) are checked once the findings are selected.
func RequestFallbacks(request Request) []string {
	var reasons []string
	add := func(when bool, reason string) {
		if when {
			reasons = append(reasons, reason)
		}
	}
	add(request.Baseline || request.WriteBaseline, "baseline")
	add(request.ChangedLines, "changed-lines")
	add(request.Workspace, "workspace")
	add(request.Fix, "fix")
	add(request.Watch, "watch")
	add(request.UnreadVerdicts, "remembered-verdicts")
	add(request.Format != "text" && request.Format != "json" && !request.Rendered, "format "+request.Format)
	return reasons
}
