import assert from 'node:assert/strict';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { test, type TestContext } from 'node:test';
import { tempProject } from '../shared/temp-project.js';
import { executable } from '../../lib/performance/engine/native-runtime.js';
import type { Finding } from '../../lib/shared/types.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const trustedBindings = [
  { module: '@team/policy', export: 'check', use: 'redirect-target-predicate' },
  { module: '@team/policy', export: 'credentialGate', use: 'auth-route-middleware' },
  { module: '@team/default', export: 'default', use: 'auth-route-middleware' },
];

const source = [
  "import express from 'express';",
  "import { check as checkTarget, credentialGate as gate } from '@team/policy';",
  "import * as team from '@team/policy';",
  "import { credentialGate as otherGate } from '@other/policy';",
  "import type { credentialGate as typeGate } from '@team/policy';",
  'const app = express();',
  'const handler = () => {};',
  "app.post('/login', gate, handler);",
  "app.post('/signup', team.credentialGate, handler);",
  "app.post('/forgot-password', otherGate, handler);",
  "app.post('/reset-password', handler, gate);",
  "app.post('/verify-otp', typeGate, handler);",
  "function shadow(gate: unknown) { app.post('/otp', gate, handler); }",
  "app.get('/yes', (req, res) => { const target = req.query.next; if (checkTarget(target)) res.redirect(target); });",
  "app.get('/exit', (req, res) => { const target = req.query.next; if (!team.check(target)) return; res.redirect(target); });",
  "app.get('/unused', (req, res) => { const target = req.query.next; checkTarget(target); res.redirect(target); });",
  "app.get('/wrong', (req, res) => { const target = req.query.next; if (checkTarget(req.query.other)) res.redirect(target); });",
  "app.get('/else', (req, res) => { const target = req.query.next; if (!checkTarget(target)) res.redirect(target); });",
  "app.get('/changed', (req, res) => { let target = req.query.next; if (checkTarget(target)) { target = req.query.other; res.redirect(target); } });",
  "import defaultGate from '@team/default';",
  "app.post('/login', defaultGate, handler);",
  "app.post('/login', checkTarget, handler);",
  "app.post('/login', gate(), handler);",
  "app.post('/login', team['credentialGate'], handler);",
  "app.get('/alternate', (req, res) => { const target = req.query.next; if (checkTarget(target) || req.query.flag) res.redirect(target); });",
].join('\n');

function run(root: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, ...args], { cwd: root, encoding: 'utf8', windowsHide: true });
}

function trustedProject(context: TestContext) {
  return tempProject(context, {
    'routes.ts': source,
    'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true, types: [] }, include: ['*.ts'] }),
    'policy.json': JSON.stringify({ security: { trustedBindings } }),
  });
}

for (const engine of ['js', 'native']) {
  test(`trusted security bindings preserve findings and add proven context (${engine})`, (context) => {
    if (engine === 'native') {
      try {
        executable();
      } catch {
        context.skip('Optional native compiler unavailable');
        return;
      }
    }
    checkTrustedBindings(context, engine);
  });
}

function checkTrustedBindings(context: TestContext, engine: string) {
  const root = trustedProject(context);
  const baseline = run(root, 'sec', '--json', '--engine', engine, '--include-contextual');
  const configured = run(
    root,
    'sec',
    '--json',
    '--engine',
    engine,
    '--include-contextual',
    '--loadwise-config',
    'policy.json',
  );
  // Both rules are hidden by default, so listing their findings does not fail the run.
  assert.equal(baseline.status, 0, baseline.stderr);
  assert.equal(configured.status, 0, configured.stderr);
  const prior: Finding[] = JSON.parse(baseline.stdout).findings;
  const current: Finding[] = JSON.parse(configured.stdout).findings;
  // A redirect behind a configured target predicate is no longer confirmed (lines 14 and 15), so it
  // joins the rest of the review-first rule; every other finding keeps its reason.
  const predicateGuarded = (finding: Finding) =>
    finding.ruleId === 'open-redirect' && [14, 15].includes(finding.line ?? 0);
  for (const finding of prior.filter(predicateGuarded)) assert.equal(finding.confidence, 'confirmed');
  for (const finding of current.filter(predicateGuarded)) {
    assert.equal(finding.confidence, undefined);
    assert.match(finding.contextualReason ?? '', /hidden by default/);
  }
  assert.deepEqual(
    current
      .filter((finding) => !predicateGuarded(finding))
      .map(({ id, contextualReason }) => ({ id, contextualReason })),
    prior.filter((finding) => !predicateGuarded(finding)).map(({ id, contextualReason }) => ({ id, contextualReason })),
  );
  assert.deepEqual(
    current.filter(predicateGuarded).map(({ id }) => id),
    prior.filter(predicateGuarded).map(({ id }) => id),
  );
  const relevant = current.filter(({ ruleId }) => ['auth-route-without-rate-limit', 'open-redirect'].includes(ruleId));
  assert.deepEqual(
    relevant
      .flatMap(({ line, message }) => (message.includes('Configured binding') && line ? [line] : []))
      .sort((first, second) => first - second),
    [8, 9, 14, 15, 21],
  );
  assert.ok(relevant.some(({ line }) => line === 13));
  assert.ok(relevant.some(({ line }) => line === 17));
  assert.match(relevant.find(({ line }) => line === 8)?.message ?? '', /@team\/policy.*credentialGate.*verify/i);
  assert.match(relevant.find(({ line }) => line === 14)?.message ?? '', /@team\/policy.*check.*verify/i);
}

test('trusted security bindings reach the shared source analysis in unified check', (context) => {
  const root = trustedProject(context);
  const result = run(root, 'check', '--only', 'perf,sec', '--json', '--include-contextual', '--config', 'policy.json');
  assert.notEqual(result.status, 2, result.stderr);
  const findings: Finding[] = JSON.parse(result.stdout).security.findings;
  assert.match(
    findings.find(({ ruleId, line }) => ruleId === 'auth-route-without-rate-limit' && line === 8)?.message ?? '',
    /Configured binding/,
  );
  assert.match(
    findings.find(({ ruleId, line }) => ruleId === 'open-redirect' && line === 14)?.message ?? '',
    /Configured binding/,
  );
});

test('trusted binding config rejects wildcard identities, unknown uses and duplicates', (context) => {
  const root = tempProject(context, {
    'routes.ts': source,
    'policy.json': JSON.stringify({
      security: {
        trustedBindings: [
          { module: '@team/*', export: 'check', use: 'redirect-target-predicate' },
          { module: '@team/policy', export: '*', use: 'redirect-target-predicate' },
          { module: '@team/policy', export: 'check', use: 'authorization' },
          trustedBindings[0],
          trustedBindings[0],
        ],
      },
    }),
  });
  const result = run(root, 'sec', '--json', '--loadwise-config', 'policy.json', 'routes.ts');
  assert.equal(result.status, 2, result.stderr);
  for (const output of [
    /trustedBindings\[0\]\.module/,
    /trustedBindings\[1\]\.export/,
    /trustedBindings\[2\]\.use/,
    /duplicate binding/i,
  ])
    assert.match(result.stderr, output);
});
