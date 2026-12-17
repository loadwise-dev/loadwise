import { isDefaultHidingReason } from '../review-first-rules.js';
import type { Finding } from '../types.js';

// Confidence describes the reported fact. Severity, fix safety and estimated impact are independent.
const countedRules = new Set([
  'large-module',
  'large-class',
  'long-parameter-list',
  'deep-control-flow',
  'high-branch-complexity',
]);
const checks = new Map<string, string>([
  [
    'reduce-copy-accumulator',
    'Check how many iterations copy the result and whether each step adds new entries. Repeated keys can keep an object small.',
  ],
  [
    'loop-copy-accumulator',
    'Check loop bounds, early exits and whether later iterations copy values added by earlier ones.',
  ],
  ['array-repeated-find', 'Measure both the number of searches and the typical position of the first match.'],
  ['array-repeated-membership', 'Check the size and reuse of the lookup list before replacing it with a Set.'],
  [
    'orm-deep-offset',
    'Check the effective offset after option spreads and the execution plan for a representative page.',
  ],
  ['orm-cartesian-include', 'Check which relations are joined and the number of children per parent.'],
  ['node-event-listener-leak', 'Trace emitter lifetime and removal on success, error and cancellation paths.'],
  ['unbounded-module-cache', 'Check key cardinality, eviction and the lifetime of the process.'],
  ['node-sync-compression-in-async', 'Measure input sizes and event-loop delay under representative concurrency.'],
  ['floating-promise', 'Follow the selected overload and confirm who handles rejection on every path.'],
  [
    'async-callback-unhandled-rejection',
    'Check whether the caller awaits the callback or handles its rejected promise.',
  ],
  [
    'async-promise-executor',
    'Check that every failure settles the outer promise and that any ignored rejection is handled.',
  ],
  ['unbounded-promise-all', 'Check the input bound and whether a scheduler limits work before promises are started.'],
  ['unguarded-boundary-access', 'Check validation and narrowing on every path from the external input to the access.'],
  ['unused-export', 'Check type-only consumers, package entry points and external users before removing the export.'],
  ['a11y-clickable-non-interactive', 'Use the keyboard to verify that the same action is available without a pointer.'],
]);

// Also the first item of the checklist `agent triage` gives an agent for each finding.
export function verification(finding: Pick<Finding, 'ruleId' | 'file' | 'trace'>): string {
  const rule = finding.ruleId;
  if (rule === 'unused-export' && /\.mock\.[cm]?[jt]sx?$/i.test(finding.file ?? ''))
    return 'Check whether this specific fixture is part of a test contract or loaded dynamically. Other exports in the same mock module may be obsolete.';
  if (rule.endsWith('-query-in-loop'))
    return 'Follow the runtime implementation and compare query counts for one and several items. Check for batching and cache hits.';
  return (
    checks.get(rule) ??
    (finding.trace?.length
      ? 'Follow the recorded trace and check which branches are reachable with real inputs.'
      : 'Inspect the reported location and its callers, then test the behavior with representative inputs.')
  );
}

// A rule's confirmation does not outrank a contextual reason: the finding stays contextual and is no longer confirmed.
// Default hiding says only that the rule is unproven, not that this site is doubtful, so triage keeps the label.
export function withdrawConfirmation(finding: Finding): void {
  if (finding.confidence !== 'confirmed' || isDefaultHidingReason(finding.contextualReason)) return;
  delete finding.confidence;
  delete finding.confidenceReason;
}

export function explainFinding(finding: Finding): void {
  const keptConfirmation =
    finding.confidence === 'confirmed' &&
    finding.confidenceReason &&
    (!finding.contextualReason || isDefaultHidingReason(finding.contextualReason));
  if (keptConfirmation) {
    // The rule proved its strong-evidence condition at this site, so its own reason stays; default hiding only
    // says the rule as a whole is unproven.
  } else if (finding.contextualReason) {
    finding.confidence = 'possible';
    finding.confidenceReason = finding.contextualReason;
  } else if (countedRules.has(finding.ruleId)) {
    finding.confidence = 'confirmed';
    finding.confidenceReason =
      'The source measurement exceeds the configured limit. Whether to refactor remains a judgment call.';
    finding.verify =
      'Compare the reported count with the project limit and review the responsibilities of the affected code.';
    return;
  } else {
    finding.confidence = 'likely';
    finding.confidenceReason = finding.trace?.length
      ? 'The analyzer traced the reported path. Runtime inputs can affect whether it executes.'
      : 'The source matches this rule. Its practical impact depends on how the code is used.';
  }
  finding.verify = verification(finding);
}
