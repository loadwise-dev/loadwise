import assert from 'node:assert/strict';
import test from 'node:test';
import { commandsForProject, compareRuns, engineRunOf } from '../../scripts/engine-parity.js';
import { packagePath } from '../../lib/shared/package-root.js';
import type { Finding } from '../../lib/shared/types.js';

const finding = (ruleId: string, line = 1) => ({ file: 'a.ts', line, column: 2, ruleId, message: 'ignored' });
const run = (findings: Finding[], extra = {}, engine = 'js') => ({
  exitCode: 0,
  stderrFirstLine: '',
  result: { findings, scannedFiles: 3, engine, ...extra },
});
const native = (findings: Finding[], extra = {}) => run(findings, extra, 'native');

test('parity checks accessibility where the scanner can build a frontend program', () => {
  const commands = (project: string) => commandsForProject(packagePath('bench/recall/cases', project));
  assert.deepEqual(commands('perf-floating-promise'), ['perf', 'rel', 'sec']);
  assert.deepEqual(commands('detection-a11y-media'), ['perf', 'rel', 'sec', 'a11y']);
});

test('identical runs are the same, whatever the message or order', () => {
  const comparison = compareRuns(run([finding('a'), finding('b')]), native([finding('b'), finding('a')]));
  assert.equal(comparison.kind, 'same');
});

test('findings only the JS engine reports are listed as only-js', () => {
  const comparison = compareRuns(run([finding('a'), finding('b')]), native([finding('a')]));
  assert.equal(comparison.kind, 'different');
  assert.deepEqual(comparison.onlyJs, [{ ruleId: 'b', file: 'a.ts', line: '1', column: '2' }]);
  assert.deepEqual(comparison.onlyNative, []);
});

test('findings only the native engine reports are listed as only-native', () => {
  const comparison = compareRuns(run([finding('a')]), native([finding('a'), finding('a', 9)]));
  assert.equal(comparison.kind, 'different');
  assert.equal(comparison.onlyNative.length, 1);
  assert.equal(comparison.onlyNative[0].line, '9');
});

test('differing scanned or skipped files are a difference', () => {
  const scanned = compareRuns(run([]), native([], { scannedFiles: 4 }));
  assert.equal(scanned.kind, 'different');
  assert.equal(scanned.scannedDiffers, true);
  const skipped = compareRuns(run([]), native([], { skippedFiles: ['x.ts'] }));
  assert.equal(skipped.kind, 'different');
  assert.equal(skipped.skippedDiffers, true);
});

test('parity preserves duplicate counts, contextual visibility, exit status and approval tiers', () => {
  const site = finding('same-site');
  const duplicate = compareRuns(run([site, site]), native([site]));
  assert.equal(duplicate.kind, 'different');
  assert.equal(duplicate.onlyJs.length, 1);
  assert.equal(compareRuns(run([site]), { ...native([site]), exitCode: 1 }).kind, 'different');
  assert.equal(compareRuns(run([site]), native([{ ...site, contextualReason: 'test' }])).kind, 'different');
  const automatic = { ...site, fix: { changes: [] } };
  const review = { ...site, fix: { changes: [], requiresReview: true } };
  const explicit = { ...site, fix: { ...review.fix, requiresExplicitSelection: true } };
  for (const [left, right] of [
    [site, automatic],
    [automatic, review],
    [review, explicit],
  ]) {
    assert.equal(compareRuns(run([left]), native([right])).kind, 'different');
  }
});

test('parity compares proposed edits and selection keys within an approval tier', () => {
  const change = { file: 'a.ts', line: 1, before: 'foo', after: 'bar' };
  const site = { ...finding('same-site'), fix: { changes: [change] }, fixSelectionKey: 'first' };
  const differentEdit = { ...site, fix: { changes: [{ ...change, after: 'baz' }] } };
  assert.equal(compareRuns(run([site]), native([differentEdit])).kind, 'different');
  assert.equal(compareRuns(run([site]), native([{ ...site, fixSelectionKey: 'second' }])).kind, 'different');
  const reordered = { after: 'bar', before: 'foo', file: 'a.ts', line: 1 };
  assert.equal(compareRuns(run([site]), native([{ ...site, fix: { changes: [reordered] } }])).kind, 'same');
});

