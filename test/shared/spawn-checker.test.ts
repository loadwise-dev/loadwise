import assert from 'node:assert/strict';
import childProcess, { spawn, type ChildProcess } from 'node:child_process';
import { EventEmitter } from 'node:events';
import { syncBuiltinESMExports } from 'node:module';
import test from 'node:test';
import { defaultMaxOutputBytes } from '../../lib/shared/reporting/child-output.js';
import {
  abnormalExitMessage,
  checkerTimeoutMilliseconds,
  overflowMessage,
  spawnChecker,
  stopChildGracefully,
  trackCheckerChild,
  timeoutMessage,
} from '../../lib/shared/reporting/spawn-checker.js';
import path from 'node:path';
import { until } from '../editor/lsp-client.js';
import { tempProject } from './temp-project.js';
import {
  allowedHeapMegabytes,
  childHeapFlags,
  recommendedHeapMegabytes,
  respawnWithLargerHeap,
} from '../../lib/shared/system/heap-limit.js';

test('a child ended by a signal or an unexpected exit code is explained', () => {
  const killed = abnormalExitMessage(['perf', '-p', '.'], null, 'SIGKILL');
  assert.match(killed ?? '', /performance checker was stopped by SIGKILL/);
  assert.match(killed ?? '', /run out of memory/);
  assert.match(killed ?? '', /--only/);
  assert.match(killed ?? '', /NODE_OPTIONS=--max-old-space-size=<megabytes>/);
  assert.match(
    abnormalExitMessage(['sec'], 3221225477, null) ?? '',
    /security checker ended unexpectedly with exit code 3221225477/,
  );
  for (const code of [0, 1, 2]) assert.equal(abnormalExitMessage(['perf'], code, null), undefined);
});

test('the overflow message names the checker, the limit and the remedy', () => {
  const message = overflowMessage(['maint', '.']);
  assert.match(message, /maintainability checker/);
  assert.ok(message.includes(String(defaultMaxOutputBytes)));
  assert.match(message, /--workspace, --only or --min-impact/);
});

test('the checker time limit is opt in and must be a positive integer', () => {
  assert.equal(checkerTimeoutMilliseconds({}), undefined);
  for (const invalid of ['', '0', '-5', '1.5', 'abc', '10s']) {
    assert.equal(checkerTimeoutMilliseconds({ LOADWISE_CHECKER_TIMEOUT_MS: invalid }), undefined, invalid);
  }
  assert.equal(checkerTimeoutMilliseconds({ LOADWISE_CHECKER_TIMEOUT_MS: '1500' }), 1500);
  assert.equal(checkerTimeoutMilliseconds({ LOADWISE_CHECKER_TIMEOUT_MS: '99999999999' }), 2 ** 31 - 1);
  assert.match(timeoutMessage(['rel'], 1500), /reliability checker did not finish within 1500 ms/);
});

test('a timeout waits for the checker to close before reporting it stopped', async (context) => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const child = Object.assign(new EventEmitter(), { exitCode: null, signalCode: null, kill: () => true });
  const launch = context.mock.method(childProcess, 'spawn', () => child);
  syncBuiltinESMExports();
  const original = process.env.LOADWISE_CHECKER_TIMEOUT_MS;
  process.env.LOADWISE_CHECKER_TIMEOUT_MS = '1';
  try {
    let settled = false;
    const controller = new AbortController();
    const running = spawnChecker(['maint', '.'], process.cwd(), undefined, undefined, controller.signal).then(
      (result) => {
        settled = true;
        return result;
      },
    );
    context.mock.timers.tick(1);
    controller.abort();
    child.emit('exit', null, 'SIGTERM');
    await Promise.resolve();
    const settledBeforeClose = settled;
    child.emit('close', null, 'SIGTERM');
    const result = await running;
    assert.equal(launch.mock.calls[0].arguments[2]?.stdio?.[0], 'ignore');
    assert.equal(settledBeforeClose, false);
    assert.equal(result.code, 2);
    assert.match(result.stderr, /did not finish within 1 ms/);
  } finally {
    launch.mock.restore();
    syncBuiltinESMExports();
    if (original === undefined) delete process.env.LOADWISE_CHECKER_TIMEOUT_MS;
    else process.env.LOADWISE_CHECKER_TIMEOUT_MS = original;
  }
});

test('a child past the time limit is stopped and reported with exit code 2', async () => {
  const original = process.env.LOADWISE_CHECKER_TIMEOUT_MS;
  process.env.LOADWISE_CHECKER_TIMEOUT_MS = '1';
  try {
    const run = await spawnChecker(['maint', '.'], process.cwd());
    assert.equal(run.code, 2);
    assert.match(run.stderr, /maintainability checker did not finish within 1 ms/);
  } finally {
    if (original === undefined) delete process.env.LOADWISE_CHECKER_TIMEOUT_MS;
    else process.env.LOADWISE_CHECKER_TIMEOUT_MS = original;
  }
});

