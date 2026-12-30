import assert from 'node:assert/strict';
import test from 'node:test';
import { assertCompletedFix, checkedFindings, main, parseBenchArgs } from '../../scripts/fix-bench.js';
import {
  accountFailures,
  changedOutsideRegions,
  coverageProblems,
  hasCoverageProblems,
  introducedFindings,
  parseFixtureName,
  projectFileName,
  requireCompletedScan,
  unknownSelectors,
} from '../../scripts/fix-bench-logic.js';
import type { FixtureFailure, KnownFailure } from '../../scripts/fix-bench-logic.js';

test('fixture names give a kind and the real extension, with or without the .fixture suffix', () => {
  assert.deepEqual(parseFixtureName('positive.ts.fixture'), { kind: 'positive', extension: 'ts' });
  assert.deepEqual(parseFixtureName('edge.tsx'), { kind: 'edge', extension: 'tsx' });
  assert.deepEqual(parseFixtureName('negative.Dockerfile.fixture'), { kind: 'negative', extension: 'Dockerfile' });
  assert.equal(parseFixtureName('tsconfig.json'), undefined);
  assert.equal(parseFixtureName('notes.md'), undefined);
  assert.equal(projectFileName('positive', 'ts'), 'positive.ts');
  assert.equal(projectFileName('edge', 'Dockerfile'), 'Dockerfile');
});

test('the coverage ratchet fails on missing fixtures and on exceptions that are no longer needed', () => {
  const fixable = { perf: ['a', 'b', 'c'], rel: ['d'] };
  const clean = coverageProblems(fixable, { perf: ['a'], rel: ['d'] }, { perf: ['b', 'c'] });
  assert.equal(hasCoverageProblems(clean), false);

  const unlisted = coverageProblems(fixable, { perf: ['a'] }, { perf: ['b'] });
  assert.deepEqual(unlisted.missing, ['perf/c', 'rel/d']);
  assert.equal(hasCoverageProblems(unlisted), true);

  const grown = coverageProblems(fixable, { perf: ['a', 'b'], rel: ['d'] }, { perf: ['b', 'c'] });
  assert.deepEqual(grown.stale, ['perf/b']);
  assert.deepEqual(grown.missing, []);
});

test('the coverage ratchet rejects exceptions and fixtures for rules that are not fixable', () => {
  const problems = coverageProblems({ perf: ['a'] }, { perf: ['a', 'ghost'] }, { sec: ['gone'] });
  assert.deepEqual(problems.unknown, ['sec/gone']);
  assert.deepEqual(problems.orphaned, ['perf/ghost']);
  assert.equal(hasCoverageProblems(problems), true);
});

test('text outside the applied hunks must survive in order', () => {
  const original = ['// keep', 'const a = 1;', 'const b = 2;', 'const c = 3;'].join('\n');
  const range = [{ line: 3, lineCount: 1 }];

  const edited = ['// keep', 'const a = 1;', '// Loadwise note', 'const b = 20;', 'const c = 3;'].join('\n');
  assert.deepEqual(changedOutsideRegions(original, edited, range), []);

  const reformatted = ['// keep', 'const a  =  1;', 'const b = 20;', 'const c = 3;'].join('\n');
  assert.deepEqual(changedOutsideRegions(original, reformatted, range), [2]);

  const commentDropped = ['const a = 1;', 'const b = 20;', 'const c = 3;'].join('\n');
  assert.deepEqual(changedOutsideRegions(original, commentDropped, range), [1]);

  const reordered = ['// keep', 'const c = 3;', 'const a = 1;', 'const b = 20;'].join('\n');
  assert.equal(changedOutsideRegions(original, reordered, range).length > 0, true);
});

test('a pure insertion exempts no original line and a changed line ending is a violation', () => {
  const original = 'one\ntwo\n';
  assert.deepEqual(changedOutsideRegions(original, 'one\nnew\ntwo\n', [{ line: 2, lineCount: 0 }]), []);
  assert.deepEqual(changedOutsideRegions(original, 'one\r\ntwo\r\n', []), [1, 2]);
});

test('new findings are matched by rule, file and normalized line text, not by line number', () => {
  const finding = (rule: string, text: string, file = 'a.ts') => ({ rule, file, text });
  const before = [finding('r1', '  foo( x )'), finding('r2', 'bar()')];

  assert.deepEqual(introducedFindings(before, [finding('r1', 'foo( x )'), finding('r2', 'bar()')]), []);
  assert.deepEqual(introducedFindings(before, [finding('r2', 'bar()')]), []);
  assert.deepEqual(introducedFindings(before, [...before, finding('r2', 'bar()')]), ['r2 | a.ts | bar()']);
  assert.deepEqual(introducedFindings(before, [...before, finding('r3', 'baz()', 'b.ts')]), ['r3 | b.ts | baz()']);
});

