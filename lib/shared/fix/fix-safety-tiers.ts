// Two fix tiers, like Ruff and Biome. A safe fix preserves behaviour, so `--apply` writes it. An unsafe fix may change
// what the program does and needs a person's review, so only `--unsafe-fixes`, `--all` or `--id` write it.
// `requiresReview` stays on the JSON output for older readers and always agrees with `safety: 'unsafe'`.
import type { FindingFix, FixSafety } from '../types.js';

const concurrencyReason = 'It changes the order, timing or concurrency of the calls, which can change results.';
const schemaReason = 'It changes the database schema or its migrations, which needs a deployment decision.';
const integrityReason = 'It changes transaction or write semantics, which can change stored data.';
const validationReason = 'It rejects or rewrites input that callers may rely on today.';
const behaviourReason = 'It changes runtime behaviour, not only how the code is written.';
// The batched lookup matches rows to items in JavaScript, so it only agrees with the per-item query when key types,
// formatting and collation match (a numeric '1.00' is not the key 1), and Redis Cluster rejects multi-slot batches.
const batchingReason =
  'It batches lookups and matches results by key in JavaScript, which differs on numeric, case-insensitive or cross-slot keys.';

// Rules whose generated fix is not provably behaviour-preserving. Fixes the generator already marks for review keep
// the generator's own reason. The reasons below are for rules that were not marked before.
const unsafeFixReasons: ReadonlyMap<string, string> = new Map([
  ['sequential-http-in-loop', concurrencyReason],
  ['promise-combinator-serial-await', concurrencyReason],
  ['known-reads-awaited-serially', concurrencyReason],
  ['count-then-page-serial', concurrencyReason],
  ['service-query-in-loop', concurrencyReason],
  ['pg-query-in-loop', batchingReason],
  ['prisma-query-in-loop', batchingReason],
  ['drizzle-query-in-loop', batchingReason],
  ['orm-query-in-loop', batchingReason],
  ['redis-command-in-loop', batchingReason],
  ['await-before-early-exit', 'It moves an await relative to an early exit, which reorders side effects.'],
  ['async-route-unhandled-rejection', 'It adds error handling that changes how a failing request responds.'],
  ['async-callback-unhandled-rejection', 'It adds error handling that changes how a failing callback behaves.'],
  ['guard-query-per-request', 'It caches a query result, which can serve stale data.'],
  ['unbounded-list-query', 'It adds a row limit, which changes what the query returns.'],
  ['list-query-overfetch', 'It narrows the selected columns, which changes the returned objects.'],
  ['prisma-distinct-in-memory', 'It moves de-duplication into the query, which can change ordering and results.'],
  ['prisma-relation-count-in-list', 'It rewrites the query shape, which changes the returned objects.'],
  ['json-parse-unguarded', 'It catches a parse failure, which changes what callers see on bad input.'],
  ['express-missing-compression', 'It adds middleware that changes every response.'],
  ['express-missing-helmet', 'It adds middleware that changes every response header.'],
  ['prisma-read-modify-write', integrityReason],
  ['prisma-dependent-writes', integrityReason],
  ['pg-dynamic-query-text', 'It rewrites query text, which can change what the query matches.'],
  ['pg-transaction-on-pool', integrityReason],
  ['pg-unreleased-checkout', integrityReason],
  ['pool-created-per-request-or-item', 'It moves a connection pool to shared state, which changes its lifetime.'],
  ['prisma-transaction-client-escape', integrityReason],
  ['prisma-scope-unverified', integrityReason],
  ['drizzle-scope-unverified', integrityReason],
  ['drizzle-unfiltered-write', integrityReason],
  ['typeorm-transaction-client-escape', integrityReason],
  ['db-unindexed-foreign-key', schemaReason],
  ['db-missing-index', schemaReason],
  ['db-slow-query-plan', schemaReason],
  ['db-unused-index', schemaReason],
  ['db-duplicate-index', schemaReason],
  ['index-missing-filter', schemaReason],
  ['index-missing-order', schemaReason],
  ['index-unusable-pattern', schemaReason],
  ['index-unusable-expression', schemaReason],
  ['index-missing-foreign-key', schemaReason],
  ['index-redundant-prefix', schemaReason],
  ['dom-xss-sink', validationReason],
  ['postmessage-missing-origin-check', validationReason],
  ['react-dangerously-set-inner-html', validationReason],
  ['nosql-operator-injection', validationReason],
  ['regex-from-input', validationReason],
  ['mysql-dynamic-query-text', validationReason],
  ['prisma-raw-unsafe-dynamic', validationReason],
  ['upload-client-filename', validationReason],
  ['open-redirect', validationReason],
  ['path-traversal', validationReason],
  [
    'secret-compared-non-constant-time',
    'Constant-time comparison needs equal-length buffers, which can change the result.',
  ],
  ['dockerfile-runs-as-root', 'Running as a non-root user can break file permissions in the image.'],
  ['dockerfile-add-remote-url', behaviourReason],
]);

/**
 * Stamps `safety` on a generated fix, in place because the comment-row bookkeeping is keyed by the fix object.
 * A fix is unsafe when its rule is classified as behaviour-changing or the generator asked for review.
 */
function applySafetyTier(ruleId: string, fix: FindingFix): void {
  const classified = unsafeFixReasons.get(ruleId);
  if (!(fix.requiresReview || fix.requiresExplicitSelection || classified)) {
    fix.safety = 'safe';
    return;
  }
  fix.requiresReview = true;
  fix.safety = 'unsafe';
  if (classified && !fix.safetyReason) fix.safetyReason = classified;
}

function fixSafetyOf(
  fix: Pick<FindingFix, 'requiresReview' | 'requiresExplicitSelection' | 'safety'> | undefined,
): FixSafety {
  return fix?.safety === 'unsafe' || fix?.requiresReview || fix?.requiresExplicitSelection ? 'unsafe' : 'safe';
}

export { applySafetyTier, fixSafetyOf, unsafeFixReasons };
