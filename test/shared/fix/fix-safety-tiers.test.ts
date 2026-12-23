import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { packagePath } from '../../../lib/shared/package-root.js';
import { expectedFixTiers } from './fix-tier-table.js';

// The tables the Go engine embeds: every rule with a fix generator, and why some are unsafe at every site.
const finishData: {
  sitefix: { javaScriptRules: string[]; unsafeFixReasons: Record<string, string> };
  maint: { fixRuleIds: string[] };
} = JSON.parse(fs.readFileSync(packagePath('engine/internal/finish/data/finish-data.json'), 'utf8'));
const { javaScriptRules, unsafeFixReasons } = finishData.sitefix;

// 'unsafe' rules are unsafe at every site. 'site' rules have a generator that marks risky sites for review itself.
// 'safe' rules have no review mark in their builders. A new fix generator must be added to the table, which is the
// moment to decide its tier.
test('every rule with a fix generator has a deliberate tier', () => {
  const generated = new Set([...javaScriptRules, ...finishData.maint.fixRuleIds]);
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
  const listedAndGenerated = Object.keys(unsafeFixReasons)
    .filter((ruleId) => ruleId in expectedFixTiers)
    .sort();
  assert.deepEqual(unsafeInTable, listedAndGenerated);
  for (const [ruleId, reason] of Object.entries(unsafeFixReasons)) assert.ok(reason.length > 0, ruleId);
});

test('serial-to-concurrent rules are unsafe', () => {
  for (const ruleId of ['sequential-http-in-loop', 'count-then-page-serial', 'known-reads-awaited-serially'])
    assert.equal(expectedFixTiers[ruleId], 'unsafe', ruleId);
});

test('new suspension points, cached lookups and deadlines always require review', () => {
  for (const ruleId of [
    'password-hash-sync-in-async',
    'node-sync-fs-in-async',
    'node-sync-crypto-in-async',
    'node-sync-compression-in-async',
    'array-repeated-find',
    'rebuild-lookup-in-loop',
    'http-call-without-timeout',
  ])
    assert.equal(expectedFixTiers[ruleId], 'unsafe', ruleId);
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
  for (const ruleId of batchingRules) assert.equal(expectedFixTiers[ruleId], 'unsafe', ruleId);
});
