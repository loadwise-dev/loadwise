import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {
  compareRuns,
  limitsFor,
  overLimits,
  parseGnuTime,
  runToFiles,
  selectRepos,
  splitBsdTime,
} from './compare-engines.mjs';

test('a failed spawn releases both reports and the next run can write them', async (context) => {
  const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'engine-comparison-'));
  context.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
  const outputBase = path.join(cwd, 'report');
  const opened = context.mock.method(fs, 'openSync');
  await assert.rejects(runToFiles(path.join(cwd, 'absent'), [], { cwd, outputBase }), { code: 'ENOENT' });
  const reports = opened.mock.calls.filter(({ arguments: [name] }) => String(name).startsWith(outputBase));
  assert.equal(reports.length, 2);
  for (const { result } of reports) assert.throws(() => fs.fstatSync(result), { code: 'EBADF' });
  const result = await runToFiles(process.execPath, ['-e', 'console.log(123); console.error(456)'], {
    cwd,
    outputBase,
  });
  assert.equal(result.code, 0);
  assert.equal(result.stdout.trim(), '123');
  assert.equal(result.stderr.trim(), '456');
});

const finding = (overrides = {}) => ({ ruleId: 'r', file: 'a.ts', line: 1, column: 2, id: 'x', ...overrides });

function run(engine, { findings = [finding()], skippedFiles = [], code = 1, stderr = 'Note: one\n' } = {}) {
  return { code, stderr, stdout: JSON.stringify({ performance: { engine, findings, skippedFiles } }) };
}

const detailsOf = (go, js = run('js')) => compareRuns(js, go).details.join('\n');

test('reports that differ only by the older engine name are identical', () => {
  assert.deepEqual(compareRuns(run('js'), run('go')), { status: 'identical', details: [] });
});

test('two Go builds are compared too, and a new report that Go did not scan is a difference', () => {
  assert.equal(compareRuns(run('go'), run('go')).status, 'identical');
  assert.match(detailsOf(run('js')), /engine: expected go/);
});

test('findings, fixes, skipped files, notes and exit codes that differ are all listed', () => {
  assert.match(detailsOf(run('go', { findings: [] })), /ONLY BASELINE r\|a\.ts\|1/);
  assert.match(detailsOf(run('go', { findings: [finding(), finding({ line: 9 })] })), /ONLY NEW r\|a\.ts\|9/);
  assert.match(detailsOf(run('go', { findings: [finding({ fix: { safety: 'safe' } })] })), /\.fix: baseline undefined/);
  assert.match(detailsOf(run('go', { skippedFiles: [{ file: 'b.ts', reason: 'parse' }] })), /ONLY NEW .*b\.ts/);
  assert.match(detailsOf(run('go', { stderr: 'Note: two\n' })), /stderr: ONLY BASELINE "Note: one"/);
  assert.match(detailsOf(run('go', { code: 2 })), /exit code: baseline 1 \| new 2/);
});

test('a repeated finding is counted, and a changed order is a difference', () => {
  assert.match(detailsOf(run('go', { findings: [finding(), finding()] })), /ONLY NEW/);
  const two = [finding(), finding({ line: 9 })];
  assert.match(detailsOf(run('go', { findings: two.toReversed() }), run('js', { findings: two })), /ORDER differs/);
});

test('exit code 3 is a handover, never an equal result', () => {
  const go = { code: 3, stdout: '', stderr: 'loadwise-engine: unsupported option\n' };
  assert.deepEqual(compareRuns(run('js'), go), {
    status: 'handover',
    details: ['loadwise-engine: unsupported option'],
  });
});

test('runs without a report fail even when both fail alike', () => {
  const crashed = { code: null, signal: 'SIGKILL', stdout: '', stderr: '' };
  assert.equal(compareRuns(crashed, crashed).status, 'failed');
  const truncated = { code: 1, stdout: '{', stderr: '' };
  assert.equal(compareRuns(run('js'), truncated).status, 'failed');
});

test('peak memory is read from GNU and BSD time', () => {
  assert.equal(parseGnuTime('\tMaximum resident set size (kbytes): 2048\n'), 2);
  const block = '        1.50 real         1.00 user         0.10 sys\n     3145728  maximum resident set size\n';
  assert.deepEqual(splitBsdTime(`Note: one\n${block}`), { stderr: 'Note: one\n', peakMemoryMiB: 3 });
  assert.deepEqual(splitBsdTime('Note: one\n'), { stderr: 'Note: one\n', peakMemoryMiB: undefined });
  const unpadded = '1.50 real 1.00 user 0.10 sys\n3145728 maximum resident set size\n';
  assert.equal(splitBsdTime(unpadded).peakMemoryMiB, 3);
});

test('limits fail on excess and on a missing measurement', () => {
  const limits = limitsFor({ limits: { default: { wallSeconds: 10, peakMemoryMiB: 100 }, repos: {} } }, 'any');
  assert.deepEqual(overLimits({ wallSeconds: 9, peakMemoryMiB: 99 }, limits), []);
  assert.equal(overLimits({ wallSeconds: 11, peakMemoryMiB: 101 }, limits).length, 2);
  assert.deepEqual(overLimits({ wallSeconds: 1 }, limits), ['peak memory was not measured']);
});

test('shards split the selected repositories without overlap', () => {
  const pins = ['a', 'b', 'c'].map((name) => ({ name }));
  assert.deepEqual(selectRepos(pins, ['a', 'b', 'c'], '1/2'), [pins[0], pins[2]]);
  assert.deepEqual(selectRepos(pins, ['a', 'b', 'c'], '2/2'), [pins[1]]);
  assert.throws(() => selectRepos(pins, ['missing']), /not in bench/);
  assert.throws(() => selectRepos(pins, ['a'], '3/2'), /index\/count/);
});
