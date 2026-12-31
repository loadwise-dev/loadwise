import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { readPolicyTextSync } from '../../lib/shared/system/read-policy-text.js';
import { tempProject } from './temp-project.js';

test('policy readers preserve complete text up to the byte limit even when stat is stale', (context) => {
  const text = 'é猫';
  const limit = Buffer.byteLength(text);
  const cases: [string, number, string | undefined][] = [
    ['', 0, ''],
    ['a', limit, 'a'],
    [text, 0, text],
    [text, 2, text],
    [text, limit, text],
    [text + '!', 0, undefined],
    [text + '!', limit, undefined],
    [text + '!', limit + 1, undefined],
  ];
  const root = tempProject(context, {});
  const filename = path.join(root, 'policy.json');
  for (const [source, reported, expected] of cases) {
    fs.writeFileSync(filename, source);
    const descriptor = fs.openSync(filename, 'r');
    try {
      assert.equal(readPolicyTextSync(descriptor, BigInt(reported), limit), expected);
    } finally {
      fs.closeSync(descriptor);
    }
  }
});

test('policy readers size the buffer to the file and preserve multibyte text across short reads', (context) => {
  const source = 'café';
  const limit = 1024;
  const size = Buffer.byteLength(source);
  const filename = path.join(tempProject(context, { 'policy.json': source }), 'policy.json');
  const descriptor = fs.openSync(filename, 'r');
  const read = fs.readSync;
  const sync = context.mock.method(fs, 'readSync', (fd: number, bytes: Buffer, offset: number) => {
    assert.equal(bytes.length, size + 1);
    return read(fd, bytes, offset, 1, null);
  });
  try {
    assert.equal(readPolicyTextSync(descriptor, BigInt(size), limit), source);
  } finally {
    sync.mock.restore();
    fs.closeSync(descriptor);
  }
});
