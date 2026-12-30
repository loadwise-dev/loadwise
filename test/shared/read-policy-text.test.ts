import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { readPolicyText, readPolicyTextSync } from '../../lib/shared/system/read-policy-text.js';
import { tempProject } from './temp-project.js';

test('policy readers preserve complete text up to the byte limit even when stat is stale', async (context) => {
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
  const signal = new AbortController().signal;
  for (const [source, reported, expected] of cases) {
    fs.writeFileSync(filename, source);
    const descriptor = fs.openSync(filename, 'r');
    try {
      assert.equal(readPolicyTextSync(descriptor, BigInt(reported), limit), expected);
    } finally {
      fs.closeSync(descriptor);
    }
    const file = await fs.promises.open(filename);
    try {
      assert.equal(await readPolicyText(file, reported, limit, signal), expected);
    } finally {
      await file.close();
    }
  }
});

test('policy readers size the buffer to the file and preserve multibyte text across short reads', async (context) => {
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
  const file = await fs.promises.open(filename);
  const readChunk = file.read.bind(file);
  context.mock.method(file, 'read', (bytes: Buffer, offset: number) => {
    assert.equal(bytes.length, size + 1);
    return readChunk(bytes, offset, 1);
  });
  try {
    assert.equal(await readPolicyText(file, BigInt(size), limit, new AbortController().signal), source);
  } finally {
    await file.close();
  }
});

test('the editor reader observes cancellation before accepting the last chunk', async (context) => {
  const filename = path.join(tempProject(context, { 'policy.json': '{}' }), 'policy.json');
  const file = await fs.promises.open(filename);
  const controller = new AbortController();
  const read = file.read.bind(file);
  const calls = context.mock.method(file, 'read', async (bytes: Buffer, offset: number, length: number) => {
    const chunk = await read(bytes, offset, length);
    controller.abort();
    return chunk;
  });
  try {
    await assert.rejects(readPolicyText(file, 2, 2, controller.signal), { name: 'AbortError' });
    assert.equal(calls.mock.callCount(), 1);
  } finally {
    await file.close();
  }
});
