import assert from 'node:assert/strict';
import childProcess, { type SpawnSyncOptions } from 'node:child_process';
import { once } from 'node:events';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import { test, type TestContext } from 'node:test';
import { MessageChannel, Worker } from 'node:worker_threads';
import type { SessionWorkerData } from '../../lib/shared/system/engine-session-worker.js';
import {
  closeEngineSession,
  resetEngineSession,
  scanOnce,
  startEngineRun,
} from '../../lib/shared/system/engine-session.js';
import { errorCode } from '../../lib/shared/system/error-code.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';

const binary =
  process.env.LOADWISE_ENGINE_BINARY ??
  packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');

// A stand-in for `loadwise-engine serve`. Each request is JSON naming what to do: echo its lines, fail with a message,
// stop mid-request, or send its end line in two writes.
const fakeEngine = `
let buffer = Buffer.alloc(0);
process.stdin.on('data', (chunk) => {
  buffer = Buffer.concat([buffer, chunk]);
  for (;;) {
    const newline = buffer.indexOf(10);
    if (newline === -1) return;
    const length = Number(buffer.subarray(0, newline).toString());
    if (buffer.length < newline + 1 + length) return;
    const request = JSON.parse(buffer.subarray(newline + 1, newline + 1 + length).toString());
    buffer = buffer.subarray(newline + 1 + length);
    if (request.cwd) console.log(JSON.stringify(process.cwd()));
    if (request.environment) process.stdout.write(JSON.stringify({
      database: 'DATABASE_URL' in process.env,
      redis: 'REDIS_URL' in process.env,
      kept: process.env.LOADWISE_TEST_KEEP,
    }) + '\\n');
    for (const line of request.lines ?? []) process.stdout.write(line + '\\n');
    if (request.crash) {
      process.stdout.write('{"kind":"outc');
      process.exit(3);
    }
    if (request.split) {
      process.stdout.write('{"kind":"e');
      setTimeout(() => process.stdout.write('nd","status":0}\\n'), 50);
      continue;
    }
    const end = request.fail ? { kind: 'end', status: 1, message: request.fail } : { kind: 'end', status: 0 };
    process.stdout.write(JSON.stringify(end) + '\\n');
  }
});
`;

function useFakeEngine(context: TestContext): string {
  const root = tempProject(context, { 'engine.cjs': fakeEngine });
  resetEngineSession(() => ({ command: process.execPath, args: [path.join(root, 'engine.cjs')] }));
  context.after(() => resetEngineSession());
  return 'fake-engine';
}

/** Records one-shot scans; the session tests fail if a request falls back without being meant to. */
function oneShotScans(context: TestContext) {
  const calls: { binary: string; args: readonly string[]; input: string }[] = [];
  const spawn = context.mock.method(
    childProcess,
    'spawnSync',
    (binary: string, args: readonly string[], options: SpawnSyncOptions) => {
      calls.push({ binary, args, input: String(options.input) });
      return { status: 0, stdout: 'one-shot\n', stderr: '' };
    },
  );
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  return calls;
}

test('sessions and one-shot scans omit connection variables but keep ordinary settings', (context) => {
  const original = process.env;
  const engine = useFakeEngine(context);
  context.after(() => {
    process.env = original;
  });
  process.env = { DATABASE_URL: 'dummy', REDIS_URL: 'dummy', LOADWISE_TEST_KEEP: 'yes' };
  const reply = startEngineRun(engine, JSON.stringify({ environment: true })).wait();
  assert.deepEqual(JSON.parse(reply.stdout), { database: false, redis: false, kept: 'yes' });
  const spawn = context.mock.method(
    childProcess,
    'spawnSync',
    (_command: string, _args: string[], options: SpawnSyncOptions) => {
      assert.deepEqual(options.env, { LOADWISE_TEST_KEEP: 'yes' });
      return { status: 0, stdout: '', stderr: '' };
    },
  );
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  assert.equal(scanOnce(engine, '{}').status, 0);
});

test('a queued request uses the working directory captured before its worker starts', async (context) => {
  const engine = useFakeEngine(context);
  const original = process.cwd();
  const otherDirectory = tempProject(context);
  const pending = startEngineRun(engine, JSON.stringify({ cwd: true }));
  try {
    process.chdir(otherDirectory);
    assert.equal(JSON.parse(pending.wait().stdout), original);
  } finally {
    process.chdir(original);
    await closeEngineSession();
  }
});

test(
  'the worker bounds each reply separately, including fragmented lines and UTF-8',
  { timeout: 10_000 },
  async (context) => {
    const root = tempProject(context, { 'engine.cjs': fakeEngine });
    const { port1, port2 } = new MessageChannel();
    const workerData: SessionWorkerData = {
      command: process.execPath,
      args: [path.join(root, 'engine.cjs')],
      cwd: process.cwd(),
      maxReplyLength: 40,
      port: port2,
      signal: new Int32Array(new SharedArrayBuffer(8)),
    };
    const worker = new Worker(packagePath('dist/lib/shared/system/engine-session-worker.js'), {
      workerData,
      transferList: [port2],
      env: {},
      execArgv: [],
    });
    context.after(() => port1.close());
    const request = async (id: number, line: string) => {
      const answer = once(port1, 'message');
      port1.postMessage({ id, input: JSON.stringify({ lines: [line], split: true }) });
      return (await answer)[0];
    };
    const short = 'é'.repeat(39);
    assert.equal((await request(1, short)).stdout, short + '\n');
    assert.equal((await request(2, short)).stdout, short + '\n');
    assert.match((await request(3, 'é'.repeat(40))).lost, /length limit/);
    const exit = once(worker, 'exit');
    port1.close();
    assert.deepEqual(await exit, [0]);
  },
);