test('known failures are reported but tolerated, and a known failure that passes is stale', () => {
  const failure = (rule: string, property: FixtureFailure['property']): FixtureFailure => ({
    rule,
    fixture: 'edge.ts.fixture',
    property,
    detail: 'detail',
  });
  const known: KnownFailure[] = [
    { rule: 'perf/a', fixture: 'edge.ts.fixture', property: 'types', reason: 'adds a type error' },
    { rule: 'perf/b', fixture: 'edge.ts.fixture', property: 'untouched', reason: 'reformats' },
  ];
  const ran = new Set(['perf/a/edge.ts.fixture', 'perf/b/edge.ts.fixture', 'perf/c/edge.ts.fixture']);

  const accounting = accountFailures([failure('perf/a', 'types'), failure('perf/c', 'scope')], known, ran);
  assert.deepEqual(
    accounting.known.map(({ rule }) => rule),
    ['perf/a'],
  );
  assert.deepEqual(
    accounting.unexpected.map(({ rule, property }) => [rule, property]),
    [['perf/c', 'scope']],
  );
  assert.deepEqual(
    accounting.stale.map(({ rule }) => rule),
    ['perf/b'],
  );

  const filtered = accountFailures([], known, new Set(['perf/a/edge.ts.fixture']));
  assert.deepEqual(
    filtered.stale.map(({ rule }) => rule),
    ['perf/a'],
  );
});

test('a checker run that exits with a status other than 0 or 1 is an incomplete scan', () => {
  assert.doesNotThrow(() => requireCompletedScan(0, 'loadwise perf --json'));
  assert.doesNotThrow(() => requireCompletedScan(1, 'loadwise perf --json'));
  assert.throws(() => requireCompletedScan(2, 'loadwise perf --json'), /exited with status 2; the scan is incomplete/);
  assert.throws(() => requireCompletedScan(null, 'loadwise perf --json'), /incomplete/);
});

test('selectors that match no known checker or rule are reported', () => {
  const known = [
    ['perf', 'sec'],
    ['a', 'b'],
  ] as const;
  assert.deepEqual(unknownSelectors({ rules: new Set(['a']), checkers: new Set(['perf']) }, ...known), []);
  assert.deepEqual(unknownSelectors({ rules: new Set(['not-a-rule']), checkers: new Set(['nope']) }, ...known), [
    'checker nope',
    'rule not-a-rule',
  ]);
});

test('fix benchmarks reject empty selectors and unsafe concurrency counts', () => {
  for (const selector of ['--checkers=', '--rules=', '--rules= ', '--checkers=perf,']) {
    assert.throws(() => parseBenchArgs([selector]), /nonempty/, selector);
  }
  assert.throws(() => parseBenchArgs(['--concurrency=9007199254740992']), /positive integer/);
  assert.equal(parseBenchArgs(['--rules', 'unreachable-code']).rules, 'unreachable-code');
  assert.equal(parseBenchArgs([]).checkers, undefined);
});

test('a known rule and checker with no common fixtures cannot pass an empty benchmark', async (context) => {
  const error = context.mock.method(console, 'error', () => {});
  context.mock.method(console, 'log', () => {});
  assert.equal(await main(['--checkers', 'rel', '--rules', 'numeric-sort-for-extreme']), 1);
  assert.match(error.mock.calls[0]?.arguments[0], /No fixtures/);
});

test('fix benchmarks require an applied run even when the fixture remains unchanged', () => {
  const unchanged = { dryRun: false, changedFiles: 0, applied: [] };
  const changed = { ...unchanged, changedFiles: 1, applied: [{ ruleId: 'target', message: 'example' }] };
  assertCompletedFix(0, unchanged);
  assertCompletedFix(0, changed);
  assert.throws(() => assertCompletedFix(1, unchanged), /incomplete fix/);
  for (const report of [
    null,
    {},
    { ...unchanged, dryRun: true },
    { ...unchanged, changedFiles: -1 },
    { ...unchanged, changedFiles: 1 },
    { ...changed, changedFiles: 0 },
    { ...changed, applied: [{}] },
  ]) {
    assert.throws(() => assertCompletedFix(0, report), /incomplete fix/);
  }
});

test('empty fix benchmark findings require a complete report for the fixture rule', () => {
  const complete = { findings: [], scannedFiles: 1 };
  assert.deepEqual(checkedFindings(complete, 'target'), []);
  assert.deepEqual(checkedFindings({ ...complete, skippedFiles: [], partialRules: ['other'] }, 'target'), []);
  for (const report of [
    {},
    { scannedFiles: 1 },
    { ...complete, findings: [{}] },
    { ...complete, scannedFiles: 0 },
    { ...complete, skippedFiles: -1 },
    { ...complete, skippedFiles: ['unknown.ts'] },
    { ...complete, skippedRules: ['target'] },
    { ...complete, skippedRules: [{ ruleId: 'target' }] },
    { ...complete, partialRules: ['other', null] },
    { ...complete, partialRules: ['target'] },
    { ...complete, partialRules: {} },
  ]) {
    assert.throws(() => checkedFindings(report, 'target'), /incomplete/);
  }
});

test('a failed fix benchmark run neither satisfies nor retires an expected finding failure', () => {
  const site = { rule: 'perf/target', fixture: 'negative.ts' };
  const error: FixtureFailure = { ...site, property: 'runError', detail: 'incomplete' };
  const known: KnownFailure = { ...site, property: 'noFinding', reason: 'known false positive' };
  assert.deepEqual(accountFailures([error], [known], new Set(['perf/target/negative.ts'])), {
    known: [],
    unexpected: [error],
    stale: [],
  });
});
