import assert from 'node:assert/strict';
import test from 'node:test';
import { parseCheckArgs } from '../../lib/shared/check-args.js';
import { scan } from '../../lib/shared/node-scan.js';
import { explainFinding } from '../../lib/shared/reporting/confidence.js';
import { unprovenRuleReason } from '../../lib/shared/review-first-rules.js';
import type { Finding } from '../../lib/shared/types.js';
import { tempProject } from './temp-project.js';

test('unused mock exports receive per-fixture guidance without reducing confidence', () => {
  const finding: Finding = { ruleId: 'unused-export', file: 'src/data.mock.ts', message: 'Unused fixture' };
  explainFinding(finding);
  assert.match(finding.verify ?? '', /specific fixture/);
  assert.equal(finding.confidence, 'likely');
});

test('confidence describes evidence and preserves contextual uncertainty', () => {
  const finding: Finding = { ruleId: 'large-module', message: 'Module exceeds the limit' };
  explainFinding(finding);
  assert.equal(finding.confidence, 'confirmed');
  assert.match(finding.verify ?? '', /limit/);
  finding.contextualReason = 'Generated module';
  explainFinding(finding);
  assert.equal(finding.confidence, 'possible');
  assert.equal(finding.confidenceReason, finding.contextualReason);
});

test('a rule confirmation survives default hiding but not a reason about the site', () => {
  const confirmed = { ruleId: 'open-redirect', message: 'Open redirect', confidence: 'confirmed' as const };
  const hidden: Finding = { ...confirmed, confidenceReason: 'The target is request data.' };
  hidden.contextualReason = unprovenRuleReason;
  explainFinding(hidden);
  assert.equal(hidden.confidence, 'confirmed');
  assert.equal(hidden.confidenceReason, 'The target is request data.');
  const doubted: Finding = { ...confirmed, confidenceReason: 'The target is request data.' };
  doubted.contextualReason = 'The redirect is in a test file.';
  explainFinding(doubted);
  assert.equal(doubted.confidence, 'possible');
  assert.equal(doubted.confidenceReason, doubted.contextualReason);
});

test('confidence selects JSON and rejects unsupported formats and invalid Node options', async () => {
  assert.equal(parseCheckArgs(['--confidence']).format, 'json');
  assert.throws(() => parseCheckArgs(['--confidence', '--format', 'sarif']), /requires JSON/);
  for (const key of ['confidence', 'includeContextual']) {
    assert.equal((await scan({ [key]: 'false' })).status, 'invalid-input');
  }
});

test('opting into confidence preserves findings, IDs, fixes and exit status', async (t) => {
  const directory = tempProject(t, {
    'tsconfig.json': '{"compilerOptions":{"types":[]}}',
    'index.ts': 'export function collect(items:string[]) {return items.reduce<string[]>((out,x)=>[...out,x],[])}\n',
    // The rule is hidden by default; this test is about the confidence of a shown finding.
    'loadwise.config.json': JSON.stringify({ rules: { 'reduce-copy-accumulator': 'error' } }),
  });
  const options = { directory, checkers: ['perf'], includeContextual: true } as const;
  const plain = await scan(options);
  const detailed = await scan({ ...options, confidence: true });
  assert.equal(plain.status, 'complete', plain.notes);
  assert.equal(detailed.status, 'complete', detailed.notes);
  assert.equal(plain.exitCode, detailed.exitCode);
  const findings = detailed.report.performance?.findings;
  assert.ok(findings);
  const copy = findings.find((f) => f.ruleId === 'reduce-copy-accumulator');
  assert.equal(copy?.confidence, 'likely');
  assert.match(copy.verify ?? '', /iterations/);
  for (const f of findings) {
    assert.ok(f.confidenceReason);
    delete f.confidence;
    delete f.confidenceReason;
    delete f.verify;
  }
  assert.deepEqual(findings, plain.report.performance?.findings);
});
