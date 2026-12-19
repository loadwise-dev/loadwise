// Port of lib/shared/review-first-rules.ts.
package exposuremass

import (
	"sync"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/architecturequalitydata"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreproject"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource2"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfmisc"
)

// Strict default: a performance, reliability or security rule shows its findings by default only once labelled
// evidence from projects Loadwise was not tuned on admits it. The evidence and the admission criterion live in
// bench/corpus/admission-pool.json and bench/corpus/rule-admission.json (`npm run bench:rule-admission`); a test
// keeps this list equal to the admitted rules there. Every other finding of these checkers is contextual: it
// appears with `--all-findings`, is listed by `loadwise agent triage --include-review-first`, and never
// affects the exit code.
var strictPillars = jskit.NewSet(model.PillarNamePerformance, model.PillarNameReliability, model.PillarNameSecurity)

var defaultAdmittedRules = jskit.NewSet(
	// performance
	"index-redundant-prefix",
	"react-component-defined-in-component",
	// reliability
	"unreachable-code",
	"react-list-missing-key",
	// security
	"github-actions-unpinned-action",
	"secret-compared-non-constant-time",
)

// Accessibility and maintainability rules show by default unless listed here: these were right in fewer than 1
// in 5 labelled sites, over at least 8 labelled sites, on the holdout and untuned dev samples (measured for
// 0.13.0). A rule leaves this list only when new labelled evidence shows it above that bar.
var reviewFirstRules = jskit.NewSet(
	// maintainability
	"node-callback-api",
)

const reviewFirstReason = "This rule is often wrong without project context that Loadwise cannot see, so it is hidden by default; set it to \"warn\" or \"error\" under `rules` in the Loadwise config to show it."

// UnprovenRuleReason is the contextual reason of a rule whose precision on unseen projects is not yet proven.
const UnprovenRuleReason = "This rule's precision on projects Loadwise was not tuned on is not yet proven, so it is hidden by default; review it with `loadwise agent triage --include-review-first`, show it with `--all-findings`, or set it to \"warn\" or \"error\" under `rules` in the Loadwise config."

// isDefaultHidingReason is true for the contextual reasons the default visibility policy assigns, as opposed to an
// analyzer's reason; "" is undefined.
func isDefaultHidingReason(reason string) bool {
	return (reason == reviewFirstReason || reason == UnprovenRuleReason)
}

// Migration and API contract rules come from scans the user requests by name (`loadwise rel migrations`, the
// contract scans) and the --fail-on contract rules are a gate the user opted into, so hiding their findings would
// silently drop what was asked for.
var requestedScanRules = sync.OnceValue(func() *jskit.Set[string] {
	requested := jskit.NewSet(architecturequalitydata.SubcommandScanRules.Values()...)
	for _, pillarRules := range architecturequalitydata.RulesByPillar {
		for _, ruleId := range pillarRules.ContractRules.Values() {
			requested.Add(ruleId)
		}
	}
	return requested
})

// configurableRuleIds is configuredRuleIds of lib/shared/reporting/pillar-rules.ts (which stays in Node): every id
// a pillar registers plus the polyglot rules of the three checkers. The TypeScript builds it on first use and keeps
// it.
var configurableRuleIds = sync.OnceValue(func() *jskit.Set[string] {
	configurable := jskit.NewSet[string]()
	for _, pillarRules := range architecturequalitydata.RulesByPillar {
		for _, ruleId := range pillarRules.KnownRules.Values() {
			configurable.Add(ruleId)
		}
	}
	for _, polyglotRules := range [][]string{
		perfmisc.RuleIDs().PolyglotRules,
		coreresource2.RuleIDs().PolyglotRules,
		coreproject.RuleIDs().PolyglotRules,
	} {
		for _, ruleId := range polyglotRules {
			configurable.Add(ruleId)
		}
	}
	return configurable
})

// Only a rule the config can name is hidden, so `rules` can always opt it back in. Ids no pillar registers, such
// as rule packs, and the database and trace rules, which report measured runtime evidence, show.
// isRuleHiddenByDefault is true when the rule's findings are contextual by default.
func isRuleHiddenByDefault(ruleId string) bool {
	if reviewFirstRules.Has(ruleId) {
		return true
	}
	pillar, registered := architecturequalitydata.PillarOfRule(ruleId)
	if !registered || !strictPillars.Has(pillar) || defaultAdmittedRules.Has(ruleId) || requestedScanRules().Has(ruleId) {
		return false
	}
	return configurableRuleIds().Has(ruleId)
}

// The secret scanners give this reason to a value in a known provider token format (AKIA, ghp_, sk_live_, xox,
// AIza, npm_, sk-proj-, a Twilio key with its context and the like) outside example, demo, test and fixture paths.
const ProviderTokenEvidence = "The value matches a known provider token format and is not a placeholder."

// ...and this one to a private key block whose body decodes to a whole key (DER, OpenSSH or OpenPGP), outside the
// same paths and not bound to a placeholder-like name.
const CompletePrivateKeyEvidence = "The private key block decodes to a complete key."

var secretEvidence = jskit.NewSet(ProviderTokenEvidence, CompletePrivateKeyEvidence)
var secretRules = jskit.NewSet("hardcoded-secret", "committed-secret")

const dependencyRule = "dependency-known-vulnerability"

// A rule's own `confidence: 'confirmed'` does not show a hidden rule: on two holdouts of projects Loadwise was not
// tuned on, confirmed findings of hidden rules were right in 1 of 23 labelled sites. Only these confirmations are
// checkable facts rather than judgements: an advisory whose affected versions hold the locked version, a value in a
// provider's token format, and a private key block that decodes to a whole key.
// isFactualConfirmation is true when the finding's confirmation shows it despite the strict default.
func isFactualConfirmation(finding *rule.Finding) bool {
	if finding.String("confidence") != "confirmed" {
		return false
	}
	if finding.RuleID() == dependencyRule {
		return true
	}
	return secretRules.Has(finding.RuleID()) && secretEvidence.Has(finding.String("confidenceReason"))
}

// DefaultHidingReason returns the reason that hides the finding by default; ok is false when it shows. The finding
// supplies ruleId, confidence and confidenceReason.
//
// Every other confirmation keeps its label and reason, so review lists can put it first, but stays hidden with the
// rule.
func DefaultHidingReason(finding *rule.Finding) (reason string, ok bool) {
	if !isRuleHiddenByDefault(finding.RuleID()) || isFactualConfirmation(finding) {
		return "", false
	}
	if reviewFirstRules.Has(finding.RuleID()) {
		return reviewFirstReason, true
	}
	return UnprovenRuleReason, true
}
