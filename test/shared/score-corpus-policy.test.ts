import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { packagePath, packageRoot } from '../../lib/shared/package-root.js';
import { PILLARS } from '../../scripts/scorecard.js';
import { labelKey } from '../../scripts/score-corpus-metrics.js';
import { producer, digest } from '../../scripts/score-corpus-evidence.js';
import { main, parseArgs } from '../../scripts/score-corpus.js';
import { coverageFailures, evidenceFailures, readEvidence, saveEvidence } from '../../scripts/score-corpus-evidence.js';
import type { Provenance } from '../../scripts/score-corpus-evidence.js';
import { readFromDirectory } from '../../scripts/score-corpus-runner.js';
import { checkerFailures, checkerTotals, onBaselineCoverage, scoreUnits } from '../../scripts/score-corpus-metrics.js';
import type { ScanUnit, Label } from '../../scripts/score-corpus-metrics.js';
import { sampleWarnings } from '../../scripts/score-corpus-sample.js';

const item = (line: number, file = 'src/example.ts') => ({ ruleId: 'json-stringify-in-loop', file, line });
const unit: ScanUnit = { repo: 'demo', pillar: 'perf', findings: [item(1), item(2), item(3), item(4, 'restored.ts')] };
const label = (line: number, file?: string): Label => ({
  ...item(line, file),
  pillar: 'perf',
  verdict: 'tp',
  note: 'fixture',
});

test('the first priority sample follows the same ascending digest order as later picks', () => {
  const sample = sampleWarnings([unit], {}, 4);
  const ranks = sample.perf.map((site) => digest(JSON.stringify(site)));
  assert.equal(ranks.length, 4);
  assert.deepEqual(ranks, [...ranks].sort());
});

test('checker gates apply to weighted totals, with no rounding up or empty evidence', () => {
  const stats = (tp: number, fp: number) => ({
    tp,
    fp,
    missed: 1,
    unlabelled: 0,
    contextual: 1,
    findings: tp + fp,
    precision: null,
    recall: null,
  });
  const totals = checkerTotals({ 'perf/a': stats(9, 0), 'perf/b': stats(0, 1), 'rel/a': stats(89999, 10001) }, [
    'perf',
    'rel',
    'sec',
  ]);
  assert.deepEqual(totals.perf, {
    tp: 9,
    fp: 1,
    missed: 2,
    unlabelled: 0,
    contextual: 2,
    findings: 10,
    precision: 0.9,
    recall: 0.8182,
  });
  assert.deepEqual(checkerFailures(totals), ['rel: labelled precision below 90%', 'sec: no labelled TP or FP samples']);
});

