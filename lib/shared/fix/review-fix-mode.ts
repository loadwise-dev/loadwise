import { AsyncLocalStorage } from 'node:async_hooks';
import type { FindingFix } from '../types.js';

const reviewFixMode = new AsyncLocalStorage<boolean>();

export function needsFixReview(fix: FindingFix | undefined): boolean {
  return Boolean(fix?.requiresReview || fix?.requiresExplicitSelection);
}

function withReviewFixes<Result>(enabled: boolean, run: () => Result): Result {
  return reviewFixMode.run(enabled, run);
}

function reviewFixesRequested(): boolean {
  return reviewFixMode.getStore() === true;
}

export { reviewFixesRequested, withReviewFixes };