test('an engine that cannot be spawned at all loses the request at once', { timeout: 10_000 }, async (context) => {
  const { port1, port2 } = new MessageChannel();
  const workerData: SessionWorkerData = {
    // A null byte makes spawn throw instead of emitting an error event, on every system.
    command: 'engine\0',
    args: ['serve'],
    cwd: process.cwd(),
    maxReplyLength: 40,
    port: port2,
    signal: new Int32Array(new SharedArrayBuffer(8)),
  };
  const worker = new Worker(packagePath('dist/lib/shared/system/engine-session-worker.js'), {
    workerData,
    transferList: [port2],
    env: {},
    execArgv: [],
  });
  context.after(() => port1.close());
  const answer = once(port1, 'message');
  port1.postMessage({ id: 1, input: '{}' });
  assert.match((await answer)[0].lost, /the engine session did not start/);
  const exit = once(worker, 'exit');
  port1.close();
  assert.deepEqual(await exit, [0]);
});

test('a session answers each request with its own replies, in the order they were sent', (context) => {
  const engine = useFakeEngine(context);
  const scans = oneShotScans(context);
  const first = startEngineRun(engine, JSON.stringify({ lines: ['{"kind":"hello"}', '{"kind":"done"}'] }));
  const large = 'x'.repeat(3 * 1024 * 1024);
  const second = startEngineRun(engine, JSON.stringify({ lines: [`{"kind":"outcome","text":"${large}"}`] }));
  const split = startEngineRun(engine, JSON.stringify({ lines: ['{"kind":"done"}'], split: true }));
  assert.deepEqual(first.wait(), { status: 0, stdout: '{"kind":"hello"}\n{"kind":"done"}\n', stderr: '' });
  assert.equal(second.wait().stdout, `{"kind":"outcome","text":"${large}"}\n`);
  assert.deepEqual(split.wait(), { status: 0, stdout: '{"kind":"done"}\n', stderr: '' });
  assert.deepEqual(startEngineRun(engine, '{}').wait(), { status: 0, stdout: '', stderr: '' });
  assert.equal(scans.length, 0);
});

test('a failed request reports the exit and message of a one-shot scan, and the session goes on', (context) => {
  const engine = useFakeEngine(context);
  const scans = oneShotScans(context);
  assert.deepEqual(startEngineRun(engine, JSON.stringify({ fail: 'the scan request is not valid JSON' })).wait(), {
    status: 1,
    stdout: '',
    stderr: 'loadwise-engine: the scan request is not valid JSON\n',
  });
  assert.deepEqual(startEngineRun(engine, JSON.stringify({ lines: ['{"kind":"done"}'] })).wait(), {
    status: 0,
    stdout: '{"kind":"done"}\n',
    stderr: '',
  });
  assert.equal(scans.length, 0);
});

test('an engine that stops mid-request leaves that request and later ones to one-shot scans', (context) => {
  const engine = useFakeEngine(context);
  const scans = oneShotScans(context);
  const crash = JSON.stringify({ lines: ['{"kind":"hello"}'], crash: true });
  const queued = JSON.stringify({ lines: ['{"kind":"done"}'] });
  const crashed = startEngineRun(engine, crash);
  const behind = startEngineRun(engine, queued);
  assert.deepEqual(crashed.wait(), { status: 0, stdout: 'one-shot\n', stderr: '' });
  assert.deepEqual(behind.wait(), { status: 0, stdout: 'one-shot\n', stderr: '' });
  assert.deepEqual(startEngineRun(engine, '{}').wait(), { status: 0, stdout: 'one-shot\n', stderr: '' });
  assert.deepEqual(
    scans.map(({ binary, args, input }) => [binary, args, input]),
    [
      [engine, ['scan'], crash],
      [engine, ['scan'], queued],
      [engine, ['scan'], '{}'],
    ],
  );
});

test('an engine that cannot start falls back to a one-shot scan', (context) => {
  resetEngineSession(() => ({ command: path.join(import.meta.dirname, 'no-such-engine.exe'), args: [] }));
  context.after(() => resetEngineSession());
  const scans = oneShotScans(context);
  assert.deepEqual(startEngineRun('missing', '{}').wait(), { status: 0, stdout: 'one-shot\n', stderr: '' });
  assert.equal(scans.length, 1);
});

