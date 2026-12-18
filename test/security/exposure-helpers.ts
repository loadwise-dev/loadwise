// Shared by the exposure rule tests: findings of one rule, with and without installed types.
import assert from 'node:assert/strict';
import { lintBothWays } from './helpers.js';
import { defaultHidingReason } from '../../lib/shared/review-first-rules.js';
import type { LocatedFinding } from '../types/security.js';

function findingsOf(ruleId: string, source: string, files: Record<string, string> = {}) {
  const { typed, untyped } = lintBothWays(source, files);
  assert.ok(untyped.length <= typed.length);
  return typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

// Findings shown by default, as the CLI selects them.
function defaultFindingsOf(ruleId: string, source: string, files: Record<string, string> = {}) {
  return findingsOf(ruleId, source, files).filter((finding: LocatedFinding) => !finding.contextualReason);
}

// Findings the CLI shows under its final visibility policy: not contextual, and not hidden by the strict default
// for a rule whose precision is not yet proven.
function visibleFindingsOf(ruleId: string, source: string, files: Record<string, string> = {}) {
  return defaultFindingsOf(ruleId, source, files).filter((finding: LocatedFinding) => !defaultHidingReason(finding));
}

export { findingsOf, defaultFindingsOf, visibleFindingsOf };
