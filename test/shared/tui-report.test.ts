import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { parseCheckJsonToTuiFindings } from '../../lib/shared/tui/report.js';

function parse(report: unknown) {
  return parseCheckJsonToTuiFindings(JSON.stringify(report), '.');
}

test(
  'TUI normalizes slash-separated absolute paths on another Windows drive',
  { skip: process.platform !== 'win32' },
  () => {
    const file = 'D:/workspace/src/orders.ts';
    const report = JSON.stringify({ performance: { findings: [{ ruleId: 'sample', file }] } });
    const [finding] = parseCheckJsonToTuiFindings(report, 'C:\\project').findings;
    assert.equal(finding.file, file);
    assert.equal(finding.absPath, 'D:\\workspace\\src\\orders.ts');
  },
);

test('TUI explains missing checker output without obscuring an explicit coverage reason', () => {
  assert.deepEqual(parse({ performance: null }).coverage, ['performance incomplete: no report']);
  assert.deepEqual(
    parse({
      performance: null,
      _coverage: { performance: { status: 'incomplete', reason: 'timed out', exitCode: 2 } },
    }).coverage,
    ['performance incomplete: timed out (exit 2)'],
  );
  assert.throws(() => parse({ performance: null, _coverage: { performance: {} } }), /performance coverage/);
});

test('TUI rejects unidentified findings and includes the one-based position', () => {
  for (const invalid of [null, {}, { ruleId: ' ' }, { ruleId: 3 }]) {
    assert.throws(() => parse({ reliability: { findings: [{ ruleId: 'first' }, invalid] } }), /reliability finding 2/);
  }
});

test('malformed edits and review metadata cannot become safe TUI actions', () => {
  const change = { file: 'src/file.ts', line: 1, before: 'a', after: 'b' };
  const fixes = [
    { changes: [{ ...change, file: 42 }] },
    { changes: [{ ...change, line: -1 }] },
    { changes: [change], requiresReview: 'true' },
    { changes: [change], requiresExplicitSelection: 1 },
  ];
  for (const fix of fixes) {
    const finding = { ruleId: 'sample', id: 'a', file: change.file, fix: { safety: 'safe', ...fix } };
    const result = parse({ performance: { findings: [finding] } }).findings[0];
    assert.equal(result.fixable, false);
    assert.equal(result.absPath, path.resolve(change.file));
  }
});
