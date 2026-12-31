import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import { PassThrough } from 'node:stream';
import test, { type TestContext } from 'node:test';
import { checkerTimeout, editorResourceEnv, readFindings } from '../../lib/editor/checker-run.js';

function inheritedPipes(context: TestContext, timeout: string) {
  const child = Object.assign(new EventEmitter(), {
    stdout: new PassThrough(),
    stderr: new PassThrough(),
    exitCode: 0,
    signalCode: null,
  });
  context.mock.method(childProcess, 'spawn', () => child);
  syncBuiltinESMExports();
  context.after(() => {
    context.mock.restoreAll();
    syncBuiltinESMExports();
  });
  child.stdout.on('close', () => child.emit('close', 0));
  const controller = new AbortController();
  const result = readFindings(
    {
      cli: 'custom.js',
      defaultCli: 'default.js',
      root: process.cwd(),
      signal: controller.signal,
      env: { LOADWISE_CHECKER_TIMEOUT_MS: timeout },
    },
    ['maint'],
  );
  child.emit('exit', 0);
  return { result, child, controller };
}

test('an editor deadline also covers a checker that exits with inherited pipes open', async (context) => {
  const { result, child } = inheritedPipes(context, ' 10 ');
  await assert.rejects(result, /within 10 ms \(LOADWISE_CHECKER_TIMEOUT_MS\)/);
  assert.ok(child.stdout.destroyed && child.stderr.destroyed);
});

test('an editor cancellation after exit closes inherited pipes without a timeout', async (context) => {
  const { result, child, controller } = inheritedPipes(context, '0');
  controller.abort();
  await assert.rejects(result, { name: 'AbortError' });
  assert.ok(child.stdout.destroyed && child.stderr.destroyed);
});

test('an editor checker may drain its report after exit before close', async (context) => {
  const { result, child } = inheritedPipes(context, 'invalid');
  child.stdout.write('{"findings":[]}');
  child.emit('close', 0);
  assert.deepEqual(await result, { findings: [] });
});

test('editorResourceEnv applies bounded Go defaults without overriding explicit settings', () => {
  const defaults = editorResourceEnv({});
  const threads = Number(defaults.GOMAXPROCS);
  assert.ok(Number.isInteger(threads) && threads >= 1 && threads <= 4);
  assert.equal(defaults.GOGC, '100');
  assert.match(defaults.GOMEMLIMIT ?? '', /^\d+MiB$/);
  const limitMiB = Number((defaults.GOMEMLIMIT ?? '').slice(0, -3));
  assert.ok(limitMiB >= 512 && limitMiB <= 2048);

  const overridden = editorResourceEnv({ GOMAXPROCS: '8', GOGC: '400', GOMEMLIMIT: '4GiB' });
  assert.equal(overridden.GOMAXPROCS, '8');
  assert.equal(overridden.GOGC, '400');
  assert.equal(overridden.GOMEMLIMIT, '4GiB');
});

test('checkerTimeout defaults to 5 minutes for editor scans and honors explicit 0', () => {
  assert.equal(checkerTimeout({}), 300_000);
  assert.equal(checkerTimeout({ LOADWISE_CHECKER_TIMEOUT_MS: '0' }), 0);
  assert.equal(checkerTimeout({ LOADWISE_CHECKER_TIMEOUT_MS: ' 1234 ' }), 1234);
  for (const invalid of ['', ' ', 'invalid', '5m', '-1', '00', '1.5']) {
    assert.equal(checkerTimeout({ LOADWISE_CHECKER_TIMEOUT_MS: invalid }), 300_000);
  }
});

test('editor scans release the slot when cancelled in the queue or during handoff', async (context) => {
  const children: Array<EventEmitter & { stdout: PassThrough; stderr: PassThrough }> = [];
  context.mock.method(childProcess, 'spawn', () => {
    const child = Object.assign(new EventEmitter(), {
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      exitCode: null,
      signalCode: null,
    });
    children.push(child);
    return child;
  });
  syncBuiltinESMExports();
  context.after(() => {
    context.mock.restoreAll();
    syncBuiltinESMExports();
  });

  const runScan = (signal: AbortSignal) =>
    readFindings({ cli: 'custom.js', defaultCli: 'default.js', root: process.cwd(), signal, env: {} }, ['maint']);
  const queued = new AbortController();
  const handoff = new AbortController();
  const removeListener = handoff.signal.removeEventListener.bind(handoff.signal);
  // Cancel after the queue listener detaches but before the waiting scan resumes.
  context.mock.method(handoff.signal, 'removeEventListener', (...args: Parameters<typeof removeListener>) => {
    removeListener(...args);
    queueMicrotask(() => handoff.abort());
  });
  const first = runScan(new AbortController().signal);
  const second = runScan(queued.signal);
  const cancelled = assert.rejects(runScan(handoff.signal), { name: 'AbortError' });
  const last = runScan(new AbortController().signal);

  // Let the slot microtask settle so only the first scan spawns while active.
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(children.length, 1);

  // Aborting the queued second scan prevents it from ever spawning.
  queued.abort();
  await assert.rejects(second, { name: 'AbortError' });
  assert.equal(children.length, 1);

  // The cancelled handoff must leave the slot available for the last scan.
  children[0].stdout.write('{"findings":[]}');
  children[0].emit('close', 0);
  assert.deepEqual(await first, { findings: [] });
  await cancelled;

  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(children.length, 2);
  children[1].stdout.write('{"findings":[]}');
  children[1].emit('close', 0);
  assert.deepEqual(await last, { findings: [] });
});