test('LOADWISE_INTERNAL_ENGINE_SESSION=0 gives each request its own scan process', (context) => {
  const engine = useFakeEngine(context);
  const scans = oneShotScans(context);
  const previous = process.env.LOADWISE_INTERNAL_ENGINE_SESSION;
  process.env.LOADWISE_INTERNAL_ENGINE_SESSION = '0';
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_INTERNAL_ENGINE_SESSION;
    else process.env.LOADWISE_INTERNAL_ENGINE_SESSION = previous;
  });
  startEngineRun(engine, '{}').wait();
  startEngineRun(engine, '{}').wait();
  assert.equal(scans.length, 2);
});

test('awaiting closeEngineSession waits for the worker to exit', async (context) => {
  const engine = useFakeEngine(context);
  assert.equal(startEngineRun(engine, '{}').wait().status, 0);
  await closeEngineSession();
  assert.equal(closeEngineSession(), undefined);
});

function isProcessAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
  } catch (error) {
    return errorCode(error) !== 'ESRCH';
  }
  if (process.platform === 'linux') {
    try {
      const stat = fs.readFileSync(`/proc/${pid}/stat`, 'utf8');
      const state = stat.slice(stat.lastIndexOf(') ') + 2).trimStart()[0];
      if (state === 'Z' || state === 'X') return false;
    } catch (error) {
      if (errorCode(error) === 'ENOENT') return false;
    }
  }
  return true;
}

async function waitForProcessExit(pid: number, timeoutMs = 3_000): Promise<boolean> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (!isProcessAlive(pid)) return true;
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  return !isProcessAlive(pid);
}

const hungEngineScript = `
// Ignore EOF and graceful termination, but bound the fixture's lifetime if the test fails.
process.on('SIGTERM', () => {});
setTimeout(() => process.exit(1), 15_000);
let buffer = Buffer.alloc(0);
process.stdin.on('data', (chunk) => {
  buffer = Buffer.concat([buffer, chunk]);
  for (;;) {
    const newline = buffer.indexOf(10);
    if (newline === -1) return;
    const length = Number(buffer.subarray(0, newline).toString());
    if (buffer.length < newline + 1 + length) return;
    buffer = buffer.subarray(newline + 1 + length);
    process.stdout.write(process.pid + '\\n' + JSON.stringify({ kind: 'end', status: 0 }) + '\\n');
  }
});
`;

function startHungEngine(context: TestContext): number {
  const root = tempProject(context, { 'hung-engine.cjs': hungEngineScript });
  resetEngineSession(() => ({ command: process.execPath, args: [path.join(root, 'hung-engine.cjs')] }));
  context.after(() => resetEngineSession());
  const answer = startEngineRun('hung-engine', '{}').wait();
  assert.equal(answer.status, 0);
  const childPid = Number(answer.stdout);
  assert.equal(Number.isInteger(childPid) && childPid > 0, true);
  assert.equal(isProcessAlive(childPid), true);
  return childPid;
}

test(
  'closeEngineSession terminates a hung worker and its engine child that ignores stdin EOF',
  { timeout: 10_000 },
  async (context) => {
    const childPid = startHungEngine(context);
    await closeEngineSession();
    assert.equal(closeEngineSession(), undefined);
    assert.equal(await waitForProcessExit(childPid), true, `expected hung child PID ${childPid} to exit`);
  },
);

test('force-closing an engine session terminates a hung child process', { timeout: 10_000 }, async (context) => {
  const childPid = startHungEngine(context);
  const kill = context.mock.method(process, 'kill');
  await closeEngineSession(true);
  assert.deepEqual(
    kill.mock.calls.map((call) => call.arguments),
    [[childPid, 'SIGKILL']],
  );
  kill.mock.restore();
  assert.equal(closeEngineSession(), undefined);
  assert.equal(await waitForProcessExit(childPid), true, `expected force-closed child PID ${childPid} to exit`);
});

test(
  'the engine session answers like one-shot scans, failures included',
  { skip: !fs.existsSync(binary) && 'Go engine is not built' },
  (context) => {
    resetEngineSession();
    context.after(() => resetEngineSession());
    const requests = [
      JSON.stringify({ version: 4, currentDirectory: process.cwd(), pillars: [], jobs: [], omitInputs: true }),
      '{"version": ',
      JSON.stringify({ version: 99, jobs: [] }),
    ];
    const oneShot = requests.map((input) => {
      const run = childProcess.spawnSync(binary, ['scan'], { input, encoding: 'utf8' });
      return { status: run.status, stdout: run.stdout, stderr: run.stderr };
    });
    const scans = oneShotScans(context);
    const pending = requests.map((input) => startEngineRun(binary, input));
    const answers = pending.map((run) => run.wait());
    assert.equal(scans.length, 0, 'the engine binary predates `serve`; rebuild it');
    const withoutTimings = (stdout: string) => stdout.replaceAll(/"timings":\{[^}]*\}/g, '"timings":{}');
    assert.deepEqual(
      answers.map((answer) => ({ ...answer, stdout: withoutTimings(answer.stdout) })),
      oneShot.map((run) => ({ ...run, stdout: withoutTimings(run.stdout) })),
    );
    assert.equal(answers[1].status, 1);
    assert.match(answers[1].stderr, /^loadwise-engine: the scan request is not valid JSON/);
  },
);
