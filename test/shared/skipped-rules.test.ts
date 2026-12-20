import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { loadSettings } from '../../lib/shared/config.js';
import { parseCheckArgs, skipsHiddenRules } from '../../lib/shared/check.js';
import { runHiddenRulesVariable } from '../../lib/shared/check-watch-process.js';
import { selectGoEngine } from '../../lib/performance/engine/go-binary.js';
import { configuredRuleIds } from '../../lib/shared/reporting/pillar-rules.js';
import {
  defaultAdmittedRules,
  isRuleHiddenByDefault,
  reviewFirstRules,
  unrunnableHiddenRules,
} from '../../lib/shared/review-first-rules.js';
import { pillarOfRule } from '../../lib/shared/rule-registry.js';
import { dropSkippedRules, selectSkippedRules, skippedRules } from '../../lib/shared/reporting/skipped-rules.js';
import type { Finding } from '../../lib/shared/types.js';
import { tempDirectory } from './temp-project.js';

const unprovenRule = 'array-repeated-find';
const factualRules = ['hardcoded-secret', 'committed-secret', 'dependency-known-vulnerability'];

function settingsWith(context: TestContext, config: Record<string, unknown>, files: Record<string, unknown> = {}) {
  const root = tempDirectory(context, 'loadwise-skipped-rules-');
  for (const [file, content] of Object.entries({ 'loadwise.config.json': config, ...files })) {
    fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
    fs.writeFileSync(path.join(root, file), JSON.stringify(content));
  }
  return { root, settings: loadSettings({ directory: root }) };
}

function finding(ruleId: string): Finding {
  return { file: 'a.ts', line: 1, column: 1, ruleId, message: 'm' };
}

function withEnvironment(context: TestContext, name: string, value: string | undefined): void {
  const previous = process.env[name];
  if (value === undefined) delete process.env[name];
  else process.env[name] = value;
  context.after(() => {
    if (previous === undefined) delete process.env[name];
    else process.env[name] = previous;
  });
}

test('every rule a default report leaves unrun would have had all its findings hidden', (context) => {
  withEnvironment(context, 'LOADWISE_SHOW_UNPROVEN_RULES', undefined);
  const { root, settings } = settingsWith(context, {});
  const skipped = unrunnableHiddenRules(settings);
  assert.ok(skipped.includes(unprovenRule));
  for (const ruleId of skipped) {
    assert.ok(['performance', 'reliability', 'security'].includes(pillarOfRule(ruleId) ?? ''), ruleId);
    const [result] = settings.apply([{ ...finding(ruleId), confidence: 'confirmed' }], root);
    assert.ok(result.contextualReason, ruleId);
  }
  const expected = [...configuredRuleIds()].filter(
    (ruleId) => isRuleHiddenByDefault(ruleId) && !reviewFirstRules.has(ruleId) && !factualRules.includes(ruleId),
  );
  assert.deepEqual(skipped.sort(), expected.sort());
});

test('admitted, requested, unregistered, accessibility and maintainability rules always run', (context) => {
  withEnvironment(context, 'LOADWISE_SHOW_UNPROVEN_RULES', undefined);
  const skipped = new Set(unrunnableHiddenRules(settingsWith(context, {}).settings));
  const alwaysRun = [
    ...defaultAdmittedRules,
    ...reviewFirstRules,
    'unused-import',
    'a11y-img-missing-alt',
    'migration-index-not-concurrent',
    'api-removed-field',
    'pg-transaction-on-pool',
    'pg-sequential-scan',
    'team-custom-rule',
  ];
  for (const ruleId of alwaysRun) assert.equal(skipped.has(ruleId), false, ruleId);
});

test('secret and dependency rules run, since a factual confirmation shows their findings', (context) => {
  const skipped = new Set(unrunnableHiddenRules(settingsWith(context, {}).settings));
  for (const ruleId of factualRules) {
    assert.equal(isRuleHiddenByDefault(ruleId), true, ruleId);
    assert.equal(skipped.has(ruleId), false, ruleId);
  }
});

