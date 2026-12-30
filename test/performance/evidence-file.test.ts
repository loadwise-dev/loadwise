import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { MAX_EVIDENCE_BYTES, readEvidenceJson } from '../../lib/performance/evidence/read-evidence-file.js';
import { isExpectedCliError } from '../../lib/shared/system/sentry.js';

function inputError(message: RegExp) {
  return (error: unknown) => error instanceof Error && isExpectedCliError(error) && message.test(error.message);
}

test('reads a JSON export, dropping a byte order mark', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.json');
  fs.writeFileSync(file, '﻿{"resourceSpans":[]}');
  assert.deepEqual(readEvidenceJson(file, 'Trace'), { resourceSpans: [] });
});

test('short reads reuse storage sized to the export', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.json');
  const content = '"caf\u00e9"';
  fs.writeFileSync(file, content);
  const read = fs.readSync;
  const buffers = new Set<Buffer>();
  context.mock.method(fs, 'readSync', (descriptor: number, buffer: Buffer, offset: number) => {
    buffers.add(buffer);
    return read(descriptor, buffer, offset, 1, null);
  });
  assert.equal(readEvidenceJson(file, 'Trace'), 'caf\u00e9');
  assert.equal(buffers.size, 1);
  assert.ok([...buffers][0].length <= Buffer.byteLength(content) + 1);
});

test('reads the actual export if its size changes between stat and read', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'plan.json');
  fs.writeFileSync(file, '{"rows":123}');
  const stat = fs.fstatSync;
  let reportedSize = 0;
  context.mock.method(fs, 'fstatSync', (descriptor: number) => Object.assign(stat(descriptor), { size: reportedSize }));
  assert.deepEqual(readEvidenceJson(file, 'Plan'), { rows: 123 });
  reportedSize = 4096;
  assert.deepEqual(readEvidenceJson(file, 'Plan'), { rows: 123 });
});

test('rejects an oversized export from its size alone, before reading it', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.json');
  fs.writeFileSync(file, '');
  fs.truncateSync(file, MAX_EVIDENCE_BYTES + 1);
  assert.throws(
    () => readEvidenceJson(file, 'Trace'),
    inputError(/Trace file is 128\.0 MiB, over the 128\.0 MiB limit\. Export a smaller time window/),
  );
});

test('says JSON is required when the export is binary OTLP protobuf', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.pb');
  fs.writeFileSync(file, Buffer.from([0x0a, 0x1c, 0x0a, 0x00, 0x12, 0xff, 0xfe, 0x00, 0x80]));
  assert.throws(
    () => readEvidenceJson(file, 'Trace'),
    inputError(/Trace file is not JSON\. Binary OTLP protobuf is not supported/),
  );
});

test('short binary evidence cannot be mistaken for a split UTF-8 sequence', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.pb');
  fs.writeFileSync(file, Buffer.from([0x01, 0xff]));
  assert.throws(() => readEvidenceJson(file, 'Trace'), /Binary OTLP protobuf/);
  fs.writeFileSync(file, Buffer.from([0xe9]));
  assert.throws(() => readEvidenceJson(file, 'Trace'), /UTF-8 encoded JSON/);
});

test('keeps reporting damaged JSON as invalid JSON', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'plan.json');
  fs.writeFileSync(file, '{"Plan": ');
  assert.throws(
    () => readEvidenceJson(file, 'Plan'),
    (error: unknown) => {
      assert.ok(error instanceof Error && error.cause instanceof SyntaxError);
      return inputError(/Plan file contains invalid JSON\./)(error);
    },
  );
});

test('an unexpected failure reading the descriptor remains an execution error', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'plan.json');
  fs.writeFileSync(file, '{}');
  const failure = new Error('Unexpected descriptor read failure');
  context.mock.method(fs, 'readSync', () => {
    throw failure;
  });
  assert.throws(
    () => readEvidenceJson(file, 'Plan'),
    (error) => error === failure && !isExpectedCliError(error),
  );
});

test('says the file must be UTF-8 JSON for UTF-16 and Latin-1 text, not binary protobuf', (context) => {
  const directory = tempDirectory(context, 'loadwise-evidence-');
  const utf16 = path.join(directory, 'utf16.json');
  fs.writeFileSync(utf16, Buffer.from('\ufeff{"resourceSpans":[]}', 'utf16le'));
  assert.throws(() => readEvidenceJson(utf16, 'Trace'), inputError(/Trace file must be UTF-8 encoded JSON\./));

  const latin1 = path.join(directory, 'latin1.json');
  fs.writeFileSync(latin1, Buffer.from('{"name": "caf\u00e9"}', 'latin1'));
  assert.throws(() => readEvidenceJson(latin1, 'Trace'), /Trace file must be UTF-8 encoded JSON\./);
});

test('refuses a path that is not a regular file', (context) => {
  const directory = tempDirectory(context, 'loadwise-evidence-');
  assert.throws(() => readEvidenceJson(directory, 'Trace'), /Trace file is not a regular file|EISDIR|EPERM|EACCES/);
});
