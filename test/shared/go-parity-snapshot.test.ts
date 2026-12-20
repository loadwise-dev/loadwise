import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { gunzipSync, gzipSync } from 'node:zlib';
import { compareRules } from '../../scripts/go-parity-compare.js';
import {
  differingSnapshotJobs,
  readSnapshot,
  writeSnapshot,
  type SnapshotRun,
} from '../../scripts/go-parity-snapshot.js';
import { tempDirectory, type CleanupContext } from './temp-project.js';

const finding = { ruleId: 'example', file: 'a.ts', message: 'مرحبا', line: 7 };
const report = { engine: 'js', findings: [finding], scannedFiles: ['a.ts'], extra: { z: 1, a: 2 } };
const metadata = {
  repo: 'project',
  checker: 'perf',
  commit: 'a'.repeat(40),
  stderr: 'one\r\ntwo\n',
  exitCode: 1,
  report,
};
const run: SnapshotRun = {
  ...metadata,
  trace: new Map([
    [9, { outcome: { findings: [finding] }, plans: [[0, [{ edit: 'abc' }]]] }],
    [2, { outcome: { findings: [] }, plans: [] }],
  ]),
};
const digest = (contents: Buffer | string) => createHash('sha256').update(contents).digest('hex');

test('snapshot job differences include absent empty jobs and are sorted numerically', () => {
  const candidate = new Map(run.trace);
  candidate.delete(2);
  candidate.set(11, { outcome: { findings: [] }, plans: [] });
  assert.deepEqual(differingSnapshotJobs(run.trace, candidate), [2, 11]);
  assert.deepEqual(differingSnapshotJobs(candidate, run.trace), [2, 11]);
});

test('job matching ignores map insertion order but detects changed findings and plans independently', () => {
  const candidate = new Map([...run.trace].reverse());
  assert.deepEqual(differingSnapshotJobs(run.trace, candidate), []);
  candidate.set(9, { outcome: report, plans: [[0, [{ edit: 'changed' }]]] });
  assert.deepEqual(differingSnapshotJobs(run.trace, candidate), [9]);
  candidate.set(2, { outcome: report, plans: [] });
  assert.deepEqual(differingSnapshotJobs(run.trace, candidate), [2, 9]);
});

function fixture(context: CleanupContext, text: string, overrides = {}) {
  const root = tempDirectory(context);
  const bytes = gzipSync(text);
  const file = 'archive.ndjson.gz';
  const pin = path.join(root, 'pin.json');
  fs.writeFileSync(path.join(root, file), bytes);
  fs.writeFileSync(pin, JSON.stringify({ version: 1, file, sha256: digest(bytes), ...overrides }));
  return pin;
}

test('pinned NDJSON preserves reports, job order and per-rule fix plans', (context) => {
  const pin = path.join(tempDirectory(context), 'nested', 'pin.json');
  const runs = [
    run,
    ...['rel', 'maint', 'a11y'].map((checker) => ({
      ...metadata,
      checker,
      commit: 'B'.repeat(64),
      trace: new Map(),
    })),
  ];
  writeSnapshot(pin, runs.values());
  const restored = readSnapshot(pin);
  assert.deepEqual(restored, runs);
  assert.deepEqual([...restored[0].trace.keys()], [9, 2]);
  assert.equal(JSON.stringify(restored[0].report), JSON.stringify(report));
  assert.equal(compareRules(run, restored[0], [finding.ruleId])[0].passed, true);
  const { version, file, sha256 } = JSON.parse(fs.readFileSync(pin, 'utf8'));
  assert.equal(version, 1);
  assert.equal(file, path.basename(file));
  const bytes = fs.readFileSync(path.join(path.dirname(pin), file));
  assert.equal(digest(bytes), sha256);
  const lines = gunzipSync(bytes).toString('utf8').trimEnd().split('\n');
  assert.equal(lines.length, runs.length);
  const { jobs } = JSON.parse(lines[0]);
  assert.equal(jobs[0].sha256, digest(JSON.stringify({ findings: [finding], plans: [[0, [{ edit: 'abc' }]]] })));
});

