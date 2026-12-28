import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import { PassThrough } from 'node:stream';
import test, { type TestContext } from 'node:test';
import { readFindings } from '../../lib/editor/checker-run.js';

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
