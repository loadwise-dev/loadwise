import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { MAX_EVIDENCE_BYTES, readEvidenceJson } from '../../lib/performance/evidence/read-evidence-file.js';

test('reads a JSON export, dropping a byte order mark', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.json');
  fs.writeFileSync(file, '﻿{"resourceSpans":[]}');
  assert.deepEqual(readEvidenceJson(file, 'Trace'), { resourceSpans: [] });
});

test('rejects an oversized export from its size alone, before reading it', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.json');
  fs.writeFileSync(file, '');
  fs.truncateSync(file, MAX_EVIDENCE_BYTES + 1);
  assert.throws(
    () => readEvidenceJson(file, 'Trace'),
    /Trace file is 128\.0 MiB, over the 128\.0 MiB limit\. Export a smaller time window/,
  );
});

test('says JSON is required when the export is binary OTLP protobuf', (context) => {
  const file = path.join(tempDirectory(context, 'loadwise-evidence-'), 'trace.pb');
  fs.writeFileSync(file, Buffer.from([0x0a, 0x1c, 0x0a, 0x00, 0x12, 0xff, 0xfe, 0x00, 0x80]));
  assert.throws(
    () => readEvidenceJson(file, 'Trace'),
    /Trace file is not JSON\. Binary OTLP protobuf is not supported/,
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
  assert.throws(() => readEvidenceJson(file, 'Plan'), /Plan file contains invalid JSON\./);
});

test('says the file must be UTF-8 JSON for UTF-16 and Latin-1 text, not binary protobuf', (context) => {
  const directory = tempDirectory(context, 'loadwise-evidence-');
  const utf16 = path.join(directory, 'utf16.json');
  fs.writeFileSync(utf16, Buffer.from('\ufeff{"resourceSpans":[]}', 'utf16le'));
  assert.throws(() => readEvidenceJson(utf16, 'Trace'), /Trace file must be UTF-8 encoded JSON\./);

  const latin1 = path.join(directory, 'latin1.json');
  fs.writeFileSync(latin1, Buffer.from('{"name": "caf\u00e9"}', 'latin1'));
  assert.throws(() => readEvidenceJson(latin1, 'Trace'), /Trace file must be UTF-8 encoded JSON\./);
});

test('refuses a path that is not a regular file', (context) => {
  const directory = tempDirectory(context, 'loadwise-evidence-');
  assert.throws(() => readEvidenceJson(directory, 'Trace'), /Trace file is not a regular file|EISDIR|EPERM|EACCES/);
});
