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
import { tempDirectory } from './temp-project.js';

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
  assert.deepEqual(read.sort(), [...shownWhenConfirmed.keys()].sort());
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
