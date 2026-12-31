import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { MAX_EVIDENCE_BYTES } from '../../lib/performance/evidence/read-evidence-file.js';
import { cliEntryPath } from '../../lib/shared/package-root.js';
import { tempDirectory } from '../shared/temp-project.js';

function inspect(command: 'plan' | 'traces', file: string) {
  const result = spawnSync(process.execPath, [cliEntryPath, 'perf', command, file, '--json'], {
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.ifError(result.error);
  return result;
}

function expectInputError(command: 'plan' | 'traces', file: string, message: RegExp) {
  const result = inspect(command, file);
  assert.equal(result.status, 2, result.stderr);
  assert.equal(result.stdout, '');
  assert.match(result.stderr, message);
}

test('reads a JSON export, dropping a byte order mark', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.json');
  fs.writeFileSync(file, '\ufeff{"resourceSpans":[]}');
  const result = inspect('traces', file);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(JSON.parse(result.stdout), { scannedSpans: 0, eligibleDbSpans: 0, findings: [] });
});

test('rejects an oversized plan before interpreting its contents', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'plan.json');
  fs.writeFileSync(file, '');
  fs.truncateSync(file, MAX_EVIDENCE_BYTES + 1);
  expectInputError('plan', file, /Plan file is 128\.0 MiB, over the 128\.0 MiB limit\. Export a smaller time window/);
});

test('keeps reporting damaged JSON as invalid JSON', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'plan.json');
  fs.writeFileSync(file, '{"Plan": ');
  expectInputError('plan', file, /Plan file contains invalid JSON\./);
});

test('distinguishes binary OTLP and non-UTF-8 text, including short reads', (context) => {
  const directory = tempDirectory(context, 'loadwise-evidence-');
  const protobuf = /Trace file is not JSON\. Binary OTLP protobuf is not supported/;
  const encoding = /Trace file must be UTF-8 encoded JSON\./;
  for (const [name, content, message] of [
    ['trace.pb', Buffer.from([0x0a, 0x1c, 0x0a, 0x00, 0x12, 0xff, 0xfe, 0x00, 0x80]), protobuf],
    ['short.pb', Buffer.from([0x01, 0xff]), protobuf],
    ['short.json', Buffer.from([0xe9]), encoding],
    ['utf16.json', Buffer.from('\ufeff{"resourceSpans":[]}', 'utf16le'), encoding],
    ['latin1.json', Buffer.from('{"name": "caf\u00e9"}', 'latin1'), encoding],
  ] as const) {
    const file = path.join(directory, name);
    fs.writeFileSync(file, content);
    expectInputError('traces', file, message);
  }
});

test('refuses a path that is not a regular file', (context) => {
  const directory = tempDirectory(context, 'loadwise-evidence-');
  expectInputError('traces', directory, /Trace file is not a regular file|EISDIR|EPERM|EACCES/);
});
