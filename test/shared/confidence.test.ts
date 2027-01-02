import assert from 'node:assert/strict';
import test from 'node:test';
import { parseCheckArgs } from '../../lib/shared/check-args.js';
import { scan } from '../../lib/shared/node-scan.js';
import { tempProject } from './temp-project.js';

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
    'index.ts': [
      'export function collect(items:string[]) {return items.reduce<string[]>((out,x)=>[...out,x],[])}',
      'export function twice(items:string[]) {return items.reduce<string[]>((out,x)=>[...out,x,x],[])}',
    ].join('\n'),
    // Show both the proven single append and a copy outside that proof.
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
  const copies = findings.filter((finding) => finding.ruleId === 'reduce-copy-accumulator');
  assert.deepEqual(
    copies.map((finding) => finding.confidence),
    ['confirmed', 'likely'],
  );
  assert.match(copies[0].confidenceReason ?? '', /copies all earlier entries/);
  for (const copy of copies) assert.match(copy.verify ?? '', /iterations/);
  const original = plain.report.performance?.findings;
  assert.ok(original);
  for (const [index, finding] of findings.entries()) {
    assert.ok(finding.confidenceReason);
    // Proven findings already carry their evidence in ordinary JSON.
    if (!original[index]?.confidence) {
      delete finding.confidence;
      delete finding.confidenceReason;
    }
    delete finding.verify;
  }
  assert.deepEqual(findings, original);
});
