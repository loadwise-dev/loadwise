import assert from 'node:assert/strict';
import childProcess, { spawn, type ChildProcess } from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import test from 'node:test';
import { killWindowsTree } from '../../lib/shared/check-watch-process.js';
import { childEnvironment } from '../../lib/shared/system/child-environment.js';
import { defaultMaxOutputBytes } from '../../lib/shared/reporting/child-output.js';
import {
  abnormalExitMessage,
  overflowMessage,
  spawnChecker,
  stopChildGracefully,
  trackCheckerChild,
} from '../../lib/shared/reporting/spawn-checker.js';
import { until } from '../editor/lsp-client.js';
import { tempProject } from './temp-project.js';
import { respawnWithLargerHeap } from '../../lib/shared/system/heap-limit.js';

test('a child ended by a signal or an unexpected exit code is explained', () => {
  const killed = abnormalExitMessage(['perf', '-p', '.'], null, 'SIGKILL');
  assert.match(killed ?? '', /performance checker was stopped by SIGKILL/);
  assert.match(killed ?? '', /run out of memory/);
  assert.match(killed ?? '', /--only/);
  assert.match(
    abnormalExitMessage(['sec'], 3221225477, null) ?? '',
    /security checker ended unexpectedly with exit code 3221225477/,
  );
  for (const code of [0, 1, 2]) assert.equal(abnormalExitMessage(['perf'], code, null), undefined);
});

test('Windows tree cleanup returns immediately and reports a failed command without blocking', async (context) => {
  const command = new EventEmitter();
  const started = context.mock.method(childProcess, 'spawn', () => command);
  const synchronous = context.mock.method(childProcess, 'spawnSync', () => ({ status: 0 }));
  syncBuiltinESMExports();
  try {
    const finished = killWindowsTree(123);
    assert.equal(synchronous.mock.callCount(), 0);
    assert.equal(started.mock.callCount(), 1);
    const [, args, options] = started.mock.calls[0].arguments;
    assert.deepEqual(args, ['/pid', '123', '/t', '/f']);
    assert.ok(options && typeof options === 'object' && 'env' in options);
    const { env, ...cleanup } = options;
    assert.deepEqual(cleanup, { stdio: 'ignore', windowsHide: true, timeout: 10_000 });
    assert.ok(env);
    assert.deepEqual(Object.keys(env).sort(), Object.keys(childEnvironment()).sort());
    command.emit('close', 1);
    assert.equal(await finished, false);
  } finally {
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
});

test('the overflow message names the checker, the limit and the remedy', () => {
  const message = overflowMessage(['maint', '.']);
  assert.match(message, /maintainability checker/);
  assert.ok(message.includes(String(defaultMaxOutputBytes)));
  assert.match(message, /No complete report was returned.*verify every part/);
  assert.match(message, /--workspace, --only or --min-impact/);
});

test('the time limit covers the whole check, which says so and prints no report', async (context) => {
  const directory = tempProject(context, { 'package.json': '{}', 'entry.ts': 'export const value = 1;\n' });
  const original = process.env.LOADWISE_CHECKER_TIMEOUT_MS;
  process.env.LOADWISE_CHECKER_TIMEOUT_MS = '1';
  try {
    const run = await spawnChecker(['check', '--json', '--only', 'maint'], directory);
    assert.equal(run.code, 2);
    assert.match(run.stderr, /did not finish within 1 ms/);
    assert.equal(run.stdout, '');
  } finally {
    if (original === undefined) delete process.env.LOADWISE_CHECKER_TIMEOUT_MS;
    else process.env.LOADWISE_CHECKER_TIMEOUT_MS = original;
  }
});

const standInSource = (handleTermination: string) => `
const { spawn } = require('node:child_process');
const grandchild = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });
process.on('SIGTERM', () => { ${handleTermination} });
// The parent signals as soon as it reads the pid, so the handler is in place before the pid is printed.
console.log(grandchild.pid);
setInterval(() => {}, 1000);
`;
const answersTermination = 'grandchild.kill("SIGKILL"); process.exit(0);';
const ignoresTermination = '';
const posixOnly = process.platform === 'win32' && 'Windows stops the whole process tree and has no SIGTERM';

function isAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

async function startStandIn(source: string): Promise<{ child: ChildProcess; grandchildPid: number }> {
  const child = spawn(process.execPath, ['-e', source], { stdio: ['ignore', 'pipe', 'ignore'] });
  const line = await new Promise<string>((resolve) => child.stdout?.once('data', (text) => resolve(String(text))));
  return { child, grandchildPid: Number(line.trim()) };
}

test(
  'cancellation still reaches the detached group when its leader exited before its pipes closed',
  { skip: posixOnly || undefined },
  (context) => {
    const child = Object.assign(new childProcess.ChildProcess(), { pid: 12345, exitCode: 0, signalCode: null });
    const send = context.mock.method(process, 'kill', () => true);
    trackCheckerChild(child, true);
    try {
      stopChildGracefully(child);
      assert.deepEqual(send.mock.calls[0].arguments, [-12345, 'SIGKILL']);
    } finally {
      child.emit('close', 0, null);
    }
  },
);

test(
  'Windows tree termination falls back before an exit handler can return',
  { skip: process.platform !== 'win32' },
  (context) => {
    const child = Object.assign(new childProcess.ChildProcess(), { pid: 12345, exitCode: null, signalCode: null });
    const fallback = context.mock.method(child, 'kill', () => true);
    const tree = context.mock.method(childProcess, 'spawnSync', () => ({ status: 1 }));
    syncBuiltinESMExports();
    const existing = new Set(process.listeners('exit'));
    trackCheckerChild(child, false);
    try {
      const onExit = process.listeners('exit').find((listener) => !existing.has(listener));
      assert.ok(onExit);
      onExit(0);
      assert.equal(tree.mock.callCount(), 1);
      assert.equal(fallback.mock.callCount(), 1);
      assert.deepEqual(fallback.mock.calls[0].arguments, ['SIGKILL']);
    } finally {
      child.emit('close', 0, null);
      tree.mock.restore();
      syncBuiltinESMExports();
    }
  },
);

test(
  'Windows cancellation falls back only while the original child is live',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const child = Object.assign(new childProcess.ChildProcess(), { pid: 12345, exitCode: null, signalCode: null });
    const fallback = context.mock.method(child, 'kill', () => true);
    const command = new EventEmitter();
    context.mock.method(childProcess, 'spawn', () => command);
    context.mock.method(childProcess, 'spawnSync', () => ({ status: 1 }));
    syncBuiltinESMExports();
    try {
      stopChildGracefully(child);
      assert.equal(fallback.mock.callCount(), 0);
      command.emit('close', 1);
      await new Promise<void>((resolve) => setImmediate(resolve));
      assert.equal(fallback.mock.callCount(), 1);
      stopChildGracefully(child);
      Object.assign(child, { exitCode: 0 });
      command.emit('close', 1);
      await new Promise<void>((resolve) => setImmediate(resolve));
      assert.equal(fallback.mock.callCount(), 1);
    } finally {
      context.mock.restoreAll();
      syncBuiltinESMExports();
    }
  },
);

