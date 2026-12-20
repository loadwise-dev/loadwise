import assert from 'node:assert/strict';
import childProcess, { type SpawnSyncOptions } from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import { test, type TestContext } from 'node:test';
import { resetEngineSession, startEngineRun } from '../../lib/performance/engine/engine-session.js';
import { overlapWithEngine, runOverlappedWork } from '../../lib/performance/engine/engine-overlap.js';
import { noteOnce, resetCoverageNotes } from '../../lib/shared/reporting/coverage-notes.js';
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

function captureOutput(context: TestContext): string[] {
  const written: string[] = [];
  for (const stream of [process.stdout, process.stderr]) {
    const name = stream === process.stdout ? 'stdout' : 'stderr';
    const write = context.mock.method(stream, 'write', (chunk: string | Uint8Array) => {
      written.push(`${name}:${String(chunk)}`);
      return true;
    });
    context.after(() => write.mock.restore());
  }
  return written;
}

test('overlapped work writes its output, notes and error where its result is taken', (context) => {
  resetCoverageNotes();
  context.after(() => resetCoverageNotes());
  const written = captureOutput(context);
  const work = overlapWithEngine(() => {
    console.log('scanned');
    noteOnce('shared', 'Note: from the work');
    console.error('warned');
    return 42;
  });
  const failing = overlapWithEngine(() => {
    console.error('before failing');
    throw new Error('work failed');
  });
  runOverlappedWork();
  assert.deepEqual(written, []);
  // Had the work run where it is taken, this note would already have claimed the key.
  noteOnce('shared', 'Note: from the scan');
  assert.equal(work.take(), 42);
  assert.throws(() => failing.take(), /work failed/);
  assert.deepEqual(written, [
    'stderr:Note: from the scan\n',
    'stdout:scanned\n',
    'stderr:warned\n',
    'stderr:before failing\n',
  ]);
});

test('work no engine request ran is done where its result is taken', (context) => {
  const written = captureOutput(context);
  let runs = 0;
  const work = overlapWithEngine(() => {
    runs++;
    console.error('ran');
    return 'value';
  });
  assert.equal(runs, 0);
  assert.equal(work.take(), 'value');
  runOverlappedWork();
  assert.equal(runs, 1);
  assert.deepEqual(written, ['stderr:ran\n']);
});
