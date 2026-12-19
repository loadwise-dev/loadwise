import assert from 'node:assert/strict';
import test from 'node:test';
import {
  compareOutcomeLayer,
  compareReportLayer,
  compareRules,
  compareRuns,
  describeCell,
  type Json,
  type ParityReport,
  type TraceJob,
  type TraceSet,
} from '../../scripts/go-parity-compare.js';

const rule = 'swallowed-error';
const finding = (line: number, extra: Json = {}): Json => ({
  ruleId: rule,
  file: 'a.ts',
  line,
  column: 1,
  message: 'm',
  ...extra,
});
const report = (...findings: Json[]): ParityReport => ({ findings });
const job = (findings: Json[], plans: Array<[number, unknown]> = []): TraceJob => ({ outcome: { findings }, plans });
const trace = (...jobs: TraceJob[]): TraceSet =>
  new Map(jobs.map((entry, index): [number, TraceJob] => [index, entry]));
const compare = (
  js: Json[],
  go: Json[],
  jsPlans: Array<[number, unknown]> = [],
  goPlans: Array<[number, unknown]> = [],
) =>
  compareRules(
    { report: report(...js), trace: trace(job(js, jsPlans)) },
    { report: report(...go), trace: trace(job(go, goPlans)) },
    [rule],
  )[0];

test('equal findings pass with their count', () => {
  const comparison = compare([finding(1), finding(2)], [finding(1), finding(2)]);
  assert.equal(comparison.passed, true);
  assert.equal(describeCell(comparison), 'PASS 2');
});

test('a finding only the JS engine reports is missing', () => {
  const comparison = compare([finding(1), finding(2)], [finding(1)]);
  assert.equal(comparison.passed, false);
  assert.equal(comparison.report.missing, 1);
  assert.equal(comparison.outcome.missing, 1);
  assert.match(describeCell(comparison), /^FAIL missing 1/);
});

test('a finding only the Go engine reports is extra', () => {
  const comparison = compare([finding(1)], [finding(1), finding(3)]);
  assert.equal(comparison.report.extra, 1);
  assert.equal(comparison.report.examples[0].kind, 'extra');
});

test('the same location with another payload is a payload difference naming the keys', () => {
  const difference = compareReportLayer(
    report(finding(1, { hotPath: false, contextualReason: 'x' })),
    report(finding(1, { hotPath: true, contextualReason: 'y' })),
    rule,
  );
  assert.equal(difference.payload, 1);
  assert.equal(difference.missing + difference.extra, 0);
  assert.equal(difference.examples[0].detail, 'differs in contextualReason, hotPath');
});

test('key order alone is a payload difference', () => {
  const swapped: Json = { column: 1, ruleId: rule, file: 'a.ts', line: 1, message: 'm' };
  const difference = compareReportLayer(report(finding(1)), report(swapped), rule);
  assert.equal(difference.payload, 1);
  assert.equal(difference.examples[0].detail, 'differs in key order');
});

test('the same findings in another order are an order difference', () => {
  const difference = compareReportLayer(report(finding(1), finding(2)), report(finding(2), finding(1)), rule);
  assert.equal(difference.order, 2);
  assert.equal(difference.missing + difference.extra + difference.payload, 0);
});

test('different plans on equal findings fail the outcome layer only', () => {
  const comparison = compare([finding(1)], [finding(1)], [[0, { fix: 'a' }]], [[0, { fix: 'b' }]]);
  assert.equal(comparison.report.payload, 0);
  assert.equal(comparison.outcome.payload, 1);
  assert.equal(comparison.passed, false);
  assert.equal(comparison.outcome.examples[0].detail, 'differs in plans');
});

test('outcome jobs are matched by index and findings of other rules are ignored', () => {
  const js: TraceSet = new Map([[4, job([finding(1), { ...finding(9), ruleId: 'other' }])]]);
  const go: TraceSet = new Map([[4, job([finding(1)])]]);
  assert.equal(compareOutcomeLayer(js, go, rule).jsCount, 1);
  assert.equal(compareOutcomeLayer(js, go, rule).missing, 0);
  const extraJob: TraceSet = new Map([...go, [5, job([finding(2)])]]);
  assert.equal(compareOutcomeLayer(js, extraJob, rule).extra, 1);
});

test('a rule with no findings in either engine passes with zero evidence', () => {
  const comparison = compare([], []);
  assert.equal(comparison.passed, true);
  assert.equal(comparison.evidence, 0);
  assert.equal(describeCell(comparison), '- 0');
});

test('examples are limited to five per rule', () => {
  const many = Array.from({ length: 9 }, (_, index) => finding(index + 1));
  assert.equal(compareReportLayer(report(...many), report(), rule).examples.length, 5);
});

test('a whole-run comparison reports stderr lines found in one engine only', () => {
  const side = (stderr: string, scannedFiles: number) => ({
    stdout: '{}',
    stderr,
    exitCode: 1,
    report: { findings: [], scannedFiles },
  });
  const comparison = compareRuns(side('a\nb\n', 3), side('a\nc\n', 4));
  assert.deepEqual(comparison.stderrOnlyJs, ['b']);
  assert.deepEqual(comparison.stderrOnlyGo, ['c']);
  assert.equal(comparison.scannedFilesEqual, false);
  assert.equal(comparison.exitEqual, true);
  assert.equal(comparison.stdoutEqual, true);
});

test('a whole-run comparison ignores the engine label and nothing else in stdout', () => {
  const side = (stdout: string) => ({ stdout, stderr: '', exitCode: 0, report: { findings: [] } });
  const report = (engine: string, scannedFiles: number) => JSON.stringify({ scannedFiles, findings: [], engine });
  assert.equal(compareRuns(side(report('js', 3)), side(report('go', 3))).stdoutEqual, true);
  assert.equal(compareRuns(side(report('js', 3)), side(report('go', 4))).stdoutEqual, false);
  assert.equal(compareRuns(side('not json js'), side('not json go')).stdoutEqual, false);
});