test('only a comparable five-checker replay can promote, and a new miss leaves the prior snapshot intact', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-promote-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const scores = path.join(root, 'candidate-scores.json');
  const manifest = { repos: [{ name: 'cal.com', commit: 'pin' }] };
  const keys = Object.keys(PILLARS);
  const scanned = keys.map((key) => 'cal.com.' + key).sort();
  const labels = keys.flatMap((pillar) =>
    [1, 2].map((line) => ({ ...label(line), pillar, ruleId: pillar + '-fixture' })),
  );
  const manifestFile = packagePath('bench/corpus/manifest.json');
  const labelsFile = packagePath('bench/corpus/labels/cal.com.json');
  const reader = fs.readFileSync;
  let concurrentUpdate = false;
  let changedInput: string | undefined;
  context.mock.method(fs, 'readFileSync', (file: fs.PathOrFileDescriptor, opts: Parameters<typeof reader>[1]) => {
    if (file === changedInput && fs.existsSync(scores + '.lock'))
      return JSON.stringify(file === manifestFile ? { ...manifest, changed: true } : labels.slice(1));
    if (file === manifestFile) return JSON.stringify(manifest);
    if (file === labelsFile) return JSON.stringify(labels);
    if (concurrentUpdate && file === scores && fs.existsSync(scores + '.lock'))
      return JSON.stringify({ ...JSON.parse(reader(scores, 'utf8')), updated: true });
    return reader(file, opts);
  });
  const output = context.mock.method(console, 'log', () => {});
  context.mock.method(console, 'error', () => {});
  const labelKeys = labels.map((entry) => labelKey('cal.com', entry));
  const labelDigest = digest(
    labelKeys
      .map((key) => key + ':tp')
      .sort()
      .join('\n'),
  );
  const commit = execFileSync('git', ['rev-parse', 'HEAD'], { cwd: packageRoot, encoding: 'utf8' }).trim();
  const evidence = {
    ...producer(packageRoot, commit, manifest, labelDigest),
    pins: { 'cal.com': 'pin' },
    engines: Object.fromEntries(keys.map((key) => ['cal.com.' + key, key === 'maint' ? 'maint' : 'js'])),
    schedule: 'fixture',
    timings: [{ repo: 'cal.com', pillar: 'combined', ms: 12 }],
    reports: {},
  };
  const save = (skipOne: boolean) => {
    for (const pillar of keys) {
      const findings = labels.filter(
        (entry) => entry.pillar === pillar && !(skipOne && pillar === 'perf' && entry.line === 1),
      );
      fs.writeFileSync(
        path.join(root, 'cal.com.' + pillar + '.json'),
        JSON.stringify({
          [PILLARS[pillar]]: { engine: pillar === 'maint' ? undefined : 'js', scannedFiles: 1, findings },
        }),
      );
    }
    saveEvidence(root, evidence, scanned);
  };
  fs.writeFileSync(
    scores,
    JSON.stringify({
      scanned,
      rules: {},
      labelDigest,
      labels: Object.fromEntries(labelKeys.map((key) => [key, true])),
    }),
  );
  save(false);
  const args = ['--from', root, '--write-scores', '--json'];
  const bootstrap = [...args, '--reviewed-legacy-baseline'];
  manifest.repos[0].name = '../invalid';
  await assert.rejects(main(args, scores), /corpus repository name/);
  manifest.repos[0].name = 'cal.com';
  const legacy = fs.readFileSync(scores, 'utf8');
  assert.throws(() => parseArgs(['--reviewed-legacy-baseline']), /requires --write-scores/);
  assert.equal(await main(['--from', root, '--strict', '--json'], scores), 0);
  assert.equal(await main(args, scores), 1);
  assert.match(
    JSON.parse(output.mock.calls.at(-1)?.arguments[0]).strictFailures.join(' '),
    /--reviewed-legacy-baseline/,
  );
  assert.equal(fs.readFileSync(scores, 'utf8'), legacy);
  assert.equal(await main(bootstrap, scores), 0);
  const saved = fs.readFileSync(scores, 'utf8');
  assert.equal(JSON.parse(saved).rules['perf/perf-fixture'].tp, 2);
  assert.equal(JSON.parse(saved).provenance.manifestDigest, evidence.manifestDigest);
  const different = JSON.stringify({
    ...JSON.parse(saved),
    provenance: { ...evidence, manifestDigest: 'other-pins', engines: {} },
  });
  fs.writeFileSync(scores, different);
  assert.equal(await main(bootstrap, scores), 1);
  const failures = JSON.parse(output.mock.calls.at(-1)?.arguments[0]).strictFailures.join(' ');
  assert.match(failures, /only valid for scores without provenance/);
  assert.match(failures, /manifest changed/);
  assert.match(failures, /engines differ/);
  assert.equal(fs.readFileSync(scores, 'utf8'), different);
  fs.writeFileSync(scores, saved);
  const lock = scores + '.lock';
  fs.writeFileSync(lock, '100\n');
  await assert.rejects(main(args, scores), /Score promotion lock exists/);
  assert.equal(fs.readFileSync(lock, 'utf8'), '100\n');
  assert.equal(fs.readFileSync(scores, 'utf8'), saved);
  fs.unlinkSync(lock);
  concurrentUpdate = true;
  await assert.rejects(main(args, scores), /changed during promotion/);
  concurrentUpdate = false;
  for (changedInput of [manifestFile, labelsFile]) {
    await assert.rejects(main(args, scores), /changed during promotion/);
  }
  changedInput = undefined;
  assert.equal(fs.existsSync(scores + '.lock'), false);
  assert.equal(fs.readFileSync(scores, 'utf8'), saved);
  const stale = JSON.stringify({ ...JSON.parse(saved), labelDigest: 'older-verdicts' });
  fs.writeFileSync(scores, stale);
  assert.equal(await main(args, scores), 1);
  assert.match(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).strictFailures.join(' '), /baseline label digest/);
  assert.equal(fs.readFileSync(scores, 'utf8'), stale);
  fs.writeFileSync(scores, saved);
  // A narrower rerun may leave old files in the report directory.
  const staleFailure = path.join(root, 'cal.com.rel.failed.json');
  fs.writeFileSync(staleFailure, JSON.stringify({ _corpusIncompleteReason: 'interrupted checker' }));
  saveEvidence(root, { ...evidence, reports: {} }, ['cal.com.perf']);
  assert.equal(await main(['--from', root, '--json'], scores), 0);
  assert.deepEqual(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).scanned, ['cal.com.perf']);
  saveEvidence(root, { ...evidence, reports: {} }, ['cal.com.perf', 'cal.com.rel']);
  assert.equal(await main(['--from', root, '--json'], scores), 1);
  assert.match(JSON.parse(output.mock.calls.at(-1)?.arguments[0]).skipped.join(' '), /interrupted checker/);
  fs.unlinkSync(staleFailure);
  save(true);
  assert.equal(await main(args, scores), 1);
  const report = JSON.parse(output.mock.calls.at(-1)?.arguments[0]);
  assert.equal(report.checkers.perf.precision, 1);
  assert.equal(report.checkers.perf.recall, 0.5);
  assert.match(report.regressions.join('\n'), /labelled TP disappeared/);
  assert.equal(fs.readFileSync(scores, 'utf8'), saved);
});

