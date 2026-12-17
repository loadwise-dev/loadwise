import assert from 'node:assert/strict';
import test from 'node:test';
import { maintainabilityFixRuleIds } from '../../../lib/maintainability/cli/site-fix.js';
import { loadBuilders } from '../../../lib/performance/site-fix.js';
import { applySafetyTier, unsafeFixReasons } from '../../../lib/shared/fix/fix-safety-tiers.js';
import type { FindingFix } from '../../../lib/shared/types.js';
import { expectedFixTiers } from './fix-tier-table.js';

// 'unsafe' rules are unsafe at every site. 'site' rules have a generator that marks risky sites for review itself.
// 'safe' rules have no review mark in their builders. A new fix generator must be added to the table, which is the
// moment to decide its tier.
test('every rule with a fix generator has a deliberate tier', async () => {
  const builders = await loadBuilders();
  assert.ok(builders);
  const generated = new Set([...builders.keys(), ...maintainabilityFixRuleIds()]);
  const undeclared = [...generated].filter((ruleId) => !(ruleId in expectedFixTiers));
  assert.deepEqual(undeclared, [], 'add these rules to fix-tier-table.ts with a deliberate tier');
  const stale = Object.keys(expectedFixTiers).filter((ruleId) => !generated.has(ruleId));
  assert.deepEqual(stale, [], 'these rules no longer have a fix generator');
});

test('the tier table agrees with the unsafe rule list', () => {
  const unsafeInTable = Object.entries(expectedFixTiers)
    .filter(([, tier]) => tier === 'unsafe')
    .map(([ruleId]) => ruleId)
    .sort();
  const listedAndGenerated = [...unsafeFixReasons.keys()].filter((ruleId) => ruleId in expectedFixTiers).sort();
  assert.deepEqual(unsafeInTable, listedAndGenerated);
  for (const [ruleId, reason] of unsafeFixReasons) assert.ok(reason.length > 0, ruleId);
});

test('serial-to-concurrent rules are unsafe', () => {
  for (const ruleId of ['sequential-http-in-loop', 'count-then-page-serial', 'known-reads-awaited-serially'])
    assert.equal(expectedFixTiers[ruleId], 'unsafe', ruleId);
  assert.equal(expectedFixTiers['node-sync-fs-in-async'], 'site');
});

// The batched lookup groups by String(key) or a Map key, so a numeric '1.00', a citext match or a Redis Cluster
// cross-slot MGET can change results; none of these generators proves the equivalence, so `--apply` must skip them.
test('lookup batching rules are unsafe', () => {
  const batchingRules = [
    'pg-query-in-loop',
    'prisma-query-in-loop',
    'drizzle-query-in-loop',
    'orm-query-in-loop',
    'redis-command-in-loop',
  ];
  for (const ruleId of batchingRules) {
    assert.equal(expectedFixTiers[ruleId], 'unsafe', ruleId);
    const fix: FindingFix = { changes: [{ file: 'a.ts', line: 1, before: 'a', after: 'b' }] };
    applySafetyTier(ruleId, fix);
    assert.equal(fix.safety, 'unsafe', ruleId);
  }
});

test('applySafetyTier marks classified and review-flagged fixes unsafe and the rest safe', () => {
  const change = { file: 'a.ts', line: 1, before: 'a', after: 'b' };
  const classified: FindingFix = { changes: [change] };
  applySafetyTier('count-then-page-serial', classified);
  assert.deepEqual(
    [classified.safety, classified.requiresReview, typeof classified.safetyReason],
    ['unsafe', true, 'string'],
  );
  const flagged: FindingFix = { changes: [change], requiresReview: true };
  applySafetyTier('unused-import', flagged);
  assert.equal(flagged.safety, 'unsafe');
  const plain: FindingFix = { changes: [change] };
  applySafetyTier('unused-import', plain);
  assert.deepEqual([plain.safety, plain.requiresReview], ['safe', undefined]);
});