test('writing never overwrites an existing pin or archive, even if the other is missing', (context) => {
  const root = tempDirectory(context);
  const pin = path.join(root, 'pin.json');
  writeSnapshot(pin, [run]);
  const original = fs.readFileSync(pin);
  const archive = path.join(root, JSON.parse(original.toString()).file);
  const bytes = fs.readFileSync(archive);
  fs.unlinkSync(pin);
  assert.throws(() => writeSnapshot(pin, [run]), /already exists/);
  assert.deepEqual(fs.readFileSync(archive), bytes);
  assert.ok(!fs.existsSync(pin));
  fs.unlinkSync(archive);
  fs.writeFileSync(pin, original);
  assert.throws(() => writeSnapshot(pin, [run]), /already exists/);
  assert.deepEqual(fs.readFileSync(pin), original);
  assert.ok(!fs.existsSync(archive));
});

test('the pin can only select a distinct adjacent regular file', (context) => {
  for (const file of ['.', '..', '', 'pin.json', 'PIN.JSON', '../x', '..\\x', 'C:archive', '/x', 'nested/file'])
    assert.throws(() => readSnapshot(fixture(context, '', { file })), /archive path/);
  assert.throws(() => readSnapshot(fixture(context, '', { version: 2 })), /Invalid snapshot pin/);
  assert.throws(() => readSnapshot(fixture(context, '', { sha256: '0'.repeat(64) })), /archive SHA-256/);
});

test('a valid archive checksum cannot hide altered plans or duplicate job and run keys', (context) => {
  const payload = { findings: [finding], plans: [[0, { edit: 'before' }]] };
  const job = { index: 1, ...payload, sha256: digest(JSON.stringify(payload)) };
  const line = JSON.stringify({ ...metadata, jobs: [job] });
  assert.throws(() => readSnapshot(fixture(context, line.replace('before', 'after'))), /job 1 SHA-256/);
  const repeatedJob = JSON.stringify({ ...metadata, jobs: [job, job] });
  assert.throws(() => readSnapshot(fixture(context, repeatedJob)), /Duplicate snapshot job/);
  assert.throws(() => readSnapshot(fixture(context, line + '\n' + line)), /Duplicate snapshot run/);
  assert.throws(() => readSnapshot(fixture(context, line.replace('perf', 'other'))), /Unsupported/);
  assert.throws(() => readSnapshot(fixture(context, '')), /Empty snapshot/);
  assert.throws(() => readSnapshot(fixture(context, '{}')), /Invalid snapshot jobs/);
});

test('invalid runs never leave partial output', (context) => {
  const root = tempDirectory(context);
  const pin = path.join(root, 'pin.json');
  assert.throws(() => writeSnapshot(pin, []), /Empty snapshot/);
  assert.throws(() => writeSnapshot(pin, [run, run]), /Duplicate snapshot run/);
  assert.throws(() => writeSnapshot(pin, [{ ...run, commit: 'abc' }]), /commit/);
  assert.throws(() => writeSnapshot(pin, [{ ...run, checker: 'other' }]), /Unsupported/);
  const goReport = { ...report, engine: 'go' };
  assert.throws(() => writeSnapshot(pin, [{ ...run, report: goReport }]), /JavaScript/);
  const trace: SnapshotRun['trace'] = new Map([[0, { outcome: { findings: [] }, plans: [[0, {}]] }]]);
  assert.throws(() => writeSnapshot(pin, [{ ...run, trace }]), /Invalid plan/);
  const duplicate: SnapshotRun['trace'] = new Map([
    [
      1,
      {
        outcome: report,
        plans: [
          [0, {}],
          [0, {}],
        ],
      },
    ],
  ]);
  assert.throws(() => writeSnapshot(pin, [{ ...run, trace: duplicate }]), /Duplicate plan/);
  assert.throws(() => writeSnapshot(pin, [{ ...run, exitCode: -1 }]), /exit code/);
  assert.throws(() => writeSnapshot(pin + path.sep, [run]), /pin path/);
  assert.deepEqual(fs.readdirSync(root), []);
});
