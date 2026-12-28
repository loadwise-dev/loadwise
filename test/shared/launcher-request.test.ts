import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { withLauncherRequest } from '../../lib/shared/system/launcher-request.js';

const optedIn = ['--report-crashes', 'maint'];

test('only a global opt-in or a parsed check flag requests crash handling', async (context) => {
  const original = process.env;
  context.after(() => {
    process.env = original;
  });
  process.env = { ...original, CI: '1', LOADWISE_CRASH_REPORTS: '', LOADWISE_SENTRY_DSN: '' };
  const request = (argv: string[]) =>
    withLauncherRequest(argv, {}, async (variables) => Boolean(variables.LOADWISE_LAUNCHER_REQUEST));
  assert.equal(await request(['check', '--', '--report-crashes']), false);
  assert.equal(await request(['check', '--workspace', '--report-crashes']), false);
  assert.equal(await request(['maint', '--report-crashes']), false);
  assert.equal(await request(['check', '.', '--report-crashes']), true);
  assert.equal(await request(optedIn), true);
});

test('a missing temporary directory still starts the engine exactly once', async (context) => {
  context.mock.method(fs, 'mkdtempSync', () => {
    throw new Error('no temp folder');
  });
  const run = context.mock.fn(async (variables: NodeJS.ProcessEnv) => {
    assert.equal(variables.LOADWISE_LAUNCHER_REQUEST, undefined);
    return 2;
  });
  assert.equal(await withLauncherRequest(optedIn, {}, run), 2);
  assert.equal(run.mock.callCount(), 1);
});

test('a truncated launcher request preserves the scan exit code', async () => {
  const status = await withLauncherRequest(optedIn, {}, async (variables) => {
    assert.ok(variables.LOADWISE_LAUNCHER_REQUEST);
    fs.writeFileSync(variables.LOADWISE_LAUNCHER_REQUEST, '{');
    return 1;
  });
  assert.equal(status, 1);
});

test('a cleanup failure cannot replace the engine error', async (context) => {
  const remove = fs.rmSync;
  context.mock.method(fs, 'rmSync', (directory: string, options: fs.RmOptions) => {
    remove(directory, options);
    throw new Error('cleanup failed');
  });
  await assert.rejects(
    withLauncherRequest(optedIn, {}, async () => {
      throw new Error('engine failed');
    }),
    /engine failed/,
  );
});
