import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { loadSettings } from '../../lib/shared/config.js';
import {
  defaultAdmittedRules,
  defaultHidingReason,
  isDefaultHidingReason,
  isFactualConfirmation,
  isRuleHiddenByDefault,
  providerTokenEvidence,
  completePrivateKeyEvidence,
  reviewFirstReason,
  reviewFirstRules,
  serverCrashEvidence,
  shownWhenConfirmed,
  unprovenRuleReason,
} from '../../lib/shared/review-first-rules.js';
import { pillarOfRule } from '../../lib/shared/rule-registry.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { formatSarif } from '../../lib/shared/formats/sarif.js';
import { explainFinding } from '../../lib/shared/reporting/confidence.js';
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
const admittedRule = 'index-redundant-prefix';
const reviewFirstRule = 'node-callback-api';
const shownMaintainabilityRule = 'unused-import';
const accessibilityRule = 'a11y-img-missing-alt';

function settingsFor(context: TestContext, rules: Record<string, string>) {
  const root = tempDirectory(context, 'loadwise-review-first-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ rules }));
  return { root, settings: loadSettings({ directory: root }) };
}

function finding(ruleId: string, contextualReason?: string): Finding {
  return { file: 'a.ts', line: 1, column: 1, ruleId, message: 'm', ...(contextualReason && { contextualReason }) };
}

function committedAdmission(): RuleAdmissionReport {
  return JSON.parse(fs.readFileSync(path.join(packageRoot, RULE_ADMISSION_FILE), 'utf8'));
}

test('a performance, reliability or security rule not admitted by evidence is hidden by default', (context) => {
  const { root, settings } = settingsFor(context, {});
  for (const ruleId of [unprovenRule, 'swallowed-error', 'open-redirect', 'http-call-without-timeout']) {
    const [result] = settings.apply([finding(ruleId)], root);
    assert.equal(result.contextualReason, unprovenRuleReason, ruleId);
  }
});

test('an admitted rule stays in default output', (context) => {
  const { root, settings } = settingsFor(context, {});
  for (const ruleId of defaultAdmittedRules) {
    const [result] = settings.apply([finding(ruleId)], root);
    assert.equal(result.contextualReason, undefined, ruleId);
  }
});

test('accessibility and maintainability rules keep their review-first list', (context) => {
  const { root, settings } = settingsFor(context, {});
  const [demoted, shown, accessibility] = settings.apply(
    [finding(reviewFirstRule), finding(shownMaintainabilityRule), finding(accessibilityRule)],
    root,
  );
  assert.equal(demoted.contextualReason, reviewFirstReason);
  assert.equal(shown.contextualReason, undefined);
  assert.equal(accessibility.contextualReason, undefined);
});

test('a rule id no pillar registers, such as a rule pack rule, is unaffected', (context) => {
  const { root, settings } = settingsFor(context, {});
  const [result] = settings.apply([finding('team-custom-rule')], root);
  assert.equal(result.contextualReason, undefined);
});

test('database and trace rules, which the config cannot name, are unaffected', (context) => {
  const { root, settings } = settingsFor(context, {});
  const [result] = settings.apply([finding('pg-sequential-scan')], root);
  assert.equal(result.contextualReason, undefined);
});

test('migration, API contract and --fail-on contract rules, which the user requests by name, are unaffected', (context) => {
  const { root, settings } = settingsFor(context, {});
  const requested = ['migration-index-not-concurrent', 'api-removed-field', 'pg-transaction-on-pool'];
  for (const result of settings.apply(
    requested.map((ruleId) => finding(ruleId)),
    root,
  )) {
    assert.equal(result.contextualReason, undefined, result.ruleId);
    assert.equal(isRuleHiddenByDefault(result.ruleId), false, result.ruleId);
  }
});

test('an explicit warn or error level restores the rule to default output', (context) => {
  for (const level of ['warn', 'error']) {
    for (const ruleId of [unprovenRule, reviewFirstRule]) {
      const { root, settings } = settingsFor(context, { [ruleId]: level });
      const [result] = settings.apply([finding(ruleId)], root);
      assert.equal(result.contextualReason, undefined, `${ruleId} ${level}`);
      assert.equal(result.level, level);
    }
  }
});

test('an existing contextual reason is kept, even without opting in', (context) => {
  const { root, settings } = settingsFor(context, {});
  const [result] = settings.apply([finding(unprovenRule, 'Reviewed in source: fine.')], root);
  assert.equal(result.contextualReason, 'Reviewed in source: fine.');
});

test('a provider token or complete private key shows; other confirmed secrets keep their label but stay hidden', (context) => {
  const { root, settings } = settingsFor(context, {});
  for (const ruleId of ['hardcoded-secret', 'committed-secret']) {
    const [unconfirmed, token, keyBlock, otherConfirmation] = settings.apply(
      [
        finding(ruleId),
        { ...finding(ruleId), confidence: 'confirmed', confidenceReason: providerTokenEvidence },
        { ...finding(ruleId), confidence: 'confirmed', confidenceReason: completePrivateKeyEvidence },
        { ...finding(ruleId), confidence: 'confirmed', confidenceReason: 'The value looks like a credential.' },
      ],
      root,
    );
    assert.equal(unconfirmed.contextualReason, unprovenRuleReason, ruleId);
    for (const shown of [token, keyBlock]) {
      assert.equal(shown.contextualReason, undefined, ruleId);
      assert.equal(shown.confidence, 'confirmed', ruleId);
    }
    assert.equal(otherConfirmation.contextualReason, unprovenRuleReason, ruleId);
    assert.equal(otherConfirmation.confidence, 'confirmed', ruleId);
  }
});

test('a dependency advisory confirmed on the locked version shows', (context) => {
  const { root, settings } = settingsFor(context, {});
  const advisory: Finding = { ...finding('dependency-known-vulnerability'), confidence: 'confirmed' };
  const [confirmed, unresolved] = settings.apply([advisory, finding('dependency-known-vulnerability')], root);
  assert.equal(confirmed.contextualReason, undefined);
  assert.equal(unresolved.contextualReason, unprovenRuleReason);
});

test('a stream failure proven to crash the server shows; other findings of its rule stay hidden', (context) => {
  const { root, settings } = settingsFor(context, {});
  const ruleId = 'stream-pipe-unhandled-error';
  const proof = { confidence: 'confirmed', confidenceReason: serverCrashEvidence } as const;
  const [proven, otherConfirmation, likely, otherRule] = settings.apply(
    [
      { ...finding(ruleId), ...proof },
      { ...finding(ruleId), confidence: 'confirmed', confidenceReason: 'proven here' },
      { ...finding(ruleId), ...proof, confidence: 'likely' },
      { ...finding('http-call-without-timeout'), ...proof },
    ],
    root,
  );
  assert.equal(isRuleHiddenByDefault(ruleId), true);
  assert.equal(proven.contextualReason, undefined);
  assert.equal(proven.confidence, 'confirmed');
  for (const hidden of [otherConfirmation, likely, otherRule])
    assert.equal(hidden.contextualReason, unprovenRuleReason, hidden.ruleId);
});

test('only the exact confirmed reason for each exception can show a hidden rule', () => {
  for (const [ruleId, confidenceReason] of shownWhenConfirmed) {
    const finding = { ruleId, confidenceReason, confidence: 'confirmed' } as const;
    assert.equal(isRuleHiddenByDefault(ruleId), true, ruleId);
    assert.equal(defaultHidingReason(finding), undefined, ruleId);
    assert.equal(defaultHidingReason({ ...finding, confidence: 'likely' }), unprovenRuleReason, ruleId);
    assert.equal(
      defaultHidingReason({ ...finding, confidenceReason: 'different evidence' }),
      unprovenRuleReason,
      ruleId,
    );
  }
});

test('other confirmations keep their label and reason while hidden', (context) => {
  const { root, settings } = settingsFor(context, {});
  const ruleIds = [
    'node-sync-fs-in-async',
    'prisma-query-in-loop',
    'unbounded-promise-all',
    'json-parse-unguarded',
    'ssrf-request-url',
    'open-redirect',
    'auth-route-without-rate-limit',
    unprovenRule,
    reviewFirstRule,
  ];
  for (const ruleId of ruleIds) {
    assert.equal(isRuleHiddenByDefault(ruleId), true, ruleId);
    const confirmed: Finding = { ...finding(ruleId), confidence: 'confirmed', confidenceReason: 'proven here' };
    const [result] = settings.apply([confirmed], root);
    assert.ok(isDefaultHidingReason(result.contextualReason), ruleId);
    assert.equal(result.confidence, 'confirmed', ruleId);
    assert.equal(result.confidenceReason, 'proven here', ruleId);
    assert.equal(isFactualConfirmation(confirmed), false, ruleId);
  }
});

test('a likely or possible finding of a hidden rule is still hidden', (context) => {
  const { root, settings } = settingsFor(context, {});
  for (const confidence of ['likely', 'possible'] as const) {
    const [result] = settings.apply([{ ...finding(unprovenRule), confidence }], root);
    assert.equal(result.contextualReason, unprovenRuleReason, confidence);
  }
});

test('an analyzer reason outranks a rule confirmation and clears it', (context) => {
  const { root, settings } = settingsFor(context, {});
  const reviewed: Finding = { ...finding(unprovenRule, 'Reviewed in source: fine.'), confidence: 'confirmed' };
  const [result] = settings.apply([reviewed], root);
  assert.equal(result.contextualReason, 'Reviewed in source: fine.');
  assert.equal(result.confidence, undefined);
});

test('defaultHidingReason spares only factual confirmations of hidden rules', () => {
  assert.equal(defaultHidingReason({ ruleId: unprovenRule }), unprovenRuleReason);
  assert.equal(defaultHidingReason({ ruleId: reviewFirstRule }), reviewFirstReason);
  assert.equal(defaultHidingReason({ ruleId: unprovenRule, confidence: 'confirmed' }), unprovenRuleReason);
  assert.equal(defaultHidingReason({ ruleId: 'ssrf-request-url', confidence: 'confirmed' }), unprovenRuleReason);
  assert.equal(
    defaultHidingReason({
      ruleId: 'hardcoded-secret',
      confidence: 'confirmed',
      confidenceReason: providerTokenEvidence,
    }),
    undefined,
  );
  assert.equal(defaultHidingReason({ ruleId: admittedRule }), undefined);
  assert.equal(isRuleHiddenByDefault(shownMaintainabilityRule), false);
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

test('--confidence keeps a rule confirmation and its reason', () => {
  const confirmed: Finding = { ...finding(unprovenRule), confidence: 'confirmed', confidenceReason: 'proven' };
  explainFinding(confirmed);
  assert.equal(confirmed.confidence, 'confirmed');
  assert.equal(confirmed.confidenceReason, 'proven');
  assert.ok(confirmed.verify);
});

function settingsWithConfig(context: TestContext, config: Record<string, unknown>) {
  const root = tempDirectory(context, 'loadwise-show-unproven-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify(config));
  return { root, settings: () => loadSettings({ directory: root }) };
}

test('showUnprovenRules shows unproven rules at their normal level; review-first rules stay hidden', (context) => {
  const { root, settings } = settingsWithConfig(context, { showUnprovenRules: true });
  const [unproven, reviewFirst] = settings().apply([finding(unprovenRule), finding(reviewFirstRule)], root);
  assert.equal(unproven.contextualReason, undefined);
  assert.equal(unproven.level, undefined);
  assert.equal(reviewFirst.contextualReason, reviewFirstReason);
  assert.equal(settings().exitCount([unproven, reviewFirst]), 1);
});

test('LOADWISE_SHOW_UNPROVEN_RULES turns the switch on for a run, and the config value must be a boolean', (context) => {
  const { root, settings } = settingsWithConfig(context, {});
  const previous = process.env.LOADWISE_SHOW_UNPROVEN_RULES;
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_SHOW_UNPROVEN_RULES;
    else process.env.LOADWISE_SHOW_UNPROVEN_RULES = previous;
  });
  delete process.env.LOADWISE_SHOW_UNPROVEN_RULES;
  assert.equal(settings().apply([finding(unprovenRule)], root)[0].contextualReason, unprovenRuleReason);
  process.env.LOADWISE_SHOW_UNPROVEN_RULES = '1';
  assert.equal(settings().apply([finding(unprovenRule)], root)[0].contextualReason, undefined);
  const invalid = settingsWithConfig(context, { showUnprovenRules: 'yes' });
  assert.throws(invalid.settings, /showUnprovenRules must be true or false/);
});
