import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pillarOfRule, pillarOrder, rulesByPillar } from '../../lib/shared/rule-registry.js';
import { polyglotRules } from '../../lib/shared/rules/reliability/rule-ids.js';
import { packageRoot } from '../../lib/shared/package-root.js';

// Helper matches of the bundled rules that the engine consumes before it publishes findings.
const javaDesModeEvidenceRule = 'java-des-cipher-mode-evidence';
const rubyModelEvidenceRule = 'ruby-active-record-model-evidence';

const root = packageRoot;

// Every id the pillar's impact table lists, which covers its known rules and its standalone ones.
function idsOf(pillar: (typeof pillarOrder)[number]): string[] {
  return Object.keys(rulesByPillar[pillar].impactByRule);
}

function polyglotIds(directory: string): string[] {
  const rules = path.join(root, 'polyglot', directory, 'rules');
  if (!fs.existsSync(rules)) return [];
  return (
    fs
      .readdirSync(rules)
      // input.yml holds parse and compatibility probes that mark skipped files, not findings.
      .filter((file) => file !== 'input.yml')
      .flatMap((file) => [...fs.readFileSync(path.join(rules, file), 'utf8').matchAll(/^id: (\S+)$/gm)])
      .map((match) => match[1])
  );
}

test('no rule id belongs to two pillars', () => {
  const owners = new Map<string, string[]>();
  for (const pillar of pillarOrder) {
    for (const ruleId of idsOf(pillar)) owners.set(ruleId, [...(owners.get(ruleId) ?? []), pillar]);
  }
  const shared = [...owners].filter(([, pillars]) => pillars.length > 1);
  assert.deepEqual(shared, []);
});

test('every known rule has an impact in its own pillar', () => {
  for (const pillar of pillarOrder) {
    for (const ruleId of rulesByPillar[pillar].knownRules) {
      assert.equal(pillarOfRule(ruleId), pillar, ruleId);
    }
  }
});

test('every contract rule is one of its pillar rules', () => {
  for (const pillar of pillarOrder) {
    for (const ruleId of rulesByPillar[pillar].contractRules) assert.equal(pillarOfRule(ruleId), pillar, ruleId);
  }
});

test('each polyglot rule set reports only its own pillar rules', () => {
  for (const pillar of ['performance', 'reliability', 'security'] as const) {
    const ruleIds = polyglotIds(pillar);
    if (pillar !== 'reliability') {
      // The adapters consume these helper matches before publishing findings.
      const evidenceRule = pillar === 'security' ? javaDesModeEvidenceRule : rubyModelEvidenceRule;
      assert.equal(ruleIds.filter((ruleId) => ruleId === evidenceRule).length, 1);
      assert.equal(pillarOfRule(evidenceRule), undefined);
      ruleIds.splice(ruleIds.indexOf(evidenceRule), 1);
    }
    for (const ruleId of ruleIds) assert.equal(pillarOfRule(ruleId), pillar, ruleId);
  }
  assert.deepEqual(polyglotIds('reliability').sort(), [...polyglotRules].sort());
});

test('reliability owns the rules it took from performance and maintainability', () => {
  for (const ruleId of [
    'floating-promise',
    'http-call-without-timeout',
    'pg-transaction-on-pool',
    'webhook-missing-idempotency-check',
    'swallowed-error',
    'sql-insert-truncated-at-semicolon',
    'csharp-async-void',
  ]) {
    assert.equal(pillarOfRule(ruleId), 'reliability', ruleId);
  }
  assert.ok(idsOf('reliability').some((ruleId) => ruleId.startsWith('migration-')));
  assert.ok(idsOf('reliability').some((ruleId) => ruleId.startsWith('api-')));
});