test('reviewed parser exclusions cannot hide newly skipped files or newly missing checker units', () => {
  const old = { scanned: ['demo.perf'], partial: { 'demo.perf': ['restored.ts'] }, partialStandalone: [], rules: {} };
  assert.equal(coverageFailures(old, old, 1, false).length, 1);
  assert.deepEqual(coverageFailures(old, old, 1, true), []);
  assert.equal(coverageFailures({ ...old, partial: { 'demo.perf': ['another.ts'] } }, old, 1, true).length, 1);
  assert.equal(coverageFailures(old, old, 2, true).length, 1);
  const labels = { demo: [label(1), label(4, 'restored.ts')] };
  const matched = scoreUnits(onBaselineCoverage([unit], old), labels);
  assert.equal(matched.labelResults.length, 1);
  assert.equal(scoreUnits([unit], labels).labelResults.length, 2);
});

test('baseline comparisons retain standalone coverage independently of parser exclusions', () => {
  const standalone = { ...item(1), ruleId: 'swallowed-error' };
  const restored = { ...item(2), ruleId: 'interval-not-cleared' };
  const current = [{ repo: 'demo', pillar: 'rel', findings: [standalone, restored] }];
  const baseline = { partialStandalone: ['demo.rel'], rules: {} };
  const matched = onBaselineCoverage(current, baseline);
  assert.equal(matched[0].unparsedFiles, undefined);
  assert.deepEqual(Object.keys(scoreUnits(matched, {}).rules), ['rel/swallowed-error']);
  assert.equal(Object.keys(scoreUnits(current, {}).rules).length, 2);
});

test('producer fingerprints the compiled CLI and rule packs across checkout paths and Git line endings', (context) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-runtime-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const inputs = [
    'dist/bin/loadwise.js',
    'dist/scripts/score-corpus.js',
    'dist/lib/rule.js',
    'polyglot/pack/rules.yml',
    'package-lock.json',
    'node_modules/parser/package.json',
  ];
  function build(name: string, files: string[], eol: string) {
    const root = path.join(directory, name);
    fs.mkdirSync(root);
    fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ dependencies: { parser: '^1' } }));
    for (const file of files) {
      fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
      fs.writeFileSync(path.join(root, file), 'one' + eol + 'two' + eol);
    }
    return () => producer(root, 'same-commit', {}, 'labels').runtimeDigest;
  }
  const first = build('first', inputs, '\n')();
  const second = build('second', [...inputs].reverse(), '\r\n');
  assert.ok(first);
  assert.equal(second(), first);
  assert.equal(producer(path.join(directory, 'first'), null, {}, 'labels').runtimeDigest, first);
  assert.equal(producer(path.join(directory, 'first'), undefined, {}, 'labels').runtimeDigest, null);
  fs.writeFileSync(path.join(directory, 'second/dist/lib/rule.js.map'), 'map');
  assert.equal(second(), first);
  for (const file of inputs) {
    const target = path.join(directory, 'second', file);
    fs.writeFileSync(target, 'two\none\n');
    assert.notEqual(second(), first, file);
    fs.writeFileSync(target, 'one\ntwo\n');
  }
  fs.renameSync(path.join(directory, 'second/dist/lib/rule.js'), path.join(directory, 'second/dist/lib/other.js'));
  assert.notEqual(second(), first);
});

test('producer fingerprints the engine binary that scans', (context) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-engine-digest-'));
  const configured = process.env.LOADWISE_ENGINE_BINARY;
  context.after(() => {
    if (configured === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = configured;
    fs.rmSync(directory, { recursive: true, force: true });
  });
  for (const file of ['dist/bin/loadwise.js', 'dist/lib/rule.js']) {
    fs.mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
    fs.writeFileSync(path.join(directory, file), 'compiled');
  }
  process.env.LOADWISE_ENGINE_BINARY = path.join(directory, 'engine-binary');
  const digestWith = (binary: string) => {
    fs.writeFileSync(path.join(directory, 'engine-binary'), binary);
    return producer(directory, 'same-commit', {}, 'labels').runtimeDigest;
  };
  assert.notEqual(digestWith('rebuilt'), digestWith('original'));
});

