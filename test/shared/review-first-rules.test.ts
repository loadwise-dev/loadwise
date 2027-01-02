import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { loadSettings } from '../../lib/shared/config.js';
import {
  additionalConfirmation,
  defaultAdmittedRules,
  isDefaultHidingReason,
  isRuleHiddenByDefault,
  reviewFirstReason,
  reviewFirstRules,
  shownWhenConfirmed,
  unprovenRuleReason,
} from '../../lib/shared/review-first-rules.js';
import { pillarOfRule } from '../../lib/shared/rule-registry.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { formatSarif } from '../../lib/shared/formats/sarif.js';
import { findingDetailLines } from '../../lib/shared/reporting/finding-text.js';
import {
  RULE_ADMISSION_FILE,
  admittedRuleIds,
  computeRuleAdmission,
  formatReport,
} from '../../scripts/rule-admission.js';
import type { RuleAdmissionReport } from '../../scripts/rule-admission.js';
import type { Finding } from '../../lib/shared/types.js';
import { tempDirectory, tempProject } from './temp-project.js';

const unprovenRule = 'array-repeated-find';
const shownMaintainabilityRule = 'unused-import';

function finding(ruleId: string, contextualReason?: string): Finding {
  return { file: 'a.ts', line: 1, column: 1, ruleId, message: 'm', ...(contextualReason && { contextualReason }) };
}

function committedAdmission(): RuleAdmissionReport {
  return JSON.parse(fs.readFileSync(path.join(packageRoot, RULE_ADMISSION_FILE), 'utf8'));
}

test('migration, API contract and --fail-on contract rules, which the user requests by name, are not hidden', () => {
  for (const ruleId of ['migration-index-not-concurrent', 'api-removed-field', 'pg-transaction-on-pool'])
    assert.equal(isRuleHiddenByDefault(ruleId), false, ruleId);
});

// The engine reads the same sentences from the policy, so it may not spell out a copy of one.
test('the engine evidence takes every confirmed exception from the rule data', () => {
  const source = fs.readFileSync(path.join(packageRoot, 'engine/internal/shared/evidence/evidence.go'), 'utf8');
  const read = Array.from(source.matchAll(/ShownWhenConfirmed\["([a-z0-9-]+)"\]/g), ([, ruleId]) => ruleId);
  // Rules that prove the same thing share a sentence, which the engine reads once.
  const sentences = new Set(read.map((ruleId) => shownWhenConfirmed.get(ruleId)));
  assert.ok(!sentences.has(undefined), 'a sentence is read by an unknown rule id');
  assert.deepEqual(
    [...shownWhenConfirmed].filter(([, sentence]) => !sentences.has(sentence)).map(([ruleId]) => ruleId),
    [],
  );
  for (const sentence of shownWhenConfirmed.values()) assert.ok(!source.includes(sentence), sentence);
  for (const [ruleId, sentence] of additionalConfirmation) {
    assert.ok(shownWhenConfirmed.has(ruleId), ruleId);
    assert.ok(source.includes(`AdditionalConfirmation["${ruleId}"]`), ruleId);
    assert.ok(sentence && !source.includes(sentence), sentence);
  }
});

test('the default policy knows which rules and reasons are its own', () => {
  assert.equal(isRuleHiddenByDefault(unprovenRule), true);
  assert.equal(isRuleHiddenByDefault(shownMaintainabilityRule), false);
  for (const ruleId of shownWhenConfirmed.keys()) assert.equal(isRuleHiddenByDefault(ruleId), true, ruleId);
  assert.ok(isDefaultHidingReason(reviewFirstReason));
  assert.ok(isDefaultHidingReason(unprovenRuleReason));
  assert.equal(isDefaultHidingReason('Reviewed in source: fine.'), false);
  assert.equal(isDefaultHidingReason(undefined), false);
});

test('the admitted allowlist equals the admitted rules in the committed evidence', () => {
  const report = committedAdmission();
  assert.deepEqual([...defaultAdmittedRules].sort(), admittedRuleIds(report).sort());
  const strictPillars = new Map([
    ['perf', 'performance'],
    ['rel', 'reliability'],
    ['sec', 'security'],
  ]);
  for (const { rule, pillar, admitted } of report.rules)
    if (admitted) assert.equal(pillarOfRule(rule), strictPillars.get(pillar), rule);
});

test('the committed admission evidence matches a fresh computation from the label files', () => {
  const committed = fs.readFileSync(path.join(packageRoot, RULE_ADMISSION_FILE), 'utf8').replaceAll('\r\n', '\n');
  assert.equal(committed, formatReport(computeRuleAdmission(packageRoot)), 'Run: npm run bench:rule-admission');
});

test('saved reports drop only the false positives a complete scan no longer shows', (context) => {
  const fp = (line: number) => ({ pillar: 'perf', ruleId: 'rule', file: 'a.ts', line, verdict: 'fp' });
  const labels = JSON.stringify([fp(1), fp(2), { ...fp(3), verdict: 'tp' }]);
  const criteria = { minLabelledSites: 1, minRepos: 1, minPrecision: 0, minLowerBound: 0 };
  const pool = {
    holdoutLabels: 'labels',
    blindLabels: [],
    devLabels: 'labels',
    devRepos: [],
    pillars: ['perf'],
    criteria,
  };
  const report = { performance: { findings: [{ ruleId: 'rule', file: 'a.ts', line: 1 }], scannedFiles: 1 } };
  const root = tempProject(context, {
    'bench/corpus/admission-pool.json': JSON.stringify(pool),
    'labels/scanned.json': labels,
    'labels/unscanned.json': labels,
    'labels/failed.json': labels,
    'reports/scanned.perf.json': JSON.stringify(report),
    'reports/failed.perf.failed.json': JSON.stringify({ ...report, _corpusIncompleteReason: 'timed out' }),
  });
  const counts = (reports?: string) => computeRuleAdmission(root, reports).rules.map(({ tp, n }) => [tp, n]);
  assert.deepEqual(counts(), [[3, 9]]);
  assert.deepEqual(counts(path.join(root, 'reports')), [[3, 8]]);
});

test('the review-first list holds only accessibility and maintainability rules', () => {
  for (const ruleId of reviewFirstRules)
    assert.ok(['maintainability', 'accessibility'].includes(pillarOfRule(ruleId) ?? ''), ruleId);
});

test('a confirmed finding shows its confidence in SARIF and text output', () => {
  const confirmed: Finding = {
    ...finding(unprovenRule),
    impactLevel: 'medium',
    confidence: 'confirmed',
    confidenceReason: 'The call runs per request.',
  };
  const log = JSON.parse(
    formatSarif([{ pillar: 'performance', root: process.cwd(), report: { findings: [confirmed] } }]),
  );
  assert.equal(log.runs[0].results[0].properties.confidence, 'confirmed');
  assert.ok(findingDetailLines(confirmed).includes('  Confirmed: The call runs per request.'));
  const hidden = { ...confirmed, contextualReason: unprovenRuleReason };
  assert.equal(
    findingDetailLines(hidden).some((line) => line.includes('Confirmed')),
    false,
  );
});

test('showUnprovenRules in the config must be a boolean', (context) => {
  const root = tempDirectory(context, 'loadwise-show-unproven-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ showUnprovenRules: 'yes' }));
  assert.throws(() => loadSettings({ directory: root }), /showUnprovenRules must be true or false/);
});
