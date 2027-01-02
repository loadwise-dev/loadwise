import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import { PassThrough } from 'node:stream';
import test, { type TestContext } from 'node:test';
import { startEngine } from '../../../lib/shared/system/start-engine.js';

function mockEngine(context: TestContext) {
  const previous = process.env.LOADWISE_ENGINE_BINARY;
  process.env.LOADWISE_ENGINE_BINARY = process.execPath;
  const child = Object.assign(new EventEmitter(), { stdout: new PassThrough(), stderr: new PassThrough() });
  context.mock.method(childProcess, 'spawn', () => child);
  syncBuiltinESMExports();
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previous;
    context.mock.restoreAll();
    syncBuiltinESMExports();
  });
  return child;
}

test('an engine run registers the child for signal cleanup until its output closes', async (context) => {
  const child = mockEngine(context);
  const listeners = process.listenerCount('SIGTERM');
  const result = startEngine(['check', '--runs']);
  const active = process.listenerCount('SIGTERM');
  child.emit('close', 0, null);
  assert.equal((await result).code, 0);
  assert.equal(active, listeners + 1);
  assert.equal(process.listenerCount('SIGTERM'), listeners);
});

test('a failed output pipe rejects a partial engine report even after a successful exit', async (context) => {
  const child = mockEngine(context);
  const result = startEngine(['check', '--runs']);
  child.stdout.write('partial report');
  child.stdout.emit('error', new Error('read failed'));
  child.stderr.emit('error', new Error('second failure'));
  child.emit('close', 0, null);
  await assert.rejects(result, {
    name: 'CliUsageError',
    message: 'Could not read the scan engine output: read failed',
  });
});

test('an engine report over the output limit is refused, and long notes are only cut', async (context) => {
  const limit = 64 * 1024 * 1024;
  const overflowing = mockEngine(context);
  const refused = startEngine(['check', '--runs']);
  overflowing.stdout.write(Buffer.alloc(limit + 1, 'a'));
  overflowing.stdout.once('end', () => overflowing.emit('close', null, 'SIGTERM'));
  overflowing.stdout.end();
  await assert.rejects(refused, { name: 'CliUsageError', message: /printed more than 67108864 bytes/ });

  const noisy = mockEngine(context);
  const kept = startEngine(['check', '--runs']);
  noisy.stdout.write('{}');
  noisy.stderr.write(Buffer.alloc(limit + 1, 'a'));
  noisy.stderr.once('end', () => noisy.emit('close', 0, null));
  noisy.stderr.end();
  const { code, stdout, stderr } = await kept;
  assert.deepEqual([code, stdout], [0, '{}']);
  assert.match(stderr.slice(-60), /truncated at 67108864 bytes/);
});

test('an engine that cannot start at once reports the start failure', async (context) => {
  const previous = process.env.LOADWISE_ENGINE_BINARY;
  process.env.LOADWISE_ENGINE_BINARY = process.execPath;
  context.mock.method(childProcess, 'spawn', () => {
    throw Object.assign(new Error('spawn UNKNOWN'), { code: 'UNKNOWN' });
  });
  syncBuiltinESMExports();
  try {
    await assert.rejects(startEngine(['check', '--runs']), {
      name: 'CliUsageError',
      message:
        'Loadwise could not start its scan engine: spawn UNKNOWN. The file may be missing, damaged or blocked by security software: install loadwise again, or allow the file.',
    });
  } finally {
    if (previous === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previous;
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
});