test('stopping a child that runs a child of its own ends both', async () => {
  const { child, grandchildPid } = await startStandIn(standInSource(answersTermination));
  try {
    stopChildGracefully(child);
    await until(() => child.exitCode !== null || child.signalCode !== null, 'the child to exit');
    await until(() => !isAlive(grandchildPid), 'the grandchild to exit');
    assert.equal(isAlive(grandchildPid), false);
  } finally {
    if (isAlive(grandchildPid)) process.kill(grandchildPid, 'SIGKILL');
    child.kill('SIGKILL');
  }
});

test('a child that ignores SIGTERM is killed after the grace period', { skip: posixOnly || undefined }, async () => {
  const { child, grandchildPid } = await startStandIn(standInSource(ignoresTermination));
  try {
    stopChildGracefully(child);
    await until(() => child.signalCode === 'SIGKILL', 'the child to be killed after the grace period');
  } finally {
    if (isAlive(grandchildPid)) process.kill(grandchildPid, 'SIGKILL');
    child.kill('SIGKILL');
  }
});

test('aborting spawnChecker stops the child and settles once with exit code 2', async () => {
  const controller = new AbortController();
  let settlements = 0;
  const running = spawnChecker(['maint', '.'], process.cwd(), controller.signal).then((run) => {
    settlements += 1;
    return run;
  });
  setTimeout(() => controller.abort(), 100);
  const run = await running;
  assert.equal(run.code, 2);
  assert.match(run.stderr, /maintainability checker was stopped because the run was aborted/);
  assert.equal(settlements, 1);
  const alreadyAborted = await spawnChecker(['maint', '.'], process.cwd(), AbortSignal.abort());
  assert.match(alreadyAborted.stderr, /aborted/);
});

test('heap respawns preserve a signal exit status', (context) => {
  const child = new EventEmitter();
  const launch = context.mock.method(childProcess, 'spawn', () => child);
  syncBuiltinESMExports();
  const previous = process.exitCode;
  try {
    respawnWithLargerHeap('checker.js', []);
    child.emit('exit', null, 'SIGTERM');
    assert.equal(process.exitCode, 143);
  } finally {
    process.exitCode = previous;
    launch.mock.restore();
    syncBuiltinESMExports();
  }
});
