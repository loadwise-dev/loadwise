import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { actionLogText, actionSummary, actionText } from '../../lib/shared/reporting/action-summary.js';
import type { ReportEntry } from '../../lib/shared/types/report-formats.js';

test('long summary locations keep distinct filenames and lines without splitting a Unicode character', () => {
  const directory = '😀' + 'a'.repeat(190);
  const findings = ['a.ts', 'b.ts'].map((filename, index) => ({
    file: `src/${directory}/${filename}`,
    line: 11 + index,
    ruleId: 'example',
    message: 'example',
  }));
  const summary = actionSummary([{ pillar: 'performance', root: '.', report: { findings } }]);
  const rows = summary.split('\n').filter((line) => line.startsWith('| example |'));
  assert.deepEqual(rows, [`| example | …${directory}/a.ts:11 | — |`, `| example | …${directory}/b.ts:12 | — |`]);
});

test('summary locations distinguish findings on one line and omit columns without a line', () => {
  const finding = { file: path.join('src', 'orders.ts'), ruleId: 'example', message: 'example' };
  const findings = [
    { ...finding, line: 9, column: 5 },
    { ...finding, line: 9, column: 42 },
    { ...finding, column: 3 },
  ];
  const summary = actionSummary([{ pillar: 'performance', root: '.', report: { findings } }]);
  const rows = summary.split('\n').filter((line) => line.startsWith('| example |'));
  assert.deepEqual(rows, [
    '| example | src/orders.ts:9:5 | — |',
    '| example | src/orders.ts:9:42 | — |',
    '| example | src/orders.ts | — |',
  ]);
});

test('the action summary keeps skipped files distinct from unavailable or complete checkers', () => {
  const summary = actionSummary([
    { pillar: 'performance', root: '.', report: { findings: [], skippedFiles: 2 } },
    { pillar: 'reliability', root: '.', report: { findings: [], skippedFiles: [{ file: 'a.ts', reason: 'error' }] } },
    { pillar: 'maintainability', root: '.', report: { findings: [], skippedFiles: [] } },
    { pillar: 'accessibility', root: '.', report: null },
  ]);
  assert.match(summary, /\| performance \| 0 \| 2 \| incomplete \|/);
  assert.match(summary, /\| reliability \| 0 \| 1 \| incomplete \|/);
  assert.match(summary, /\| maintainability \| 0 \| 0 \| complete \|/);
  assert.match(summary, /\| accessibility \| — \| — \| unavailable \|/);
});

test('only Actions log text breaks workflow delimiters', (context) => {
  const original = process.env.GITHUB_ACTIONS;
  context.after(() => {
    if (original === undefined) delete process.env.GITHUB_ACTIONS;
    else process.env.GITHUB_ACTIONS = original;
  });
  const finding = { file: '##[test].ts', line: 1, ruleId: 'example', message: 'std::string\n  :: text' };
  const entries: ReportEntry[] = [{ pillar: 'performance', root: '.', report: { findings: [finding] } }];
  process.env.GITHUB_ACTIONS = 'false';
  const plain = actionText(entries);
  assert.ok(plain.includes('##[test].ts'));
  assert.match(plain, /\n\s*:: text/);
  process.env.GITHUB_ACTIONS = 'true';
  const log = actionText(entries);
  assert.ok(log.includes('##\uFFFD[test].ts'));
  assert.match(log, /\n\uFFFD\s*:: text/);
  assert.ok(log.includes('std::string'));
  assert.equal(finding.file, '##[test].ts');

  for (const separator of ['\r\n', '\n', '\r', '\u2028', '\u2029']) {
    const prefix = separator.repeat(3);
    assert.equal(actionLogText(prefix + '\t:: text'), prefix + '\uFFFD\t:: text');
  }
});