test('an engine exiting 2 makes the project not comparable', () => {
  const failed = { exitCode: 2, stderrFirstLine: 'native binary missing', result: null };
  const comparison = compareRuns(run([]), failed);
  assert.deepEqual(comparison, { kind: 'not-comparable', reason: 'native binary missing' });
});

test('a signal, malformed report, or engine fallback is not a comparable clean result', () => {
  const valid = { ...run([]), result: { findings: [], scannedFiles: 3, engine: 'js' } };
  const control = { ...valid, result: { ...valid.result, engine: 'native' } };
  assert.equal(compareRuns(valid, control).kind, 'same');
  assert.equal(compareRuns(valid, { ...control, exitCode: null }).kind, 'not-comparable');
  const malformed = { ...control, result: { scannedFiles: 3, engine: 'native' } };
  assert.equal(compareRuns(valid, malformed).kind, 'not-comparable');
  assert.equal(compareRuns(valid, valid).kind, 'not-comparable');
});

test('parity requires reported scan counts and nonempty fixture coverage', () => {
  for (const scannedFiles of [undefined, -1, 1.5, '3']) {
    assert.equal(compareRuns(run([], { scannedFiles }), native([], { scannedFiles })).kind, 'not-comparable');
  }
  const emptyJs = run([], { scannedFiles: 0 });
  const emptyNative = native([], { scannedFiles: 0 });
  assert.equal(compareRuns(emptyJs, emptyNative).kind, 'same');
  assert.equal(compareRuns(emptyJs, emptyNative, true).kind, 'not-comparable');
  assert.equal(compareRuns(run([]), native([]), true).kind, 'same');
});

test('runs that skipped the same unparseable files are compared; differing skips are a difference', () => {
  const skipped = { skippedFiles: [{ file: 'broken.ts', reason: 'parse error' }] };
  const jsRun = { ...run([finding('a')], skipped), exitCode: 2 };
  const nativeRun = { ...native([finding('a')], skipped), exitCode: 2 };
  assert.equal(compareRuns(jsRun, nativeRun).kind, 'same');
  const otherSkip = {
    ...native([finding('a')], { skippedFiles: [{ file: 'other.ts', reason: 'parse error' }] }),
    exitCode: 2,
  };
  assert.equal(compareRuns(jsRun, otherSkip).kind, 'different');
  const noSkips = { ...nativeRun, result: { ...nativeRun.result, skippedFiles: [] } };
  assert.equal(compareRuns(jsRun, noSkips).kind, 'not-comparable');
});

test('a report that is not comparable names its own state before a stderr note', () => {
  const noted = { ...native([], { scannedFiles: undefined }), stderrFirstLine: 'Note: a package is not installed.' };
  const comparison = compareRuns(run([]), noted);
  assert.equal(comparison.kind, 'not-comparable');
  const reason = comparison.kind === 'not-comparable' ? comparison.reason : '';
  assert.match(reason, /^expected a complete native report.*; stderr: Note: a package/);
});

test('a scan that skipped files exits 2 and its report is still read, but a spawn failure is not', () => {
  const report = { engine: 'js', findings: [], scannedFiles: 2, skippedFiles: [{ file: 'broken.ts', reason: 'x' }] };
  const skipped = engineRunOf('js', { status: 2, stdout: JSON.stringify(report), stderr: '' });
  assert.equal(skipped.exitCode, 2);
  assert.deepEqual(skipped.result, report);
  const failed = engineRunOf('js', { status: null, error: new Error('timed out'), stdout: '{}', stderr: '' });
  assert.equal(failed.result, null);
  assert.equal(failed.exitCode, 2);
});

test("skipped files are compared by file, not by each engine's reason", () => {
  const skipped = (reason: string) => ({ skippedFiles: [{ file: 'broken.ts', reason }] });
  const jsRun = { ...run([], skipped('parse error')), exitCode: 2 };
  const nativeRun = { ...native([], skipped('syntax error TS1005')), exitCode: 2 };
  assert.equal(compareRuns(jsRun, nativeRun).kind, 'same');
});
