import assert from 'node:assert/strict';
import test from 'node:test';
import { buildScorecard, classifyStatus, formatCoverageSection, formatScorecard } from '../../scripts/scorecard.js';

const statusCases = [
  { name: '10 of 10 (bound 74%)', labels: 10, tp: 10, fp: 0, expected: 'provisional' },
  { name: '13 of 13', labels: 13, tp: 13, fp: 0, expected: 'provisional' },
  { name: '27 of 29 (bound rounds up to 80%)', labels: 29, tp: 27, fp: 2, expected: 'provisional' },
  { name: '29 of 30', labels: 30, tp: 29, fp: 1, expected: 'measured' },
  { name: '9 of 10', labels: 10, tp: 9, fp: 1, expected: 'provisional' },
  { name: '0 labels', labels: 0, tp: 0, fp: 0, expected: 'unmeasured' },
  { name: '5 labels', labels: 5, tp: 5, fp: 0, expected: 'thin' },
  { name: '10 labels, all missed (no precision sample)', labels: 10, tp: 0, fp: 0, expected: 'provisional' },
];

for (const { name, labels, tp, fp, expected } of statusCases) {
  test(`classifyStatus: ${name} is ${expected}`, () => {
    assert.equal(classifyStatus(labels, true, { tp, fp }), expected);
  });
}

test('classifyStatus reports not-scanned before anything else', () => {
  assert.equal(classifyStatus(30, false, { tp: 30, fp: 0 }), 'not-scanned');
});

function row(ruleId: string, tp: number, fp: number, status: 'measured' | 'provisional') {
  return {
    pillar: 'perf',
    ruleId,
    impact: 'medium',
    tp,
    fp,
    missed: 0,
    labels: tp + fp,
    precision: tp / (tp + fp),
    recall: 1,
    hasFix: false,
    status,
  };
}

test('scorecard section header counts provisional rules and prints pooled precision with its lower bound', () => {
  const markdown = formatScorecard({ perf: [row('big', 30, 0, 'measured'), row('small', 10, 0, 'provisional')] });
  assert.match(markdown, /^2 rules: 1 measured, 1 provisional, 0 thin, 0 unmeasured$/m);
  assert.match(markdown, /^Pooled labelled precision: 100% \(40\), 95% lower bound 93%$/m);
});

test('scorecard section header omits the provisional count when no rule is provisional', () => {
  const markdown = formatScorecard({ perf: [row('big', 30, 0, 'measured')] });
  assert.match(markdown, /^1 rules: 1 measured, 0 thin, 0 unmeasured$/m);
});

test('pooled precision weights active findings and includes false positives', () => {
  const markdown = formatScorecard({ perf: [row('big', 30, 0, 'measured'), row('small', 1, 9, 'provisional')] });
  assert.match(markdown, /^Pooled labelled precision: 78% \(40\), 95% lower bound 64%$/m);
});

test('historical labels alone do not establish precision for a rule or a checker', () => {
  const scorecard = buildScorecard(
    { perf: { ruleIds: ['fixed'], impactByRule: {} } },
    { 'perf/fixed': { tp: 0, fp: 14, missed: 0 } },
    {},
    { perf: new Set() },
  );
  assert.equal(scorecard.perf[0].status, 'provisional');
  assert.match(formatScorecard(scorecard), /^Pooled labelled precision: - \(no labelled TP or FP\)$/m);
});

test('scorecard legend explains each status', () => {
  const legend = formatCoverageSection(['repo-a'], []).join('\n');
  assert.match(legend, /80% floor before rounding/);
  assert.match(legend, /`provisional` .*below the floor or no labelled TP or FP/);
  for (const status of ['measured', 'provisional', 'thin', 'unmeasured', 'not-scanned']) {
    assert.match(legend, new RegExp(`\`${status}\` means|\\*\\*Status\\*\\*: \`${status}\``));
  }
});