test('replay verifies input versions, observed pins, timing, engine and the actual saved report bytes', (context) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-evidence-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const filename = path.join(directory, 'demo.perf.json');
  fs.writeFileSync(filename, JSON.stringify({ performance: { engine: 'js', findings: unit.findings } }));
  const producer = {
    commit: 'test-sha',
    node: process.version,
    runtimeDigest: 'runtime',
    manifestDigest: 'manifest',
    labelDigest: 'labels',
  };
  const engines = { 'demo.perf': 'js' };
  const record: Provenance = {
    ...producer,
    engines,
    schedule: 'test schedule',
    timings: [{ repo: 'demo', pillar: 'combined', ms: 10 }],
    pins: { demo: 'pin' },
    reports: {},
  };
  saveEvidence(directory, record, ['demo.perf']);
  const loaded = readEvidence(directory);
  assert.deepEqual(loaded, record);
  const verify = (candidate?: Provenance) =>
    evidenceFailures({
      expected: producer,
      observed: candidate,
      repos: [{ name: 'demo', commit: 'pin' }],
      units: ['demo.perf'],
      engines,
      replay: true,
    });
  assert.deepEqual(verify(loaded), []);
  assert.ok(verify().length);
  for (const change of [
    { pins: {} },
    { manifestDigest: 'different' },
    { runtimeDigest: 'stale' },
    { runtimeDigest: null },
    { labelDigest: 'changed' },
    { commit: null },
    { node: 'older' },
    { engines: {} },
    { reports: {} },
    { timings: [] },
  ]) {
    assert.ok(verify({ ...record, ...change }).length);
  }
  assert.equal(readFromDirectory(directory, 'demo', 'perf', record.reports['demo.perf'])?.engine, 'js');
  fs.appendFileSync(filename, ' ');
  assert.match(
    readFromDirectory(directory, 'demo', 'perf', record.reports['demo.perf'])?.incompleteReason ?? '',
    /differs/,
  );
  fs.copyFileSync(filename, path.join(directory, 'demo.perf.failed.json'));
  assert.match(
    readFromDirectory(directory, 'demo', 'perf', record.reports['demo.perf'])?.incompleteReason ?? '',
    /differs/,
  );
  assert.match(readFromDirectory(directory, 'demo', 'perf')?.incompleteReason ?? '', /invalid/);
});

test('strict checks reject missing checkouts, legacy and empty replay without writing snapshots', async (context) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-strict-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const output = context.mock.method(console, 'log', () => {});
  context.mock.method(console, 'error', () => {});
  const scores = path.join(directory, 'scores.json');
  const original = '{"rules":{},"scanned":[]}';
  fs.writeFileSync(scores, original);
  assert.throws(() => parseArgs(['--write-scores']), /--save-reports/);
  assert.equal(await main(['--strict', '--json', '--repos', 'cal.com', '--corpus', directory]), 1);
  assert.equal(await main(['--strict', '--json', '--from', directory, '--allow-partial']), 1);
  assert.equal(await main(['--write-scores', '--json', '--from', directory, '--allow-partial'], scores), 1);
  const report = JSON.parse(output.mock.calls.at(-1)?.arguments[0]);
  assert.ok(report.strictFailures.includes('All pinned checker runs are required.'));
  assert.equal(report.partialCheckerTotals, true);
  assert.ok(!report.strictFailures.join(' ').includes('no labelled TP or FP samples'));
  assert.deepEqual(report.deltas, []);
  assert.equal(fs.readFileSync(scores, 'utf8'), original);
});

test('sampling keeps distinct unreviewed rules and checkers on a reviewed line', () => {
  const other = { ...item(1), ruleId: 'reduce-copy-accumulator' };
  const sample = sampleWarnings(
    [
      { ...unit, findings: [item(1), other, other] },
      { ...unit, pillar: 'rel', findings: [{ ...item(1), ruleId: 'swallowed-error' }] },
    ],
    { demo: [label(1)] },
    10,
  );
  assert.deepEqual(
    sample.perf.map(({ ruleId }) => ruleId),
    ['reduce-copy-accumulator'],
  );
  assert.deepEqual(
    sample.rel.map(({ ruleId }) => ruleId),
    ['swallowed-error'],
  );
});

test('sampling is deterministic, spans repositories and leaves verdicts and usefulness for independent review', () => {
  const second = { ...unit, repo: 'other', findings: [item(1), item(1), { ...item(2), contextualReason: 'control' }] };
  const labels = { demo: [label(1)] };
  const sample = sampleWarnings([unit, second], labels, 20);
  assert.deepEqual(sample, sampleWarnings([unit, second], labels, 20));
  assert.deepEqual(
    sample.perf.slice(0, 2).map(({ repo }) => repo),
    ['demo', 'other'],
  );
  assert.equal(sample.perf.length, 4);
  assert.ok(
    sample.perf.every(
      ({ repo, line, verdict, useful }) =>
        verdict === null && useful === null && (repo === 'other' ? line === 1 : line !== 1),
    ),
  );
  assert.throws(() => parseArgs(['--sample', '0', '--json']), /positive integer/);
});
