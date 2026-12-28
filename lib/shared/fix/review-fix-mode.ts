import type { FindingFix } from '../types.js';

export function needsFixReview(fix: FindingFix | undefined): boolean {
  return Boolean(fix?.requiresReview || fix?.requiresExplicitSelection);
}
