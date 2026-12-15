import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { startLspClient } from './lsp-client.js';

test('an early server exit rejects pending and later requests with the startup error', async (context) => {
  const client = startLspClient(tempDirectory(context), 'server', [
    '-e',
    "console.error('missing server export'); process.exitCode = 3;",
  ]);
  const failure = /code 3.*missing server export/s;
  await Promise.all([
    assert.rejects(client.request('initialize'), failure),
    assert.rejects(client.request('shutdown'), failure),
  ]);
  assert.equal(await client.exited, 3);
  assert.match(client.stderr(), /missing server export/);
  await assert.rejects(client.request('shutdown'), failure);
});

test('a server spawn failure settles its pending request and exit promise', async (context) => {
  const client = startLspClient(path.join(tempDirectory(context), 'missing'));
  await assert.rejects(client.request('initialize'), /ENOENT/);
  await client.exited;
});

test('a request fails immediately when the server is alive but its input is closed', async (context) => {
  const client = startLspClient(tempDirectory(context), 'server', ['-e', 'process.stdin.resume()']);
  client.child.stdin.end();
  await assert.rejects(client.request('initialize'), /input is closed/);
  await client.exited;
});

test('a failed input stream rejects outstanding requests before the server exits', async (context) => {
  const client = startLspClient(tempDirectory(context), 'server', ['-e', 'process.stdin.resume()']);
  try {
    const first = client.request('initialize');
    const second = client.request('shutdown');
    client.child.stdin.emit('error', new Error('broken input'));
    const rejected = Promise.all([assert.rejects(first, /broken input/), assert.rejects(second, /broken input/)]);
    const beforeClose = await Promise.race([
      rejected.then(() => true),
      new Promise((resolve) => setImmediate(resolve, false)),
    ]);
    assert.equal(beforeClose, true);
    await assert.rejects(client.request('shutdown'), /broken input/);
  } finally {
    client.child.kill();
    await client.exited;
  }
});
