// A rule records 'confirmed' from its evidence alone; the settings withdraw it while a contextual reason
// remains, so a reason a later stage clears does not cost the confirmation.
import assert from 'node:assert/strict';
import { test, type TestContext } from 'node:test';
import { loadSettings } from '../../lib/shared/config.js';
import { isDefaultHidingReason } from '../../lib/shared/review-first-rules.js';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { lint as lintPerformance, withProgram } from '../performance/helpers.js';
import { tempDirectory } from '../shared/temp-project.js';
import { lintBothWays, stubs } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const expressRoute = (body: string, preamble = '') =>
  [
    "import express from 'express';",
    preamble,
    'const app = express();',
    `app.get('/go', async (req, res) => { ${body} });`,
  ].join('\n');

function settle(context: TestContext, finding: Finding): Finding {
  const root = tempDirectory(context, 'loadwise-confirmation-');
  const [settled] = loadSettings({ directory: root }).apply([{ ...finding }], root);
  return settled;
}

function checkOrder(context: TestContext, finding: Finding | undefined) {
  assert.ok(finding);
  assert.ok(finding.contextualReason, 'the rule keeps its own reason');
  assert.equal(finding.confidence, 'confirmed', 'the rule records the evidence regardless of the reason');
  const withReason = settle(context, finding);
  assert.ok(withReason.contextualReason);
  assert.equal(withReason.confidence, undefined, 'a remaining reason withdraws the confirmation');
  // The strict default hides the rule once the reason is cleared, but the confirmation label and reason stay.
  const cleared = settle(context, { ...finding, contextualReason: undefined });
  assert.ok(isDefaultHidingReason(cleared.contextualReason), 'the strict default hides the unadmitted rule');
  assert.equal(cleared.confidence, 'confirmed');
  assert.equal(cleared.confidenceReason, finding.confidenceReason);
}

test('open-redirect: a validator-named check is contextual but the confirmation is settled later', (context) => {
  const source = expressRoute(
    'const next = req.query.r as string; if (isSiteUrl(next)) { res.redirect(next); }',
    'declare function isSiteUrl(url: string): boolean;',
  );
  const [finding] = lintBothWays(source, stubs.express).typed.filter(({ ruleId }) => ruleId === 'open-redirect');
  checkOrder(context, finding);
});

test('ssrf-request-url: a two-call hop is contextual but the confirmation is settled later', (context) => {
  const source = expressRoute(
    'await outer(req.query.url as string);',
    'async function inner(url: string) { await fetch(url); }\nasync function outer(url: string) { await inner(url); }',
  );
  const [finding] = lintBothWays(source, stubs.express).typed.filter(({ ruleId }) => ruleId === 'ssrf-request-url');
  checkOrder(context, finding);
});

test('json-parse-unguarded: a framework 500 reason is settled against the confirmation', (context) => {
  const [finding] = lintPerformance(
    'export function h(req: any, res: any) { res.json(JSON.parse(req.query.filter)); }',
  ).filter(({ ruleId }) => ruleId === 'json-parse-unguarded');
  checkOrder(context, finding);
});

test('unchecked-json-cast: a type-parameter reason is settled against the confirmation', (context) => {
  const [finding] = withProgram(
    'export function read<T extends { id: string }>(req: any) { const body = req.body as T; return body.id.trim(); }',
    {},
    analyzeFile,
  ).filter(({ ruleId }) => ruleId === 'unchecked-json-cast');
  checkOrder(context, finding);
});
