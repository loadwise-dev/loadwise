// The findings a default `loadwise fix` does not see: those of rules hidden by default, and lower-confidence ones.
// They are scanned with `--include-contextual`, and only those the visibility policy alone hides are fixed in bulk.
import path from 'node:path';
import { createTestWriteClassifier } from '../reporting/test-writes.js';
import { rulesByPillar } from '../rule-registry.js';
import { isDefaultHidingReason, isRuleHiddenByDefault } from '../review-first-rules.js';
import type { Finding } from '../types.js';

/** True for a finding the code itself makes doubtful: test source, reviewed line, dismissal or saved verdict. */
function doubtCheck(directory: string): (finding: Finding) => boolean {
  const classifyTestWrite = createTestWriteClassifier();
  return ({ contextualReason, file, ruleId }) => {
    if (!contextualReason) return false;
    if (!isDefaultHidingReason(contextualReason)) return true;
    // The default hiding reason takes the place of the test source one, so ask for that one again.
    return file !== undefined && classifyTestWrite(path.resolve(directory, file), ruleId) !== undefined;
  };
}

// Naming a hidden rule asks for its findings as if the rule were shown: nothing else becomes visible with it.
function findingsOfNamedRules(findings: Finding[], directory: string): Finding[] {
  const isDoubtful = doubtCheck(directory);
  return findings.filter((finding) => {
    if (!finding.contextualReason) return true;
    if (isRuleHiddenByDefault(finding.ruleId)) return !isDoubtful(finding);
    // A default maintainability scan lists its contract findings even when they are contextual.
    return rulesByPillar.maintainability.contractRules.has(finding.ruleId);
  });
}

// A bulk run must not apply a doubtful finding's edit, so it waits for `--id` like any explicit-selection fix.
function holdDoubtfulFixes(findings: Finding[], directory: string): { findings: Finding[]; held: Set<Finding> } {
  const isDoubtful = doubtCheck(directory);
  const held = new Set<Finding>();
  return {
    findings: findings.map((finding) => {
      if (!finding.fix || !isDoubtful(finding)) return finding;
      const waiting = { ...finding, fix: { ...finding.fix, requiresReview: true, requiresExplicitSelection: true } };
      held.add(waiting);
      return waiting;
    }),
    held,
  };
}

export { findingsOfNamedRules, holdDoubtfulFixes };
