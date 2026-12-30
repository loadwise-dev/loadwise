import assert from 'node:assert/strict';
import childProcess, { type SpawnSyncOptions } from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import { PassThrough } from 'node:stream';
import { test } from 'node:test';
import workerThreads, { type MessagePort, type WorkerOptions } from 'node:worker_threads';
import type { SessionAnswer } from '../../lib/shared/system/engine-session-worker.js';
import { resetEngineSession, startEngineRun } from '../../lib/shared/system/engine-session.js';

test('a pending request retains its environment and cannot close a replacement session', (context) => {
  const ports: MessagePort[] = [];
  class FakeWorker extends EventEmitter {
    threadId = -1;
    constructor(_file: string, options: WorkerOptions) {
      super();
      ports.push(options.workerData.port);
    }
    unref() {
      return this;
    }
  }
  const originalWorker = workerThreads.Worker;
  const environment = process.env;
  const scan = context.mock.method(
    childProcess,
    'spawnSync',
    (_command: string, _args: string[], options: SpawnSyncOptions) => ({
      status: 0,
      stdout: options.env?.LOADWISE_TEST_KEEP,
      stderr: '',
    }),
  );
  context.after(() => {
    resetEngineSession();
    for (const port of ports) port.close();
    process.env = environment;
    Object.assign(workerThreads, { Worker: originalWorker });
    scan.mock.restore();
    syncBuiltinESMExports();
  });
  Object.assign(workerThreads, { Worker: FakeWorker });
  syncBuiltinESMExports();
  resetEngineSession();
  process.env = { LOADWISE_TEST_KEEP: 'original' };
  const first = startEngineRun('fixture', '{}');
  process.env.LOADWISE_TEST_KEEP = 'replacement';
  const second = startEngineRun('fixture', '{}');
  assert.equal(ports.length, 2);
  ports[1].postMessage({ id: 0, status: 0, stdout: 'session reply', stderr: '' });
  assert.deepEqual([first.wait().stdout, second.wait().stdout], ['original', 'session reply']);
  resetEngineSession();
  assert.equal(second.wait().stdout, 'session reply');
  assert.equal(scan.mock.callCount(), 1);
});

for (const [pipe, event] of [
  ['stdin', 'error'],
  ['stdin', 'throw'],
  ['stderr', 'error'],
  ['stdout', 'error'],
  ['stdout', 'end'],
  ['stdout', 'close'],
] as const) {
  test(`a session with ${pipe} ${event} releases pending and future requests before process exit`, async (context) => {
    const replies: SessionAnswer[] = [];
    const port = Object.assign(new EventEmitter(), { postMessage: (reply: SessionAnswer) => replies.push(reply) });
    const engine = Object.assign(new EventEmitter(), {
      stdin: new PassThrough(),
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      exitCode: 0,
      signalCode: null,
    });
    const originalData = workerThreads.workerData;
    const spawn = context.mock.method(childProcess, 'spawn', () => engine);
    context.after(() => {
      port.emit('close');
      Object.assign(workerThreads, { workerData: originalData });
      spawn.mock.restore();
      syncBuiltinESMExports();
    });
    const workerData = {
      command: 'fixture',
      args: [],
      maxReplyLength: 1024,
      signal: new Int32Array(new SharedArrayBuffer(12)),
      port,
    };
    Object.assign(workerThreads, { workerData });
    syncBuiltinESMExports();
    const worker = new URL('../../lib/shared/system/engine-session-worker.js', import.meta.url);
    worker.searchParams.set('case', `${pipe}-${event}`);
    await import(worker.href);
    port.emit('message', { id: 0, input: '{}' });
    if (event === 'throw') {
      context.mock.method(engine.stdin, 'write', () => {
        throw new Error('pipe closed');
      });
    }
    port.emit('message', { id: 1, input: '{}' });
    if (event === 'error') engine[pipe].emit(event, new Error('pipe closed'));
    else if (event !== 'throw') engine[pipe].emit(event);
    port.emit('message', { id: 2, input: '{}' });
    assert.deepEqual(
      replies.map((reply) => 'lost' in reply && reply.id),
      [0, 1, 2],
    );
  });
}