test('the time limit is armed for a checker child, not for the check wrapper that owns the checkers', async (context) => {
  const directory = tempProject(context, { 'package.json': '{}', 'entry.ts': 'export const value = 1;\n' });
  const original = process.env.LOADWISE_CHECKER_TIMEOUT_MS;
  process.env.LOADWISE_CHECKER_TIMEOUT_MS = '1';
  try {
    const run = await spawnChecker(['check', '--json', '--only', 'maint'], directory);
    // The wrapper survives to print the report; only its own checker child is stopped by the limit.
    assert.doesNotMatch(run.stderr, /The check checker did not finish/i);
    assert.match(run.stdout, /"maintainability": ?null/);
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
    try {
      stopChildGracefully(child);
      assert.equal(tree.mock.callCount(), 1);
      assert.equal(fallback.mock.callCount(), 1);
      assert.deepEqual(fallback.mock.calls[0].arguments, ['SIGKILL']);
    } finally {
      tree.mock.restore();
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
  const running = spawnChecker(['maint', '.'], process.cwd(), undefined, undefined, controller.signal).then((run) => {
    settlements += 1;
    return run;
  });
  setTimeout(() => controller.abort(), 100);
  const run = await running;
  assert.equal(run.code, 2);
  assert.match(run.stderr, /maintainability checker was stopped because the run was aborted/);
  assert.equal(settlements, 1);
  const alreadyAborted = await spawnChecker(['maint', '.'], process.cwd(), undefined, undefined, AbortSignal.abort());
  assert.match(alreadyAborted.stderr, /aborted/);
});

test('a same-cwd listing is sent only after the child ready signal on an existing IPC channel', async (context) => {
  const { EventEmitter } = await import('node:events');
  const sent: unknown[] = [];
  const child = Object.assign(new EventEmitter(), {
    pid: 1,
    exitCode: null,
    signalCode: null,
    connected: true,
    kill: () => true,
    send: (message: unknown) => {
      sent.push(message);
      return true;
    },
    stdout: Object.assign(new EventEmitter(), {
      setEncoding() {
        return this;
      },
    }),
    stderr: Object.assign(new EventEmitter(), {
      setEncoding() {
        return this;
      },
    }),
  });
  const launch = context.mock.method(childProcess, 'spawn', () => child);
  syncBuiltinESMExports();
  const listing = { directory: path.resolve(process.cwd()), stdout: '? untracked.ts\0' };
  try {
    const running = spawnChecker(['maint', '.'], process.cwd(), undefined, undefined, undefined, listing);
    assert.equal(launch.mock.calls[0].arguments[2]?.stdio?.[3], 'ipc');
    assert.equal(launch.mock.calls[0].arguments[2]?.env?.LOADWISE_INTERNAL_WORKING_TREE_HANDOFF, '1');
    child.emit('message', { kind: 'loadwise:working-tree-ready' });
    child.emit('close', 0, null);
    await running;
    assert.deepEqual(sent, [{ kind: 'loadwise:working-tree-listing', ...listing }]);
  } finally {
    launch.mock.restore();
    syncBuiltinESMExports();
  }
});

test('JSON children without a listing still run without an IPC channel', async (context) => {
  const { EventEmitter } = await import('node:events');
  const child = Object.assign(new EventEmitter(), {
    pid: 1,
    exitCode: null,
    signalCode: null,
    kill: () => true,
    stdout: Object.assign(new EventEmitter(), {
      setEncoding() {
        return this;
      },
    }),
    stderr: Object.assign(new EventEmitter(), {
      setEncoding() {
        return this;
      },
    }),
  });
  const launch = context.mock.method(childProcess, 'spawn', () => child);
  syncBuiltinESMExports();
  try {
    const running = spawnChecker(['maint', '--json', '.'], process.cwd());
    assert.equal(launch.mock.calls[0].arguments[2]?.stdio?.[3], 'ignore');
    assert.equal(launch.mock.calls[0].arguments[2]?.env?.LOADWISE_INTERNAL_WORKING_TREE_HANDOFF, undefined);
    child.emit('close', 0, null);
    await running;
  } finally {
    launch.mock.restore();
    syncBuiltinESMExports();
  }
});

test('every child gets the machine-derived heap, a cap rather than a share', () => {
  const [flag] = childHeapFlags('', []);
  assert.match(flag, /^--max-old-space-size=\d+$/);
  assert.equal(flag, `--max-old-space-size=${recommendedHeapMegabytes()}`);
  assert.deepEqual(childHeapFlags('--max-old-space-size=2048', []), []);
  assert.deepEqual(childHeapFlags('', ['--max-old-space-size=3000']), ['--max-old-space-size=3000']);
});

test('paired heap arguments retain their value and CLI precedence in checker children', () => {
  const options = '--trace-warnings --max-old-space-size 2048';
  const args = ['--trace-warnings', '--max_old_space_size', '8192'];
  assert.deepEqual(childHeapFlags(options, args), ['--max-old-space-size=8192']);
  assert.equal(allowedHeapMegabytes(args, options), 8192);
  assert.equal(allowedHeapMegabytes([], options), 2048);
  assert.deepEqual(childHeapFlags('--max-old-space-size="2048"', []), []);
  assert.deepEqual(childHeapFlags('', ['--max-old-space-size=+2048']), ['--max-old-space-size=+2048']);
  assert.deepEqual(childHeapFlags(options, ['--max-old-space-size', '--trace-warnings']), []);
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
