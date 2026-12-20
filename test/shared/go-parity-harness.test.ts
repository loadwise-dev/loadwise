import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import type { TraceSet } from '../../scripts/go-parity-compare.js';
import {
  baselineCommands,
  baselineJsRun,
  goEnvironment,
  parseArguments,
  resolveRepos,
  scanArguments,
  scanEnvironment,
  selectRules,
  snapshotJsRun,
} from '../../scripts/go-parity.js';
import { tempProject } from './temp-project.js';

const hello = {
  rules: ['swallowed-error', 'array-repeated-membership'],
  units: { reliability: ['swallowed-error'] },
  scanKinds: ['markup', 'maint'],
};

test('a snapshot always runs whole selected checkers and cannot reuse a stale JS reference', () => {
  const args = ['--snapshot', 'reference.pin.json', '--checker', 'rel'];
  const replay = parseArguments(args);
  assert.equal(replay.full, true);
  assert.equal(replay.refresh, false);
  assert.equal(parseArguments([...args, '--prepare']).refresh, true);
  assert.throws(() => parseArguments(['--snapshot', 'pin.json']), /--checker/);
  assert.throws(() => parseArguments([...args, '--unit', 'reliability']), /complete checkers/);
  assert.throws(() => parseArguments([...args, '--rule', 'swallowed-error']), /complete checkers/);
  assert.throws(() => parseArguments([...args, '--refresh']), /frozen/);
  assert.throws(() => parseArguments([...args, '--baseline', 'old']), /frozen/);
  assert.throws(() => parseArguments([...args, '--json', 'reference.pin.json']), /separate/);
  assert.throws(() => parseArguments([...args, '--json', 'reference.pin.json.ndjson.gz']), /separate/);
});

test('a snapshot cannot sit in a folder that a scan replaces', (context) => {
  const output = tempProject(context, { 'repo/input.ts': 'export {};' });
  const repo = path.join(output, 'repo');
  const args = ['--out', output, '--repo', repo, '--checker', 'rel', '--snapshot'];
  for (const engine of ['js', 'go']) {
    const reference = path.join(repo, 'rel', engine, 'archive', 'pin.json');
    const flags = engine === 'js' ? ['--prepare'] : [];
    assert.throws(() => resolveRepos(parseArguments([...flags, ...args, reference])), /outside/);
  }
  const sibling = path.join(repo, 'rel', 'go-results', 'pin.json');
  assert.equal(resolveRepos(parseArguments([...args, sibling]))[0].name, 'repo');
});

test('a replay restores the JS report, job plans and diagnostics for exactly the checked-out revision', () => {
  const finding = { ruleId: 'swallowed-error', line: 7 };
  const trace: TraceSet = new Map([[3, { outcome: { findings: [finding] }, plans: [[0, ['throw']]] }]]);
  const run = {
    repo: 'example',
    checker: 'rel',
    commit: 'a'.repeat(40),
    report: { engine: 'js', findings: [finding] },
    exitCode: 1,
    stderr: 'missing dependency\n',
    trace,
  };
  const actual = snapshotJsRun([run], run.repo, run.commit, run.checker);
  assert.deepEqual(actual, { ...run, stdout: JSON.stringify(run.report) });
  assert.throws(() => snapshotJsRun([run], 'example', 'b'.repeat(40), 'rel'), /expects example/);
  assert.throws(() => snapshotJsRun([run], 'example', run.commit, 'perf'), /no JS run/);
  assert.throws(() => snapshotJsRun([run], 'other', run.commit, 'rel'), /no JS run/);
});

test('checker lists scope prepared references and comparison rules identically', () => {
  const flags = ['--checker', 'rel', '--checker', 'a11y', '--checker', 'rel'];
  assert.deepEqual(baselineCommands(parseArguments(['--prepare', ...flags])), ['rel', 'a11y']);
  assert.deepEqual(selectRules(parseArguments(flags), hello), ['swallowed-error', 'a11y-competing-autofocus']);
  assert.throws(() => parseArguments(['--checker', 'unknown']), /Unknown checker/);
  assert.throws(() => parseArguments(['--checker', '--full']), /needs a value/);
});

test('non-program handlers participate in parity only when advertised', () => {
  const maint = parseArguments(['--checker', 'maint']);
  assert.ok(selectRules(maint, hello).includes('duplicate-implementation'));
  assert.throws(() => selectRules(maint, { ...hello, scanKinds: [] }), /No ported rules/);
  const markup = parseArguments(['--checker', 'perf', '--rule', 'svelte-index-as-key']);
  assert.deepEqual(selectRules(markup, hello), ['svelte-index-as-key']);
  assert.throws(() => selectRules(markup, { ...hello, scanKinds: [] }), /has not ported/);
  assert.throws(
    () => selectRules(parseArguments(['--checker', 'maint', '--unit', 'reliability']), hello),
    /No ported rules/,
  );
});

test('whole-run comparisons avoid filtering only the Go side', () => {
  const flags = ['--unit', 'reliability', '--rule', 'swallowed-error'];
  assert.deepEqual(goEnvironment(parseArguments(flags), 'rel'), {
    LOADWISE_ENGINE_UNITS: 'reliability',
    LOADWISE_ENGINE_RULES: 'swallowed-error',
  });
  assert.deepEqual(goEnvironment(parseArguments(['--full', ...flags]), 'rel'), {});
});

test('ambient engine selection and filters cannot contaminate JavaScript or Go runs', () => {
  const parent = {
    LOADWISE_ENGINE: 'go',
    LOADWISE_ENGINE_BINARY: 'chosen-binary',
    LOADWISE_ENGINE_RULES: 'inherited',
    loadwise_engine_units: 'inherited',
  };
  const env = scanEnvironment('output', { LOADWISE_ENGINE_RULES: 'selected' }, parent);
  assert.equal(env.LOADWISE_ENGINE, undefined);
  assert.equal(env.loadwise_engine_units, undefined);
  assert.equal(env.LOADWISE_ENGINE_RULES, 'selected');
  assert.equal(env.LOADWISE_ENGINE_BINARY, 'chosen-binary');
  assert.equal(parent.LOADWISE_ENGINE, 'go');
  for (const engine of ['js', 'go'] as const) {
    assert.deepEqual(scanArguments('maint', 'project', engine).slice(1), [
      'maint',
      'project',
      '--json',
      '--all-findings',
      '--engine',
      engine,
    ]);
    assert.deepEqual(scanArguments('perf', 'project', engine).slice(1, 4), ['perf', '-p', 'project']);
  }
});

test('shared JavaScript references must match the build, engine and completed process', (context) => {
  const reference = {
    'report.json': JSON.stringify({ engine: 'js', findings: [] }),
    'exit.txt': '0',
    'stderr.txt': '',
    'stamp.txt': 'current',
  };
  const folder = tempProject(context, reference);
  assert.equal(baselineJsRun(folder, 'current').exitCode, 0);
  assert.throws(() => baselineJsRun(folder, 'previous'), /Stale JS baseline/);
  assert.throws(() => parseArguments(['--baseline', folder, '--refresh']), /read-only/);
  for (const [name, value, message] of [
    ['exit.txt', '', /invalid exit code/],
    ['report.json', JSON.stringify({ engine: 'go', findings: [] }), /Expected a js report/],
    ['trace/go-123-0000.json', '{}', /Unexpected engine/],
  ] as const) {
    const invalid = tempProject(context, { ...reference, [name]: value });
    assert.throws(() => baselineJsRun(invalid, 'current'), message);
  }
});
