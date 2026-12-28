// Match the engine's review protection in finish/review.go and perf/requestnode/review_context.go.
const protectedRules = new Set([
  'file-placement',
  'folder-boundary',
  'data-access-boundary',
  'query-mutates-state',
  'pg-transaction-on-pool',
  'prisma-scope-unverified',
  'drizzle-scope-unverified',
  'prisma-transaction-client-escape',
  'typeorm-transaction-client-escape',
  'orm-transaction-client-escape',
  'prisma-read-modify-write',
]);

export function canDismiss(ruleId: string): boolean {
  return !protectedRules.has(ruleId);
}
