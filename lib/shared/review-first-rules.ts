import { configuredRuleIds } from './reporting/pillar-rules.js';
import { pillarOfRule, rulesByPillar, subcommandScanRules } from './rule-registry.js';
import type { Finding } from './types.js';
import type { PillarName } from './types/pillar-name.js';

// Strict default: a performance, reliability or security rule shows its findings by default only once labelled
// evidence from projects Loadwise was not tuned on admits it. The evidence and the admission criterion live in
// bench/corpus/admission-pool.json and bench/corpus/rule-admission.json (`npm run bench:rule-admission`); a test
// keeps this list equal to the admitted rules there. Every other finding of these checkers is contextual: it
// appears with `--all-findings`, is listed by `loadwise agent triage --include-review-first`, and never
// affects the exit code.
const strictPillars: ReadonlySet<PillarName> = new Set(['performance', 'reliability', 'security']);

export const defaultAdmittedRules: ReadonlySet<string> = new Set([
  // performance
  'index-redundant-prefix',
  'password-hash-sync-in-async',
  'react-component-defined-in-component',
  // reliability
  'unreachable-code',
  'react-list-missing-key',
  // security
  'github-actions-unpinned-action',
  'secret-compared-non-constant-time',
]);

// Accessibility and maintainability rules show by default unless listed here: these were right in fewer than 1
// in 5 labelled sites, over at least 8 labelled sites, on the holdout and untuned dev samples (measured for
// 0.13.0). A rule leaves this list only when new labelled evidence shows it above that bar.
export const reviewFirstRules: ReadonlySet<string> = new Set([
  // maintainability
  'node-callback-api',
]);

export const reviewFirstReason =
  'This rule is often wrong without project context that Loadwise cannot see, so it is hidden by default; set it to "warn" or "error" under `rules` in the Loadwise config to show it.';

export const unprovenRuleReason =
  'This rule\'s precision on projects Loadwise was not tuned on is not yet proven, so it is hidden by default; review it with `loadwise agent triage --include-review-first`, show it with `--all-findings`, or set it to "warn" or "error" under `rules` in the Loadwise config.';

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

// The secret scanners give this reason to a value in a known provider token format (AKIA, ghp_, sk_live_, xox,
// AIza, npm_, sk-proj-, a Twilio key with its context and the like) outside example, demo, test and fixture paths.
export const providerTokenEvidence = 'The value matches a known provider token format and is not a placeholder.';
// ...and this one to a private key block whose body decodes to a whole key (DER, OpenSSH or OpenPGP), outside the
// same paths and not bound to a placeholder-like name.
export const completePrivateKeyEvidence = 'The private key block decodes to a complete key.';
const secretEvidence: ReadonlySet<string> = new Set([providerTokenEvidence, completePrivateKeyEvidence]);
const secretRules: ReadonlySet<string> = new Set(['hardcoded-secret', 'committed-secret']);
const dependencyRule = 'dependency-known-vulnerability';

// The engine gives this reason to a stream failure it proves ends a serving process. The text must match the one in
// engine/internal/shared/evidence, which keeps the same exemptions.
export const serverCrashEvidence =
  'This request handler pipes a file or network stream, which reports a failed read, write or download through an `error` event, and no code here listens for it, so one failure becomes an uncaught exception, which ends a Node process by default.';

/** Hidden rules mapped to the only confidence reason that shows their findings by default. */
export const shownWhenConfirmed: ReadonlyMap<string, string> = new Map([
  ['stream-pipe-unhandled-error', serverCrashEvidence],
  ['array-repeated-find', 'A loop over dynamic records searches the same data array by key on each iteration.'],
  [
    'error-logged-without-stack',
    'The catch logs only the message from an awaited operation and discards the caught error.',
  ],
  ['reduce-copy-accumulator', 'Each append creates a new array and copies the entire accumulated prefix.'],
  [
    'react-context-value-recreated',
    'A fresh provider value wraps stable inputs or props on every render of the children it receives.',
  ],
  ['mongoose-missing-lean', 'The repository hydrates a document only to convert it to a plain object with toObject().'],
  ['promise-return-escapes-catch', 'Returning this promise directly bypasses the enclosing catch on rejection.'],
  ['error-rethrown-without-cause', 'This catch throws a new Error without passing on the caught exception.'],
  ['floating-promise', 'The caller discards a promise with an unhandled rejection path in the called code.'],
  [
    'http-call-without-timeout',
    'This server code awaits an HTTP request to an explicit remote URL without passing a deadline or cancellation signal.',
  ],
]);

// A rule's own `confidence: 'confirmed'` does not show a hidden rule: on two holdouts of projects Loadwise was not
// tuned on, confirmed findings of hidden rules were right in 1 of 23 labelled sites. Require the rule's exact
// evidence to distinguish a proven behavior from its weaker heuristics.
/** True when the finding's confirmation shows it despite the strict default. */
export function isFactualConfirmation(finding: Pick<Finding, 'ruleId' | 'confidence' | 'confidenceReason'>): boolean {
  if (finding.confidence !== 'confirmed') return false;
  if (finding.ruleId === dependencyRule) return true;
  const requiredEvidence = shownWhenConfirmed.get(finding.ruleId);
  if (requiredEvidence !== undefined) return finding.confidenceReason === requiredEvidence;
  return secretRules.has(finding.ruleId) && secretEvidence.has(finding.confidenceReason ?? '');
}

// Every other confirmation keeps its label and reason, so review lists can put it first, but stays hidden with the
// rule.
/** The reason that hides the finding by default, or undefined when it shows. */
export function defaultHidingReason(
  finding: Pick<Finding, 'ruleId' | 'confidence' | 'confidenceReason'>,
): string | undefined {
  if (!isRuleHiddenByDefault(finding.ruleId) || isFactualConfirmation(finding)) return undefined;
  return reviewFirstRules.has(finding.ruleId) ? reviewFirstReason : unprovenRuleReason;
}
