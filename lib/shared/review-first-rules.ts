import { configuredRuleIds } from './reporting/pillar-rules.js';
import { readRuleData } from './rule-data.js';
import { pillarOfRule, rulesByPillar, subcommandScanRules } from './rule-registry.js';

import type { PillarName } from './types/pillar-name.js';

// The lists and sentences are in engine/internal/ruledata/policy.json, which the Go engine reads too.
const policy = readRuleData<{
  strictPillars: PillarName[];
  defaultAdmittedRules: string[];
  reviewFirstRules: string[];
  reviewFirstReason: string;
  unprovenRuleReason: string;
  shownWhenConfirmed: Record<string, string>;
  additionalConfirmation: Record<string, string>;
}>('policy.json');

// Strict default: a performance, reliability or security rule shows its findings by default only once labelled
// evidence from projects Loadwise was not tuned on admits it. The evidence and the admission criterion live in
// bench/corpus/admission-pool.json and bench/corpus/rule-admission.json (`npm run bench:rule-admission`); a test
// keeps this list equal to the admitted rules there. Every other finding of these checkers is contextual: it
// appears with `--all-findings`, is listed by `loadwise agent triage --include-review-first`, and never
// affects the exit code.
const strictPillars: ReadonlySet<PillarName> = new Set(policy.strictPillars);

export const defaultAdmittedRules: ReadonlySet<string> = new Set(policy.defaultAdmittedRules);

// Accessibility and maintainability rules show by default unless listed here: these were right in fewer than 1
// in 5 labelled sites, over at least 8 labelled sites, on the holdout and untuned dev samples (measured for
// 0.13.0). A rule leaves this list only when new labelled evidence shows it above that bar.
export const reviewFirstRules: ReadonlySet<string> = new Set(policy.reviewFirstRules);

export const { reviewFirstReason, unprovenRuleReason } = policy;

/** True for the contextual reasons the default visibility policy assigns, as opposed to an analyzer's reason. */
export function isDefaultHidingReason(reason: string | undefined): boolean {
  return reason === reviewFirstReason || reason === unprovenRuleReason;
}

// Migration and API contract rules come from scans the user requests by name (`loadwise rel migrations`, the
// contract scans) and the --fail-on contract rules are a gate the user opted into, so hiding their findings would
// silently drop what was asked for.
const requestedScanRules: ReadonlySet<string> = new Set([
  ...subcommandScanRules,
  ...Object.values(rulesByPillar).flatMap((pillarRules) => [...pillarRules.contractRules]),
]);

let configurableRuleIds: ReadonlySet<string> | undefined;

// Only a rule the config can name is hidden, so `rules` can always opt it back in. Ids no pillar registers, such
// as rule packs, and the database and trace rules, which report measured runtime evidence, show.
/** True when the rule's findings are contextual by default. */
export function isRuleHiddenByDefault(ruleId: string): boolean {
  if (reviewFirstRules.has(ruleId)) return true;
  const pillar = pillarOfRule(ruleId);
  if (
    pillar === undefined ||
    !strictPillars.has(pillar) ||
    defaultAdmittedRules.has(ruleId) ||
    requestedScanRules.has(ruleId)
  )
    return false;
  configurableRuleIds ??= configuredRuleIds();
  return configurableRuleIds.has(ruleId);
}

/** Default visibility requires a confirmed finding with the exact evidence for that rule. */
export const shownWhenConfirmed: ReadonlyMap<string, string> = new Map(Object.entries(policy.shownWhenConfirmed));
export const additionalConfirmation: ReadonlyMap<string, string> = new Map(
  Object.entries(policy.additionalConfirmation),
);