test('a rule any config layer or path override sets to warn or error runs', (context) => {
  for (const level of ['warn', 'error', { level: 'warn' }]) {
    const top = settingsWith(context, { rules: { [unprovenRule]: level } });
    assert.equal(unrunnableHiddenRules(top.settings).includes(unprovenRule), false, JSON.stringify(level));
    const override = settingsWith(context, { overrides: [{ files: ['src/**'], rules: { [unprovenRule]: level } }] });
    assert.equal(unrunnableHiddenRules(override.settings).includes(unprovenRule), false, JSON.stringify(level));
  }
  const inherited = settingsWith(
    context,
    { extends: './policy/base.json' },
    { 'policy/base.json': { rules: { [unprovenRule]: 'error' } } },
  );
  assert.equal(unrunnableHiddenRules(inherited.settings).includes(unprovenRule), false);
  const off = settingsWith(context, { rules: { [unprovenRule]: 'off' } });
  assert.equal(unrunnableHiddenRules(off.settings).includes(unprovenRule), true);
});

test('showUnprovenRules and LOADWISE_SHOW_UNPROVEN_RULES run every rule', (context) => {
  withEnvironment(context, 'LOADWISE_SHOW_UNPROVEN_RULES', undefined);
  assert.deepEqual(unrunnableHiddenRules(settingsWith(context, { showUnprovenRules: true }).settings), []);
  const { root } = settingsWith(context, {});
  process.env.LOADWISE_SHOW_UNPROVEN_RULES = '1';
  assert.deepEqual(unrunnableHiddenRules(loadSettings({ directory: root })), []);
});

test('dropping skipped rules marks only the pillars that left rules unrun', (context) => {
  context.after(() => selectSkippedRules(false, { mayShowHiddenRule: () => false }));
  selectSkippedRules(false, { mayShowHiddenRule: () => false });
  const untouched = { findings: [finding(unprovenRule)] };
  dropSkippedRules(untouched, 'performance');
  assert.deepEqual(untouched, { findings: [finding(unprovenRule)] });
  selectSkippedRules(true, { mayShowHiddenRule: () => false });
  assert.ok(skippedRules().has(unprovenRule));
  const performance: { findings: Finding[]; skippedUnprovenRules?: boolean } = {
    findings: [finding(unprovenRule), finding('index-redundant-prefix')],
  };
  dropSkippedRules(performance, 'performance');
  assert.deepEqual(
    performance.findings.map(({ ruleId }) => ruleId),
    ['index-redundant-prefix'],
  );
  assert.equal(performance.skippedUnprovenRules, true);
  const accessibility: { findings: Finding[]; skippedUnprovenRules?: boolean } = {
    findings: [finding('a11y-img-missing-alt')],
  };
  dropSkippedRules(accessibility, 'accessibility');
  assert.equal(accessibility.skippedUnprovenRules, undefined);
  assert.equal(accessibility.findings.length, 1);
});

test('only a plain default check on the Go engine leaves hidden rules unrun', (context) => {
  const root = tempDirectory(context, 'loadwise-skip-check-');
  withEnvironment(context, 'LOADWISE_ENGINE', undefined);
  withEnvironment(context, runHiddenRulesVariable, undefined);
  withEnvironment(context, 'LOADWISE_EDITOR_SCAN', undefined);
  const skips = (...args: string[]) => skipsHiddenRules(parseCheckArgs([root, ...args]));
  assert.equal(skips('--json'), false, 'the JS engine runs every rule');
  selectGoEngine();
  assert.equal(skips(), true);
  assert.equal(skips('--json'), true);
  assert.equal(skips('--json', '--min-impact', 'high'), true);
  for (const args of [
    ['--include-contextual'],
    ['--confidence'],
    ['--review'],
    ['--report-unused-dismissals'],
    ['--fail-on', 'contract'],
    ['--format', 'sarif'],
    ['--format', 'editor'],
    [`--baseline=${path.join(root, 'baseline.json')}`],
    [`--write-baseline=${path.join(root, 'baseline.json')}`],
  ])
    assert.equal(skips(...args), false, args.join(' '));
  process.env[runHiddenRulesVariable] = '1';
  assert.equal(skips('--json'), false, 'a watch scan runs every rule');
});
