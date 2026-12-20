// A default `loadwise check` hides the findings of unproven rules, so on the Go engine its checkers leave those rules
// unrun. The parent asks for it with the internal --skip-hidden-rules flag; this holds the set for the child's run.
import { unrunnableHiddenRules } from '../review-first-rules.js';
import { pillarOfRule } from '../rule-registry.js';
import type { Finding } from '../types.js';
import type { PillarName } from '../types/pillar-name.js';
import type { LoadwiseSettings } from '../types/settings.js';

let skipped: ReadonlySet<string> = new Set();

const skippedRulesNote =
  'Unproven rules were not run, so findings they would have hidden are not counted: add --all-findings to run them.';

/** Chooses the rules this run leaves unrun: none unless `enabled`. */
function selectSkippedRules(enabled: boolean, settings: Pick<LoadwiseSettings, 'mayShowHiddenRule'>): void {
  skipped = new Set(enabled ? unrunnableHiddenRules(settings) : []);
}

/** The rules this run leaves unrun. */
function skippedRules(): ReadonlySet<string> {
  return skipped;
}

/**
 * Drops the findings of the rules this run leaves unrun, wherever they came from, and marks the pillar's report when
 * it left any of its rules unrun. The checks Node runs beside the engine (files, dependencies) still run those rules.
 */
function dropSkippedRules(result: { findings: Finding[]; skippedUnprovenRules?: boolean }, pillar: PillarName): void {
  if (!skipped.size) return;
  result.findings = result.findings.filter((finding: Finding) => !skipped.has(finding.ruleId));
  if ([...skipped].some((ruleId) => pillarOfRule(ruleId) === pillar)) result.skippedUnprovenRules = true;
}

export { dropSkippedRules, selectSkippedRules, skippedRules, skippedRulesNote };
