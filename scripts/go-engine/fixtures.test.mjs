import assert from 'node:assert/strict';
import test from 'node:test';
import { fixtureCoverage, replayFailed, replayResult, selectGoldens } from './fixtures.mjs';

const all = { rules: [], units: [] };
const source = 'goldens/perf/source/1.json';
const quiet = 'goldens/perf/_unattributed/1.json';
const migration = 'goldens/rel/migration-index-not-concurrent/1.json';
const index = {
  files: [
    { file: source, ruleIds: ['first', 'second'] },
    { file: 'goldens/perf/source/2.json', ruleIds: ['first'] },
    { file: quiet, ruleIds: [] },
    { file: migration, ruleIds: ['migration-index-not-concurrent'] },
    { file: 'goldens/maint/_unattributed/1.json', ruleIds: [] },
  ],
};

test('accounting respects scoped filters and counts a limited path once', () => {
  const { files, skipped } = selectGoldens(index, ['first', 'second'], { ...all, units: ['source'], limit: 1 });
  assert.deepEqual([...files], [[source, new Set(['first', 'second'])]]);
  const coverage = fixtureCoverage([{ path: source, status: 'pass' }], skipped, assert.fail);
  assert.equal(coverage.totals.inScope, 2);
  assert.deepEqual(coverage.limited, ['goldens/perf/source/2.json']);
  assert.equal(replayFailed([], coverage, true), false);
  assert.deepEqual(selectGoldens(index, ['maint'], { ...all, maint: true }).skipped, []);
  assert.deepEqual(selectGoldens(index, ['first'], { ...all, rules: ['first'] }).skipped, []);
});

test('a passing replay keeps its input caveat and an unexpected finding still fails a quiet call', () => {
  const golden = { checker: 'perf', entry: 'analyzeSources', ruleIds: [], expected: [] };
  const rules = new Set(['unattributed']);
  const note = 'the replay used the engine predicate';
  const result = replayResult(quiet, golden, rules, { status: 'ok', findings: [], note }, rules);
  const coverage = fixtureCoverage([result], [], assert.fail);
  assert.deepEqual(coverage.notes, [{ path: quiet, entry: golden.entry, note }]);
  assert.equal(coverage.totals.pass, 1);
  const extra = { status: 'ok', findings: [{ ruleId: 'unexpected' }] };
  assert.equal(replayFailed([replayResult(quiet, golden, rules, extra, rules)], coverage, false), true);
});

test('Node-only calls remain omitted or unsupported, never passes', () => {
  const { skipped } = selectGoldens(index, ['first', 'second', 'maint', 'unattributed'], all);
  assert.deepEqual(
    skipped.map((row) => row.path),
    [migration],
  );
  const reply = { status: 'unsupported', reason: 'no direct entry' };
  const rules = new Set(['unattributed']);
  const result = replayResult(quiet, { checker: 'perf', entry: 'inspectTraces' }, rules, reply, rules);
  const scan = { checker: 'rel', entry: 'verifyFix.scanProject', config: { migrations: true } };
  const coverage = fixtureCoverage([result], skipped, () => scan);
  assert.deepEqual(coverage.nodeOnly, { traces: 1, migrations: 1 });
  assert.equal(coverage.totals.pass, 0);
  assert.equal(coverage.unsupported[0].reason, reply.reason);
  assert.equal(coverage.omitted[0].path, migration);
  assert.equal(replayFailed([result], coverage, true), false);
});

test('only the recorded callback rejection can exclude an analyzeSources replay', () => {
  const rules = new Set(['unattributed']);
  const original = { checker: 'perf', entry: 'analyzeSources', config: {} };
  const sidecar = { config: { customAnalyzers: ['performance', 'reliability'] } };
  const effective = { ...original, ...sidecar };
  const reason = 'the test injects JavaScript analyzer callbacks for performance, reliability';
  const unsupported = (golden, message) => {
    const reply = { status: 'unsupported', reason: message };
    const result = replayResult(quiet, golden, rules, reply, rules);
    return fixtureCoverage([result], [], assert.fail);
  };
  assert.deepEqual(unsupported(effective, reason).nodeOnly, { 'custom analyzer callbacks': 1 });
  assert.equal(unsupported(original, reason).totals.unexpected, 1);
  assert.equal(unsupported(effective, 'the scan reads review comments').totals.unexpected, 1);
  assert.equal(unsupported({ ...effective, entry: 'analyzeFile' }, reason).totals.unexpected, 1);
  const skipped = [{ path: quiet, rules: [], limited: false }];
  assert.equal(fixtureCoverage([], skipped, () => effective).totals.unexpected, 1);
});

test('strict mode catches unregistered source cases and unsupported replays independently', () => {
  const rules = new Set(['first']);
  const golden = { checker: 'rel', entry: 'verifyFix.scanProject', config: { migrations: false } };
  const reply = { status: 'unsupported', reason: 'missing program' };
  const result = replayResult('goldens/rel/source/1.json', golden, rules, reply, rules);
  const skipped = [{ path: result.path, rules: [...rules], limited: false }];
  for (const coverage of [fixtureCoverage([result], [], assert.fail), fixtureCoverage([], skipped, () => golden)]) {
    assert.equal(coverage.totals.unexpected, 1);
    assert.equal(coverage.totals.nodeOnly, 0);
    assert.equal(replayFailed([result], coverage, false), false);
    assert.equal(replayFailed([result], coverage, true), true);
  }
});

test('a missing unselected file is reported without discarding the selected results', () => {
  const selected = [{ path: source, status: 'pass' }];
  const coverage = fixtureCoverage(selected, [{ path: migration, rules: [], limited: false }], () => {
    throw new Error('missing file');
  });
  assert.equal(coverage.totals.pass, 1);
  assert.equal(coverage.totals.unexpected, 1);
  assert.match(coverage.omitted[0].reason, /missing file/);
  assert.equal(replayFailed(selected, coverage, false), false);
  assert.equal(replayFailed(selected, coverage, true), true);
});
