import assert from 'node:assert/strict';
import childProcess, { spawn, spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import { EventEmitter, once } from 'node:events';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import { syncBuiltinESMExports } from 'node:module';
import { PassThrough } from 'node:stream';
import test, { type TestContext } from 'node:test';
import { setTimeout as delay } from 'node:timers/promises';
import { watchCheckInputs } from '../../lib/shared/check-watch-inputs.js';
import { stopWatchWorker, verifyClosedWatchWorker } from '../../lib/shared/check-watch-process.js';
import { refreshListeningEditor, skipEditorRefreshVariable } from '../../lib/shared/agent/notify-editor.js';
import { watchCheck } from '../../lib/shared/check-watch.js';
import { tempDirectory, tempProject } from './temp-project.js';
import { removeEditorSignalFolder } from './editor-signal-cleanup.js';
import { eventDeadlineMilliseconds } from './event-deadline.js';
import { until } from '../editor/lsp-client.js';
import {
  editorProblemPattern,
  editorScanEnd,
  editorScanReady,
  editorScanStart,
  formatEditor,
} from '../../lib/shared/formats/editor.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
// Each watch report is a fresh check that spawns the CLI and its checker processes. Under the weekly stress load one
// check took longer than 20 s on macOS, so a test's deadline grows with the number of reports it waits for.
const scanBudgetMs = 30_000;

/** Skips a report equal to the one before it: Windows can announce one save twice, and each announcement is scanned. */
async function* withoutRepeats(lines: AsyncIterable<string>): AsyncGenerator<string, void> {
  let previous: string | undefined;
  for await (const line of lines) {
    if (line !== previous) yield line;
    previous = line;
  }
}

/** Sets environment variables for one test; undefined unsets one. */
function withEnvironment(context: TestContext, variables: Record<string, string | undefined>): void {
  const set = (name: string, value: string | undefined) => {
    if (value === undefined) delete process.env[name];
    else process.env[name] = value;
  };
  for (const [name, value] of Object.entries(variables)) {
    const before = process.env[name];
    set(name, value);
    context.after(() => set(name, before));
  }
}

test('editor fields ending in a pipe cannot shift the matched file path', () => {
  const root = path.resolve('test');
  const file = 'view | bar.html';
  const ruleId = 'test |';
  for (const message of ['Missing |', 'Missing | |', 'Missing | | field']) {
    const rendered = formatEditor([
      { root, pillar: 'accessibility', report: { findings: [{ file, ruleId, message }] } },
    ]);
    const match = new RegExp(editorProblemPattern).exec(rendered);
    assert.equal(match?.[6], path.join(root, file));
    assert.equal(match?.[4].trimEnd(), ruleId);
    assert.equal(match?.[5].replaceAll('\u2009', ' ').trimEnd(), message);
  }
});

test('editor format preserves separator paths and surfaces filenames the task terminal cannot link', () => {
  const root = path.resolve('test');
  const separatorFile = 'part | second.html';
  const formatControl = '\u202E';
  const controlFile = 'part\tsecond.html';
  const rendered = formatEditor([
    {
      root,
      pillar: 'accessibility',
      report: {
        findings: [separatorFile, controlFile]
          .map((file) => ({
            file,
            line: 2,
            column: 3,
            ruleId: 'img | missing-alt',
            message: 'Description | with a separator' + formatControl,
          }))
          .concat([{ file: '', line: 1, column: 1, ruleId: 'project-rule', message: 'Workspace-wide check.' }]),
      },
    },
  ]).split('\n');
  const finding = new RegExp(editorProblemPattern).exec(rendered[0]);
  assert.equal(finding?.[6], path.join(root, separatorFile));
  assert.equal(finding?.[4], 'img |\u2009missing-alt');
  assert.match(finding?.[5] ?? '', /Description.*with a separator/);
  assert.equal(rendered.join('').includes(formatControl), false);
  assert.match(rendered[1], /cannot link.*part\\tsecond\.html.*img \| missing-alt/i);
  assert.match(rendered[2], /project-rule.*Workspace-wide check/);
  assert.doesNotMatch(rendered[2], new RegExp(editorProblemPattern));
});

test(
  'an editor refresh retries incomplete snapshots and spawn errors without close',
  { timeout: scanBudgetMs },
  async (context) => {
    const root = tempProject(context, {});
    removeEditorSignalFolder(context, root);
    const worker = Object.assign(new EventEmitter(), { stdout: new PassThrough() });
    const failedSpawn = Object.assign(new EventEmitter(), { stdout: new PassThrough() });
    const replacement = Object.assign(new EventEmitter(), { stdout: new PassThrough() });
    const launched = new EventEmitter();
    let launches = 0;
    const launch = context.mock.method(childProcess, 'spawn', () => {
      if (++launches === 1) return worker;
      launched.emit('replacement');
      return launches === 2 ? failedSpawn : replacement;
    });
    const output: string[] = [];
    const write = process.stdout.write;
    context.mock.method(process.stdout, 'write', (chunk: unknown, ...args: unknown[]) => {
      if (typeof chunk !== 'string' || !/^loadwise(?:[ |])/i.test(chunk))
        return Reflect.apply(write, process.stdout, [chunk, ...args]);
      output.push(chunk);
      return true;
    });
    context.mock.method(console, 'error', () => {});
    syncBuiltinESMExports();
    const existing = new Set(process.rawListeners('SIGTERM'));
    try {
      const stopped = watchCheck({ args: [], directory: root, format: 'editor', dependencyFiles: [] });
      const close = process.rawListeners('SIGTERM').find((listener) => !existing.has(listener));
      assert.ok(close);
      try {
        assert.equal(launch.mock.calls[0]?.arguments[2]?.env?.[skipEditorRefreshVariable], '1');
        const startupOutput = output.slice();
        worker.stdout.write('loadwise | warning | 2 | 3 | test-rule | incomplete finding | fixture.html\n');
        worker.emit('close', 2, null);
        await new Promise<void>((resolve) => setImmediate(resolve));
        assert.deepEqual(output, startupOutput);
        const lines = startupOutput.flatMap((snapshot) => snapshot.trimEnd().split('\n'));
        assert.equal(lines.length, 2);
        assert.equal(lines[0], editorScanReady + ' ' + path.join(path.parse(root).root, '.loadwise-watch-ready'));
        assert.equal(lines[1], editorScanEnd);

        const requestedScan = once(launched, 'replacement', { signal: context.signal });
        assert.equal(await refreshListeningEditor(root), true);
        await requestedScan;
        assert.equal(launch.mock.callCount(), 2);
        failedSpawn.emit('error', new Error('spawn failed'));
        const retry = once(launched, 'replacement', { signal: context.signal });
        assert.equal(await refreshListeningEditor(root), true);
        await retry;
        assert.equal(launch.mock.callCount(), 3);
        failedSpawn.emit('close', -1, null);
        const finding = 'loadwise | 1 | 1 | warning | test-rule | refreshed finding | fixture.html';
        replacement.stdout.write(finding + '\n');
        replacement.emit('close', 1, null);
        await new Promise<void>((resolve) => setImmediate(resolve));
        assert.equal(output.at(-1), [editorScanStart, finding, editorScanEnd, ''].join('\n'));
      } finally {
        close.call(process, 'SIGTERM');
        await stopped;
      }
    } finally {
      launch.mock.restore();
      syncBuiltinESMExports();
    }
  },
);

test('a watch reports an engine that cannot start at once and keeps watching', async (context) => {
  const previous = process.env.LOADWISE_ENGINE_BINARY;
  process.env.LOADWISE_ENGINE_BINARY = process.execPath;
  const root = tempProject(context, { 'a.ts': '' });
  context.mock.method(childProcess, 'spawn', () => {
    throw Object.assign(new Error('spawn UNKNOWN'), { code: 'UNKNOWN' });
  });
  const errors = context.mock.method(console, 'error', () => {});
  context.mock.method(console, 'log', () => {});
  syncBuiltinESMExports();
  try {
    const stopped = watchCheck({ args: [], directory: root, format: 'text', dependencyFiles: [] });
    assert.equal(
      errors.mock.calls[0]?.arguments[0],
      'Loadwise could not start its scan engine: spawn UNKNOWN. The file may be missing, damaged or blocked by security software: install loadwise again, or allow the file.',
    );
    process.emit('SIGINT');
    assert.equal(await stopped, 2);
  } finally {
    if (previous === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previous;
    context.mock.restoreAll();
    syncBuiltinESMExports();
  }
});

test('a change is checked by one run of the engine', async (context) => {
  const binDir = tempProject(context, { 'loadwise-engine': '' });
  const root = tempDirectory(context, 'loadwise-watch-');
  const binary = path.join(binDir, 'loadwise-engine');
  withEnvironment(context, {
    LOADWISE_ENGINE_BINARY: binary,
  });
  const engine = Object.assign(new EventEmitter(), { stdout: new PassThrough() });
  const launch = context.mock.method(childProcess, 'spawn', () => engine);
  const watcher = context.mock.method(fs, 'watch', () => Object.assign(new EventEmitter(), { close() {} }));
  syncBuiltinESMExports();
  context.after(() => {
    launch.mock.restore();
    watcher.mock.restore();
    syncBuiltinESMExports();
  });
  const existing = new Set(process.rawListeners('SIGTERM'));
  const stopped = watchCheck({ args: [], directory: root, format: 'text', dependencyFiles: [] });
  const close = process.rawListeners('SIGTERM').find((listener) => !existing.has(listener));
  assert.ok(close);
  await until(() => launch.mock.callCount() === 1, 'the engine check');
  assert.deepEqual(launch.mock.calls[0]?.arguments.slice(0, 2), [binary, ['check']]);
  engine.emit('close', 0, null);
  await new Promise<void>((resolve) => setImmediate(resolve));
  close.call(process, 'SIGTERM');
  assert.equal(await stopped, 0);
});

test('a source checker watch starts the engine without --watch and hands it the watch context', async (context) => {
  const binDir = tempProject(context, { 'loadwise-engine': '' });
  const root = tempDirectory(context, 'loadwise-watch-');
  const binary = path.join(binDir, 'loadwise-engine');
  withEnvironment(context, {
    LOADWISE_ENGINE_BINARY: binary,
  });
  // A started process: a child without a pid never started. No process has this id.
  const engine = Object.assign(new EventEmitter(), {
    pid: 2 ** 30,
    stdin: new PassThrough(),
    stdout: new PassThrough(),
  });
  let environment: NodeJS.ProcessEnv = {};
  const launch = context.mock.method(
    childProcess,
    'spawn',
    (_command: string, _args: string[], { env }: { env: NodeJS.ProcessEnv }) => {
      environment = env;
      return engine;
    },
  );
  const watcher = context.mock.method(fs, 'watch', () => Object.assign(new EventEmitter(), { close() {} }));
  syncBuiltinESMExports();
  context.after(() => {
    launch.mock.restore();
    watcher.mock.restore();
    syncBuiltinESMExports();
  });
  const existing = new Set(process.rawListeners('SIGTERM'));
  const scanner = { command: 'rel', env: { LOADWISE_NO_CACHE: '1', UNLISTED: 'ignored' }, input: () => 'context' };
  const args = ['--watch', '-p', 'tsconfig.json', '--', '--watch'];
  const stopped = watchCheck({ args, directory: root, format: 'text', dependencyFiles: [], scanner });
  const close = process.rawListeners('SIGTERM').find((listener) => !existing.has(listener));
  assert.ok(close);
  await until(() => launch.mock.callCount() === 1, 'the engine scan');
  assert.deepEqual(launch.mock.calls[0]?.arguments.slice(0, 2), [
    binary,
    ['checker', 'rel', '-p', 'tsconfig.json', '--', '--watch'],
  ]);
  assert.equal(environment.LOADWISE_NO_CACHE, '1');
  assert.equal(environment.UNLISTED, undefined);
  assert.equal(String(engine.stdin.read()), 'context');
  engine.emit('close', 0, null);
  await new Promise<void>((resolve) => setImmediate(resolve));
  close.call(process, 'SIGTERM');
  assert.equal(await stopped, 0);
});

test(
  'editor watch refreshes on request and clears its finding after a saved fix',
  { timeout: 4 * scanBudgetMs },
  async (context) => {
    const sourceFile = 'photo gallery.html';
    const cleanups: (() => void)[] = [];
    const root = tempProject({ after: (cleanup) => cleanups.push(cleanup) }, { [sourceFile]: '<img src="photo.png">' });
    removeEditorSignalFolder({ after: (cleanup) => cleanups.push(cleanup) }, root);
    const child = spawn(process.execPath, [cli, 'check', '--watch', '--only', 'a11y', '--format', 'editor'], {
      cwd: root,
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
      stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
      windowsHide: true,
    });
    const exited = once(child, 'exit');
    context.after(async () => {
      if (child.connected) child.disconnect();
      await exited;
      for (const cleanup of cleanups) cleanup();
    });
    assert.ok(child.stdout && child.stderr);
    let errors = '';
    child.stderr.setEncoding('utf8').on('data', (chunk: string) => (errors += chunk));
    const lines = readline.createInterface({ input: child.stdout });
    const stream = lines[Symbol.asyncIterator]();
    async function line() {
      const result = await stream.next();
      assert.equal(result.done, false, errors);
      return result.value;
    }
    assert.equal(await line(), editorScanReady + ' ' + path.join(path.parse(root).root, '.loadwise-watch-ready'));
    assert.equal(await line(), editorScanEnd);
    assert.equal(await line(), editorScanStart);
    const finding = new RegExp(editorProblemPattern).exec(await line());
    assert.ok(finding);
    assert.equal(finding[6], path.join(root, sourceFile));
    assert.equal(finding[1], '1');
    assert.equal(finding[3], 'warning');
    assert.match(finding[4], /alt/);
    assert.equal(await line(), editorScanEnd);
    assert.equal(await refreshListeningEditor(root), true);
    assert.equal(await line(), editorScanStart);
    assert.match(await line(), /img-missing-alt/);
    assert.equal(await line(), editorScanEnd);
    fs.writeFileSync(path.join(root, sourceFile), '<img src="photo.png" alt="Gallery">');
    assert.equal(await line(), editorScanStart);
    assert.equal(await line(), editorScanEnd);
    lines.close();
  },
);

test('watch rejects Git change filters before checking for a Git repository', (context) => {
  const directory = tempDirectory(context, 'loadwise-watch-scope-');
  for (const scope of [['--staged'], ['--changed-since', 'HEAD'], ['--uncommitted']]) {
    const result = spawnSync(process.execPath, [cli, 'check', '--watch', '--only', 'a11y', ...scope], {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
      timeout: 10000,
      windowsHide: true,
    });
    assert.equal(result.status, 2, result.stderr || String(result.error));
    assert.match(result.stderr, /--watch cannot be combined with .*Git change filters/);
  }
});

test(
  'watch reports fresh configured workspace snapshots after a burst and an unlink',
  { timeout: 7 * scanBudgetMs },
  async (context) => {
    const page = 'packages/main/page.html';
    const cleanups: (() => void)[] = [];
    const root = tempProject(
      { after: (cleanup) => cleanups.push(cleanup) },
      {
        'package.json': '{"private":true,"workspaces":["packages/*"]}',
        'loadwise.config.json': '{"checkers":["a11y"]}',
        'packages/main/package.json': '{"name":"main"}',
        'packages/main/tsconfig.json': '{"files":["index.ts"]}',
        'packages/main/index.ts': 'export const main = true;',
        'packages/main/keep.html': '<p>Other page</p>',
        [page]: '<img src="photo.png">',
        'packages/other/package.json': '{"name":"other"}',
        'packages/other/tsconfig.json': '{"files":["index.ts"]}',
        'packages/other/index.ts': 'export const other = true;',
        'packages/other/page.html': '<img src="irrelevant.png">',
      },
    );
    const child = spawn(process.execPath, [cli, 'check', '--watch', '--json', '--workspace', 'main'], {
      cwd: root,
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
      stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
      windowsHide: true,
    });
    const exited = once(child, 'exit');
    context.after(async () => {
      if (child.connected) child.disconnect();
      await exited;
      for (const cleanup of cleanups) cleanup();
    });
    assert.ok(child.stdout && child.stderr);
    let stderr = '';
    child.stderr.setEncoding('utf8').on('data', (text: string) => {
      stderr += text;
    });
    const lines = readline.createInterface({ input: child.stdout });
    const stream = withoutRepeats(lines);
    async function report(expectError = false) {
      const line = await stream.next();
      assert.equal(line.done, false, stderr);
      const snapshot = JSON.parse(line.value);
      if (!expectError) assert.equal(snapshot.watchError, undefined, stderr);
      return snapshot;
    }
    assert.deepEqual(
      (await report()).accessibility.findings.map(({ file }: { file: string }) => file),
      [page],
    );
    const file = path.join(root, page);
    for (let revision = 0; revision < 6; revision++)
      fs.writeFileSync(file, `<img src="photo.png" alt="Revision ${revision}">`);
    assert.deepEqual((await report()).accessibility.findings, []);
    fs.writeFileSync(file, '<img src="photo.png">');
    assert.equal((await report()).accessibility.findings.length, 1);
    fs.unlinkSync(file);
    assert.deepEqual((await report()).accessibility.findings, []);
    fs.writeFileSync(path.join(root, 'loadwise.config.json'), '{"checkers":["maint"]}');
    const changedSelection = await report();
    assert.ok(changedSelection.maintainability, JSON.stringify(changedSelection));
    assert.equal(changedSelection.accessibility, undefined);
    fs.writeFileSync(path.join(root, 'loadwise.config.json'), '{"checkers":');
    assert.match((await report(true)).watchError, /without a JSON report/);
    fs.writeFileSync(path.join(root, 'loadwise.config.json'), '{"checkers":["a11y"]}');
    assert.deepEqual((await report()).accessibility.findings, []);
    child.disconnect();
    await exited;
    lines.close();
  },
);

test(
  'watch refreshes explicit config and baseline files inside ignored directories',
  { timeout: 5 * scanBudgetMs },
  async (context) => {
    const config = 'node_modules/shared/loadwise.config.json';
    const baseline = '.git/loadwise-baseline.json';
    const cleanups: (() => void)[] = [];
    const root = tempProject(
      { after: (cleanup) => cleanups.push(cleanup) },
      {
        [config]: '{"checkers":["a11y"]}',
        [baseline]: '{"version":1,"pillars":{}}',
        'page.html': '<img src="photo.png">',
      },
    );
    const child = spawn(
      process.execPath,
      [cli, 'check', '--watch', '--json', '--config', config, '--baseline', baseline],
      {
        cwd: root,
        env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
        stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
        windowsHide: true,
      },
    );
    const exited = once(child, 'exit');
    context.after(async () => {
      if (child.connected) child.disconnect();
      await exited;
      for (const cleanup of cleanups) cleanup();
    });
    assert.ok(child.stdout && child.stderr);
    let stderr = '';
    child.stderr.setEncoding('utf8').on('data', (text: string) => {
      stderr += text;
    });
    const lines = readline.createInterface({ input: child.stdout });
    const snapshots = withoutRepeats(lines);
    async function report() {
      const line = await snapshots.next();
      assert.equal(line.done, false, stderr);
      return JSON.parse(line.value);
    }

    assert.equal((await report()).accessibility.findings.length, 1);
    fs.writeFileSync(path.join(root, config), '{"checkers":');
    assert.match((await report()).watchError, /without a JSON report/);
    fs.writeFileSync(path.join(root, config), '{"checkers":["a11y"]}');
    assert.equal((await report()).accessibility.findings.length, 1);
    fs.writeFileSync(path.join(root, baseline), '{"version":');
    assert.equal((await report()).accessibility, null);
    fs.writeFileSync(path.join(root, baseline), '{"version":1,"pillars":{}}');
    assert.equal((await report()).accessibility.findings.length, 1);
    child.disconnect();
    await exited;
    lines.close();
  },
);

test(
  'watch ignores its redirected stdout while still reporting source saves',
  // Two scans plus a quiet period that outlasts the first scan.
  { timeout: 4 * scanBudgetMs },
  async (context) => {
    const cleanups: (() => void)[] = [];
    const root = tempProject({ after: (cleanup) => cleanups.push(cleanup) }, { 'page.html': '<img src="photo.png">' });
    const output = path.join(root, 'watch.ndjson');
    const outputFd = fs.openSync(output, 'w');
    const child = spawn(process.execPath, [cli, 'check', '--watch', '--json', '--only', 'a11y'], {
      cwd: root,
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
      stdio: ['ignore', outputFd, 'ignore', 'ipc'],
      windowsHide: true,
    });
    fs.closeSync(outputFd);
    const exited = once(child, 'exit');
    context.after(async () => {
      if (child.connected) child.disconnect();
      await exited;
      for (const cleanup of cleanups) cleanup();
    });
    const lines = () => fs.readFileSync(output, 'utf8').split('\n').slice(0, -1);
    async function waitForReports(count: number) {
      await until(() => lines().length >= count, `watch report ${count}`, scanBudgetMs);
      return lines().map((line) => JSON.parse(line));
    }

    const started = Date.now();
    assert.equal((await waitForReports(1))[0].accessibility.findings.length, 1);
    await delay(Math.max(2000, Date.now() - started + 1000));
    assert.equal(lines().length, 1, 'Writing stdout must not refresh the report');
    fs.writeFileSync(path.join(root, 'page.html'), '<img src="photo.png" alt="A photo">');
    assert.deepEqual((await waitForReports(2))[1].accessibility.findings, []);
  },
);

test('watch notices in-place writes through a directory symlink', { timeout: 2 * scanBudgetMs }, async (context) => {
  const cleanups: (() => void)[] = [];
  const temp = { after: (cleanup: () => void) => cleanups.push(cleanup) };
  const root = tempProject(temp, { 'page.html': '<img src="photo.png">' });
  const external = tempProject(temp, { 'nested/config.json': '{"checkers":["a11y"]}' });
  const config = 'shared/nested/config.json';
  fs.symlinkSync(external, path.join(root, 'shared'), process.platform === 'win32' ? 'junction' : 'dir');
  const child = spawn(process.execPath, [cli, 'check', '--watch', '--json', '--config', config], {
    cwd: root,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
    stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
    windowsHide: true,
  });
  const exited = once(child, 'exit');
  context.after(async () => {
    if (child.connected) child.disconnect();
    await exited;
    for (const cleanup of cleanups) cleanup();
  });
  assert.ok(child.stdout && child.stderr);
  let stderr = '';
  child.stderr.setEncoding('utf8').on('data', (chunk) => {
    stderr += chunk;
  });
  const lines = readline.createInterface({ input: child.stdout });
  const snapshots = lines[Symbol.asyncIterator]();
  const initial = await snapshots.next();
  assert.equal(initial.done, false, stderr);
  assert.equal(JSON.parse(initial.value).accessibility.findings.length, 1);
  fs.writeFileSync(path.join(external, 'nested/config.json'), '{"checkers":');
  const updated = await snapshots.next();
  assert.equal(updated.done, false, stderr);
  assert.match(JSON.parse(updated.value).watchError, /without a JSON report/);
  child.disconnect();
  const [exitCode] = await exited;
  assert.equal(exitCode, 2);
  lines.close();
});

test('both redirected output files are excluded from tree and dependency refreshes', (context) => {
  const root = tempProject(context, { 'out.ndjson': '', 'watch.log': '', 'source.ts': 'export const data = 1;' });
  const stdout = path.join(root, 'out.ndjson');
  const stderr = path.join(root, 'watch.log');
  fs.linkSync(stderr, path.join(root, 'watch-link.log'));
  const output = fs.openSync(stdout, 'r');
  const errors = fs.openSync(stderr, 'r');
  context.after(() => {
    fs.closeSync(output);
    fs.closeSync(errors);
  });
  const fstat = fs.fstatSync;
  context.mock.method(fs, 'fstatSync', (descriptor: number) =>
    fstat(descriptor === 1 ? output : descriptor === 2 ? errors : descriptor, { bigint: true }),
  );

  type Change = (event: string, file: string | null) => void;
  const callbacks: { change?: Change; poll?: (current: fs.Stats, previous: fs.Stats) => void } = {};
  context.mock.method(fs, 'watch', (_root: unknown, options: Change | fs.WatchOptions, listener?: Change) => {
    callbacks.change = typeof options === 'function' ? options : listener;
    return Object.assign(new EventEmitter(), { close() {} });
  });
  context.mock.method(fs, 'watchFile', (_file: string, _options: unknown, listener: typeof callbacks.poll) => {
    callbacks.poll = listener;
  });
  context.mock.method(fs, 'unwatchFile', () => {});
  let refreshes = 0;
  const watched = watchCheckInputs(root, [stderr], () => refreshes++, assert.ifError);
  context.after(() => watched.close());
  assert.ok(callbacks.change && callbacks.poll);
  callbacks.change('change', 'out.ndjson');
  callbacks.change('change', 'watch-link.log');
  const stats = fs.statSync(stderr);
  callbacks.poll(stats, stats);
  assert.equal(refreshes, 0);
  callbacks.change('change', 'source.ts');
  assert.equal(refreshes, 1);
});

test('watch ignores generated output while retaining source folders and explicitly tracked files', (context) => {
  const root = tempProject(context, { 'app/package.json': '{}', 'dist/config.json': '{}', 'src/venv/index.py': '' });
  type Change = (event: string, file: string | null) => void;
  const callbacks: { change?: Change; poll?: (current: fs.Stats, previous: fs.Stats) => void } = {};
  context.mock.method(fs, 'watch', (folder: string, options: Change | fs.WatchOptions, listener?: Change) => {
    if (folder === root) callbacks.change = typeof options === 'function' ? options : listener;
    return Object.assign(new EventEmitter(), { close() {} });
  });
  context.mock.method(fs, 'watchFile', (_file: string, _options: unknown, listener: typeof callbacks.poll) => {
    callbacks.poll = listener;
  });
  context.mock.method(fs, 'unwatchFile', () => {});
  const config = path.join(root, 'dist', 'config.json');
  let changes = 0;
  const inputs = watchCheckInputs(root, [config], () => changes++, assert.ifError);
  context.after(() => inputs.close());
  assert.ok(callbacks.change && callbacks.poll);
  if (process.platform === 'win32') {
    // Opening a workspace can trigger directory metadata notifications without an edit.
    callbacks.change('change', 'app');
    assert.equal(changes, 0);
    callbacks.change('rename', 'app');
    assert.equal(changes, 1);
    changes = 0;
  }
  for (const file of ['.next/trace', 'dist/app.js', 'coverage/index.html', 'app/build/generated.ts'])
    callbacks.change('change', file);
  assert.equal(changes, 0);
  callbacks.change('change', 'src/dist/util.ts');
  callbacks.change('change', 'src/build/output.ts');
  callbacks.change('change', 'src/venv/index.py');
  callbacks.change('change', 'src/index.ts');
  callbacks.change('change', 'loadwise.config.json');
  assert.equal(changes, 5);
  const stats = fs.statSync(config);
  callbacks.poll(stats, stats);
  assert.equal(changes, 6);

  // Creating the marker removes existing source files from the inventory in the next scan.
  const marker = path.join('src', 'venv', 'pyvenv.cfg');
  fs.writeFileSync(path.join(root, marker), '');
  callbacks.change('rename', marker);
  assert.equal(changes, 7);
  callbacks.change('change', 'src/venv/index.py');
  callbacks.change('rename', 'dist/venv/pyvenv.cfg');
  assert.equal(changes, 7);
});

test('watch keeps stop-signal handlers installed until its active worker closes', async (context) => {
  const root = tempProject(context, { 'source.ts': 'export const data = 1;' });
  const worker = Object.assign(new EventEmitter(), { stdout: new PassThrough() });
  const providedSpawn = context.mock.method(childProcess, 'spawn', () => worker);
  syncBuiltinESMExports();
  const previous = new Set(process.rawListeners('SIGTERM'));
  try {
    const stopped = watchCheck({ args: [], directory: root, format: 'json', dependencyFiles: [] });
    const handler = process.rawListeners('SIGTERM').find((listener) => !previous.has(listener));
    try {
      assert.ok(handler);
      handler.call(process, 'SIGTERM');
      assert.ok(process.rawListeners('SIGTERM').includes(handler));
      handler.call(process, 'SIGTERM');
      assert.equal(providedSpawn.mock.callCount(), 1);
    } finally {
      worker.emit('close', null);
      assert.equal(await stopped, 2);
    }
    assert.ok(handler && !process.rawListeners('SIGTERM').includes(handler));
  } finally {
    providedSpawn.mock.restore();
    syncBuiltinESMExports();
  }
});

function mockWatchLaunch(
  context: TestContext,
  worker: () => EventEmitter,
  status: (args: string[]) => number = () => 1,
) {
  const terminate = context.mock.fn(status);
  const launch = context.mock.method(childProcess, 'spawn', (command: string, args: string[]) => {
    if (path.basename(command) !== 'taskkill.exe') return worker();
    const commandProcess = new EventEmitter();
    const exitCode = terminate(args);
    queueMicrotask(() => commandProcess.emit('close', exitCode));
    return commandProcess;
  });
  return { launch, terminate };
}

test(
  'an exited Windows worker needs no tree stop when its exit was expected',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const terminate = context.mock.method(childProcess, 'spawn', () => assert.fail('unexpected tree stop'));
    syncBuiltinESMExports();
    try {
      for (const exitCode of [0, 1, 2, 99]) {
        const worker = Object.assign(new childProcess.ChildProcess(), { pid: -1, exitCode });
        assert.equal(await stopWatchWorker(worker), exitCode !== 99);
      }
      assert.equal(terminate.mock.callCount(), 0);
    } finally {
      terminate.mock.restore();
      syncBuiltinESMExports();
    }
  },
);

test(
  'a Windows worker can exit normally while the stop request is in flight',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const worker = Object.assign(new childProcess.ChildProcess(), { pid: -1 });
    const { launch } = mockWatchLaunch(
      context,
      () => assert.fail('unexpected worker'),
      () => 1,
    );
    syncBuiltinESMExports();
    try {
      for (const code of [0, 1, 2, 99, null]) {
        Object.assign(worker, { exitCode: null });
        const stopped = stopWatchWorker(worker);
        Object.assign(worker, { exitCode: code });
        assert.equal(await stopped, code !== null && code !== 99);
      }
    } finally {
      launch.mock.restore();
      syncBuiltinESMExports();
    }
  },
);

test(
  'a Windows worker whose exit is reported after the stop request ended has stopped',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const { launch } = mockWatchLaunch(
      context,
      () => assert.fail('unexpected worker'),
      () => 128,
    );
    syncBuiltinESMExports();
    try {
      for (const exitCode of [0, 1, 99]) {
        const worker = Object.assign(new childProcess.ChildProcess(), { pid: -1 });
        const stopped = stopWatchWorker(worker);
        await until(
          () => worker.listenerCount('exit') > 0,
          'the stop request to register its exit listener',
          eventDeadlineMilliseconds(),
        );
        Object.assign(worker, { exitCode });
        worker.emit('exit', exitCode, null);
        assert.equal(await stopped, exitCode !== 99);
        assert.equal(worker.listenerCount('exit'), 0);
      }
    } finally {
      launch.mock.restore();
      syncBuiltinESMExports();
    }
  },
);

test('watch closes its inputs when editor registration fails', async (context) => {
  const directory = tempProject(context, {});
  const close = context.mock.fn();
  const watch = context.mock.method(fs, 'watch', () => Object.assign(new EventEmitter(), { close }));
  const registration = context.mock.method(crypto, 'randomUUID', () => {
    throw new Error('registration failed');
  });
  syncBuiltinESMExports();
  try {
    await assert.rejects(
      watchCheck({ args: [], directory, format: 'editor', dependencyFiles: [] }),
      /registration failed/,
    );
    assert.equal(close.mock.callCount(), 1);
  } finally {
    registration.mock.restore();
    watch.mock.restore();
    syncBuiltinESMExports();
  }
});

test(
  'watch reports an unconfirmed Windows tree stop without starting another scan',
  {
    skip: process.platform !== 'win32',
  },
  async (context) => {
    const root = tempProject(context, {});
    const worker = Object.assign(new EventEmitter(), {
      pid: -1,
      exitCode: null,
      signalCode: null,
      stdout: new PassThrough(),
      kill() {
        queueMicrotask(() => worker.emit('close', null));
        return true;
      },
    });
    const { launch, terminate } = mockWatchLaunch(context, () => worker);
    const output = context.mock.method(console, 'log', () => {});
    syncBuiltinESMExports();
    const previous = new Set(process.rawListeners('SIGTERM'));
    try {
      const stopped = watchCheck({ args: [], directory: root, format: 'json', dependencyFiles: [] });
      const handler = process.rawListeners('SIGTERM').find((listener) => !previous.has(listener));
      assert.ok(handler);
      handler.call(process, 'SIGTERM');
      assert.equal(await stopped, 2);
      assert.equal(launch.mock.callCount(), 2); // One worker and taskkill.
      assert.equal(terminate.mock.callCount(), 1);
      assert.match(String(output.mock.calls[0].arguments[0]), /could not confirm.*process tree stopped/);
    } finally {
      launch.mock.restore();
      syncBuiltinESMExports();
    }
  },
);

test(
  'an abnormal Windows worker close stops watch with unconfirmed cleanup',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const root = tempProject(context, {});
    const worker = Object.assign(new EventEmitter(), { pid: -1, stdout: new PassThrough() });
    const { launch, terminate } = mockWatchLaunch(context, () => worker);
    const output = context.mock.method(console, 'log', () => {});
    syncBuiltinESMExports();
    const previous = new Set(process.rawListeners('SIGTERM'));
    try {
      const stopped = watchCheck({ args: [], directory: root, format: 'json', dependencyFiles: [] });
      const handler = process.rawListeners('SIGTERM').find((listener) => !previous.has(listener));
      try {
        worker.emit('close', null, 'SIGKILL');
        assert.equal(await Promise.race([stopped, delay(400, 'watch remains active')]), 2);
        assert.equal(launch.mock.callCount(), 1);
        assert.equal(terminate.mock.callCount(), 0);
        assert.match(String(output.mock.calls[0].arguments[0]), /could not confirm.*process tree stopped/);
      } finally {
        if (handler && process.rawListeners('SIGTERM').includes(handler)) handler.call(process, 'SIGTERM');
        await stopped;
      }
    } finally {
      launch.mock.restore();
      syncBuiltinESMExports();
    }
  },
);

test('watch holds a queued refresh until a closed worker process group is gone', async (context) => {
  const root = tempProject(context, { 'source.ts': 'export const data = 1;' });
  // The pretended platform names the engine file differently from this machine's build.
  withEnvironment(context, { LOADWISE_ENGINE_BINARY: process.execPath });
  const recorded: { changed(event: string, file: string): void } = {
    changed: () => assert.fail('No watch installed'),
  };
  context.mock.method(fs, 'watch', (_root: string, changed: typeof recorded.changed) => {
    recorded.changed = changed;
    return Object.assign(new EventEmitter(), { close() {} });
  });
  const worker = Object.assign(new EventEmitter(), { pid: 4321, stdout: new PassThrough() });
  const replacement = Object.assign(new EventEmitter(), { stdout: new PassThrough() });
  let launches = 0;
  const launch = context.mock.method(childProcess, 'spawn', () => (launches++ ? replacement : worker));
  const output = context.mock.method(console, 'log', () => {});
  const signals: (NodeJS.Signals | number | undefined)[] = [];
  let groupAlive = true;
  context.mock.method(process, 'kill', (pid: number, signal?: NodeJS.Signals | number) => {
    assert.equal(pid, -worker.pid);
    signals.push(signal);
    if (!groupAlive) throw Object.assign(new Error('Fixture group is gone'), { code: 'ESRCH' });
    return true;
  });
  const platform = Object.getOwnPropertyDescriptor(process, 'platform');
  assert.ok(platform);
  Object.defineProperty(process, 'platform', { ...platform, value: 'linux' });
  syncBuiltinESMExports();
  const previous = new Set(process.rawListeners('SIGTERM'));
  try {
    const stopped = watchCheck({ args: [], directory: root, format: 'json', dependencyFiles: [] });
    const handler = process.rawListeners('SIGTERM').find((listener) => !previous.has(listener));
    try {
      recorded.changed('change', 'source.ts');
      worker.emit('close', null, 'SIGKILL');
      await delay(250);
      assert.equal(launches, 1);
      assert.equal(output.mock.callCount(), 0);
      assert.equal(signals[0], 0);
      const workerOptions = launch.mock.calls[0]?.arguments[2];
      assert.equal(workerOptions?.detached, true);
      assert.equal(workerOptions?.env?.LOADWISE_CHECKER_GROUP, '1');
      assert.ok(signals.includes('SIGTERM'));
      groupAlive = false;
      await until(() => launches > 1, 'the queued refresh to relaunch the worker', eventDeadlineMilliseconds());
      assert.equal(launches, 2);
    } finally {
      groupAlive = false;
      if (handler && process.rawListeners('SIGTERM').includes(handler)) handler.call(process, 'SIGTERM');
      if (launches > 1) replacement.emit('close', 0, null);
      await stopped;
    }
  } finally {
    Object.defineProperty(process, 'platform', platform);
    launch.mock.restore();
    syncBuiltinESMExports();
  }
});

/** Waits up to `turns` macrotasks for `predicate`, so a loaded runner cannot outrun the event-loop work under test. */
async function settle(predicate: () => boolean, turns = 500): Promise<void> {
  for (let turn = 0; turn < turns && !predicate(); turn++) await new Promise<void>((resolve) => setImmediate(resolve));
}

/** Enables fake timers once the one-time warning Node prints for them has gone to stderr instead of a captured error. */
async function enableMockTimers(context: TestContext): Promise<void> {
  let warned = false;
  const noteWarning = (warning: Error): void => {
    if (/MockTimers/.test(warning.message)) warned = true;
  };
  process.on('warning', noteWarning);
  context.after(() => process.off('warning', noteWarning));
  context.mock.timers.enable({ apis: ['setTimeout'] });
  // A process prints "The MockTimers API is an experimental feature" through console.error on its first
  // `mock.timers.enable()`, deferred to the next tick. Let it print before a test mocks console.error, or that
  // warning becomes the first recorded error and hides the message the test expects.
  await settle(() => warned, 5);
}

async function simulatedWatch(
  context: TestContext,
  format: 'text' | 'json',
  inheritedConfigFiles?: () => readonly string[],
) {
  const root = tempProject(context);
  withEnvironment(context, { LOADWISE_ENGINE_BINARY: process.execPath });
  await enableMockTimers(context);
  type Change = (event: string, file: string) => void;
  let changed: Change = () => assert.fail('No source watcher');
  context.mock.method(fs, 'watch', (folder: string, options: Change | fs.WatchOptions, listener?: Change) => {
    if (folder === root) changed = typeof options === 'function' ? options : (listener ?? changed);
    return Object.assign(new EventEmitter(), { close() {} });
  });
  const workers: (EventEmitter & { stdout: PassThrough })[] = [];
  const launch = context.mock.method(childProcess, 'spawn', () => {
    const child = Object.assign(new EventEmitter(), { stdout: new PassThrough() });
    workers.push(child);
    return child;
  });
  syncBuiltinESMExports();
  const previous = new Set(process.rawListeners('SIGTERM'));
  const stopped = watchCheck({ directory: root, args: [], format, dependencyFiles: [], inheritedConfigFiles });
  const stop = process.rawListeners('SIGTERM').find((handler) => !previous.has(handler));
  assert.ok(stop);
  context.after(async () => {
    stop.call(process, 'SIGTERM');
    workers.at(-1)?.emit('close', null);
    await stopped;
    launch.mock.restore();
    syncBuiltinESMExports();
  });
  return {
    workers,
    stop,
    stopped,
    edit: () => changed('change', 'source.ts'),
    finish: async (code: number | null) => {
      workers.at(-1)?.emit('close', code);
      await new Promise<void>((resolve) => setImmediate(resolve));
    },
  };
}

test('watch reports config read failures at startup and on refresh, then recovers after an edit', async (context) => {
  const reports = context.mock.method(console, 'log', () => {});
  let readable = false;
  const { workers, edit, finish, stop, stopped } = await simulatedWatch(context, 'json', () => {
    if (!readable) throw new Error('Cannot read inherited config');
    return [];
  });
  const failure = JSON.stringify({ watchError: 'Cannot read inherited config' });
  assert.equal(reports.mock.calls[0]?.arguments[0], failure);
  edit();
  context.mock.timers.tick(150);
  assert.equal(reports.mock.calls[1]?.arguments[0], failure);
  assert.equal(workers.length, 0);
  readable = true;
  edit();
  context.mock.timers.tick(150);
  assert.equal(workers.length, 1);
  workers[0].stdout.write('{}');
  await finish(0);
  assert.equal(reports.mock.calls[2]?.arguments[0], '{}');
  stop.call(process, 'SIGTERM');
  assert.equal(await stopped, 0);
  assert.ok(!process.rawListeners('SIGTERM').includes(stop));
});

test('watch replaces a superseded scan but lets its replacement deliver a snapshot during churn', async (context) => {
  const reports = context.mock.method(console, 'log', () => {});
  const { workers, edit, finish } = await simulatedWatch(context, 'json');
  edit();
  context.mock.timers.tick(150);
  await finish(null);
  assert.equal(reports.mock.callCount(), 0);
  assert.equal(workers.length, 2);
  edit();
  context.mock.timers.tick(150);
  workers[1].stdout.write('{"latest":true}');
  await finish(0);
  assert.equal(reports.mock.calls[0].arguments[0], '{"latest":true}');
  context.mock.timers.tick(150);
  assert.equal(workers.length, 3);
});

test('continuous edits cannot postpone a watch scan beyond two seconds', async (context) => {
  context.mock.method(console, 'log', () => {});
  const { workers, edit, finish } = await simulatedWatch(context, 'json');
  workers[0].stdout.write('{}');
  await finish(0);
  for (let index = 0; index < 20; index++) {
    edit();
    context.mock.timers.tick(100);
  }
  assert.equal(workers.length, 2);
});

test('text watch marks the end of every report and explains how to stop', async (context) => {
  const output = context.mock.method(console, 'log', () => {});
  const { edit, finish } = await simulatedWatch(context, 'text');
  await finish(0);
  edit();
  context.mock.timers.tick(150);
  await finish(1);
  assert.equal(output.mock.callCount(), 2);
  for (const call of output.mock.calls) assert.match(String(call.arguments[0]), /Watching for changes.*Ctrl[+]C/);
});

async function verifyEditorWatchTimeout(context: TestContext, platformName: 'linux' | 'win32', queuedChange: boolean) {
  const root = tempProject(context, { 'source.ts': 'export const count = 1;' });
  // The pretended platform names the engine file differently from this machine's build.
  withEnvironment(context, { LOADWISE_ENGINE_BINARY: process.execPath });
  await enableMockTimers(context);
  const first = Object.assign(new EventEmitter(), {
    pid: 4321,
    exitCode: null,
    signalCode: null,
    stdout: new PassThrough(),
  });
  // A started process has a pid; the watch takes a child without one for a failed start.
  const next = Object.assign(new EventEmitter(), { pid: 4322, stdout: new PassThrough() });
  let launches = 0;
  let killed = false;
  const recorded: { changed(event: string, file: string): void } = {
    changed: () => assert.fail('Missing source watcher'),
  };
  context.mock.method(
    fs,
    'watch',
    (
      directory: string,
      optionsOrChanged: fs.WatchOptions | typeof recorded.changed,
      callback?: typeof recorded.changed,
    ) => {
      const changed = typeof optionsOrChanged === 'function' ? optionsOrChanged : callback;
      if (directory === root && changed) recorded.changed = changed;
      return Object.assign(new EventEmitter(), { close() {} });
    },
  );
  const errors = context.mock.method(console, 'error', () => {});
  function stopFirstWorker(): void {
    if (killed) return;
    killed = true;
    setImmediate(() => first.emit('close', null, 'SIGKILL'));
  }
  const kill = context.mock.method(process, 'kill', (pid: number, signal: NodeJS.Signals | number) => {
    if (pid === -next.pid) throw Object.assign(new Error('No such process'), { code: 'ESRCH' });
    assert.equal(pid, -first.pid);
    if (killed) return false;
    if (signal === 'SIGKILL') stopFirstWorker();
    return true;
  });
  const { launch, terminate } = mockWatchLaunch(
    context,
    () => (launches++ ? next : first),
    (args) => {
      assert.deepEqual(args, ['/pid', String(first.pid), '/t', '/f']);
      stopFirstWorker();
      return 0;
    },
  );
  const written: string[] = [];
  const write = process.stdout.write;
  context.mock.method(process.stdout, 'write', (chunk: unknown, ...args: unknown[]) => {
    if (typeof chunk !== 'string' || !chunk.startsWith('Loadwise'))
      return Reflect.apply(write, process.stdout, [chunk, ...args]);
    written.push(chunk);
    return true;
  });
  const platform = Object.getOwnPropertyDescriptor(process, 'platform');
  assert.ok(platform);
  Object.defineProperty(process, 'platform', { ...platform, value: platformName });
  syncBuiltinESMExports();
  removeEditorSignalFolder(context, root);
  const signals = new Set(process.rawListeners('SIGTERM'));
  try {
    const stopped = watchCheck({ args: [], directory: root, format: 'editor', dependencyFiles: [] });
    const close = process.rawListeners('SIGTERM').find((listener) => !signals.has(listener));
    assert.ok(close);
    try {
      context.mock.timers.tick(10 * 60 * 1000);
      // Queue a save while the timed-out worker is stopping. An earlier save would cancel it first.
      if (queuedChange) recorded.changed('change', 'source.ts');
      await settle(() => errors.mock.calls.length > 0);
      assert.equal(killed, true);
      assert.ok(process.rawListeners('SIGTERM').includes(close));
      assert.equal(terminate.mock.callCount(), platformName === 'win32' ? 1 : 0);
      assert.match(String(errors.mock.calls[0]?.arguments[0]), /timed out/);
      assert.match(written[0] ?? '', /^Loadwise watch ready /);
      assert.equal(written.length, 1);
      assert.doesNotMatch(written[0] ?? '', /Loadwise scan started/);
      context.mock.timers.tick(150);
      assert.equal(launches, queuedChange ? 2 : 1);
      if (!queuedChange) return;
      next.emit('close', 0, null);
      await settle(() => written.length > 1);
      assert.equal(written[1], editorScanStart + '\n' + editorScanEnd + '\n');
    } finally {
      const stillWaiting = launches === 1 && !killed;
      if (stillWaiting) killed = true;
      close.call(process, 'SIGTERM');
      if (stillWaiting) {
        first.emit('close', 2, null);
      } else if (launches > 1) {
        next.emit('close', 0, null);
      }
      await stopped;
    }
  } finally {
    Object.defineProperty(process, 'platform', platform);
    launch.mock.restore();
    kill.mock.restore();
    context.mock.timers.reset();
    syncBuiltinESMExports();
  }
}

test('editor watch stops a stalled scan and retries a queued source change', (context) =>
  verifyEditorWatchTimeout(context, 'linux', true));

test('editor watch retries a queued Windows scan after taskkill closes the worker', (context) =>
  verifyEditorWatchTimeout(context, 'win32', true));

test('editor watch stays idle after a Windows scan timeout without a queued change', (context) =>
  verifyEditorWatchTimeout(context, 'win32', false));

test('editor watch exits and reports failure when a timed-out worker cannot be killed', async (context) => {
  const root = tempProject(context, { 'source.ts': 'export const count = 1;' });
  // The pretended platform names the engine file differently from this machine's build.
  withEnvironment(context, { LOADWISE_ENGINE_BINARY: process.execPath });
  await enableMockTimers(context);
  const killSignals: (NodeJS.Signals | number | undefined)[] = [];
  let unreffed = false;
  const worker = Object.assign(new EventEmitter(), {
    pid: 4321,
    exitCode: null,
    signalCode: null,
    stdout: new PassThrough(),
    kill(signal?: NodeJS.Signals | number) {
      killSignals.push(signal);
      return false;
    },
    unref() {
      unreffed = true;
    },
  });
  context.mock.method(fs, 'watch', () => Object.assign(new EventEmitter(), { close() {} }));
  const { launch, terminate } = mockWatchLaunch(context, () => worker);
  const errors = context.mock.method(console, 'error', () => {});
  const write = process.stdout.write;
  context.mock.method(process.stdout, 'write', (chunk: unknown, ...args: unknown[]) => {
    if (typeof chunk === 'string' && chunk.startsWith('Loadwise')) return true;
    return Reflect.apply(write, process.stdout, [chunk, ...args]);
  });
  const platform = Object.getOwnPropertyDescriptor(process, 'platform');
  assert.ok(platform);
  Object.defineProperty(process, 'platform', { ...platform, value: 'win32' });
  syncBuiltinESMExports();
  removeEditorSignalFolder(context, root);
  try {
    const stopped = watchCheck({ args: [], directory: root, format: 'editor', dependencyFiles: [] });
    context.mock.timers.tick(10 * 60 * 1000);
    // Once the stop request has failed, watch gives the worker a moment to report its exit.
    await new Promise((resolve) => setImmediate(resolve));
    context.mock.timers.tick(3000);
    assert.equal(await stopped, 2);
    assert.deepEqual(killSignals, ['SIGKILL']);
    assert.equal(unreffed, true);
    assert.equal(worker.stdout.destroyed, true);
    assert.equal(terminate.mock.callCount(), 1);
    const errorText = String(errors.mock.calls[0]?.arguments[0]);
    assert.match(errorText, /timed out/);
    assert.match(errorText, /could not confirm that the checker process tree stopped/);
  } finally {
    Object.defineProperty(process, 'platform', platform);
    launch.mock.restore();
    context.mock.timers.reset();
    syncBuiltinESMExports();
  }
});

test('the pruned watcher skips inaccessible children but still fails on an unreadable root', (context) => {
  const root = tempProject(context, { 'blocked/file.ts': '', 'visible/file.ts': '' });
  const blocked = path.join(root, 'blocked');
  const visible = path.join(root, 'visible');
  const registered = new Set<string>();
  context.mock.method(fs, 'watch', (directory: string) => {
    registered.add(directory);
    return Object.assign(new EventEmitter(), { close: () => registered.delete(directory) });
  });
  const read = fs.readdirSync;
  context.mock.method(fs, 'readdirSync', (directory: string, ...args: unknown[]) => {
    if (directory === blocked) throw Object.assign(new Error('unreadable'), { code: 'EACCES' });
    return Reflect.apply(read, fs, [directory, ...args]);
  });
  const platform = Object.getOwnPropertyDescriptor(process, 'platform');
  assert.ok(platform);
  Object.defineProperty(process, 'platform', { ...platform, value: 'linux' });
  try {
    const watch = watchCheckInputs(root, [], () => {}, assert.ifError);
    assert.deepEqual(registered, new Set([root, visible]));
    watch.close();
    assert.throws(() => watchCheckInputs(blocked, [], () => {}, assert.ifError), /unreadable/);
    assert.equal(registered.size, 0);
  } finally {
    Object.defineProperty(process, 'platform', platform);
  }
});

test('pruned watcher registers ordinary directories including newly created ones', (context) => {
  const root = tempProject(context, {
    '.next/trace': '',
    'dist/asset.js': '',
    'coverage/index.html': '',
    'src/page.html': '<p>Page</p>',
    'src/node_modules/package/index.js': '',
    '.git/refs/head': '',
  });
  // Exercise Linux directory registration without relying on another OS's fs.watch startup timing.
  type Change = (event: string, file: string) => void;
  const registrations = new Map<string, { change: Change; watcher: EventEmitter }>();
  const watch = context.mock.method(fs, 'watch', (directory: string, change: Change) => {
    const watcher = Object.assign(new EventEmitter(), { close() {} });
    registrations.set(directory, { change, watcher });
    return watcher;
  });
  let refreshes = 0;
  const platform = Object.getOwnPropertyDescriptor(process, 'platform');
  assert.ok(platform);
  Object.defineProperty(process, 'platform', { ...platform, value: 'linux' });
  let watcher: ReturnType<typeof watchCheckInputs>;
  try {
    watcher = watchCheckInputs(root, [], () => refreshes++, assert.ifError);
  } finally {
    Object.defineProperty(process, 'platform', platform);
  }
  context.after(() => watcher.close());
  const watched = () => watch.mock.calls.map(({ arguments: [directory] }) => directory);
  assert.deepEqual(watched(), [root, path.join(root, 'src')]);

  const added = path.join(root, 'added');
  fs.mkdirSync(added);
  const rootChange = registrations.get(root)?.change;
  assert.ok(rootChange);
  rootChange('rename', 'added');
  assert.deepEqual(watched(), [root, path.join(root, 'src'), added]);
  assert.equal(refreshes, 1);

  const addedChange = registrations.get(added)?.change;
  assert.ok(addedChange);
  addedChange('change', 'page.html');
  assert.equal(refreshes, 2);
  const addedWatcher = registrations.get(added)?.watcher;
  assert.equal(addedWatcher?.listenerCount('error'), 1);
  watcher.close();
  assert.ok([...registrations.values()].every(({ watcher }) => watcher.listenerCount('error') === 0));
});

test('process-group shutdown escalates while a descendant remains', { timeout: 10000 }, async (context) => {
  const processGroup = 4321;
  const signals: (NodeJS.Signals | number | undefined)[] = [];
  let groupAlive = true;
  context.mock.method(process, 'kill', (pid: number, signal?: NodeJS.Signals | number) => {
    assert.equal(pid, -processGroup);
    signals.push(signal);
    if (!groupAlive) throw Object.assign(new Error('Process group gone'), { code: 'ESRCH' });
    if (signal === 'SIGKILL') groupAlive = false;
    return true;
  });
  const platform = Object.getOwnPropertyDescriptor(process, 'platform');
  assert.ok(platform);
  Object.defineProperty(process, 'platform', { ...platform, value: 'linux' });
  try {
    assert.equal(await verifyClosedWatchWorker(processGroup, false), true);
  } finally {
    Object.defineProperty(process, 'platform', platform);
  }
  assert.deepEqual(signals.slice(0, 2), [0, 'SIGTERM']);
  assert.equal(signals.at(-2), 'SIGKILL');
  assert.equal(signals.at(-1), 0);
});

const descendantExitDeadlineMs = eventDeadlineMilliseconds();

function isRunning(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    if (error instanceof Error && 'code' in error && error.code === 'ESRCH') return false;
    throw error;
  }
}

test(
  'Windows tree shutdown reaches a worker descendant with its own pipes',
  {
    skip: process.platform !== 'win32',
    timeout: 3 * descendantExitDeadlineMs,
  },
  async (context) => {
    // Keep both processes alive through taskkill and the whole descendant exit wait, so only the tree shutdown can
    // end the descendant before the deadline.
    const fixtureLifetimeMs = 2 * descendantExitDeadlineMs;
    const script = [
      "const { spawn } = require('node:child_process');",
      `const child = spawn(process.execPath, ["-e", "setTimeout(() => {}, ${fixtureLifetimeMs})"], { stdio: "pipe", windowsHide: true });`,
      "process.stdout.write(String(child.pid) + '\\n');",
      `setTimeout(() => {}, ${fixtureLifetimeMs});`,
    ].join('\n');
    const worker = spawn(process.execPath, ['-e', script], {
      env: { ...process.env, NODE_OPTIONS: '' },
      stdio: ['ignore', 'pipe', 'pipe'],
      windowsHide: true,
    });
    const exited = once(worker, 'close');
    context.after(async () => {
      await exited;
    });
    const [output] = await once(worker.stdout, 'data');
    const descendant = Number(String(output).trim());
    assert.ok(Number.isSafeInteger(descendant) && descendant > 0 && descendant !== worker.pid);
    assert.equal(process.kill(descendant, 0), true);
    assert.equal(await stopWatchWorker(worker), true);
    await exited;
    await until(
      () => !isRunning(descendant),
      'the separately piped descendant to exit after Windows tree shutdown',
      descendantExitDeadlineMs,
    );
  },
);

test('watch follows the implicit config linked after startup', { timeout: 3 * scanBudgetMs }, async (context) => {
  const cleanups: (() => void)[] = [];
  const temp = { after: (cleanup: () => void) => cleanups.push(cleanup) };
  const root = tempProject(temp, { 'page.html': '<img src="photo.png" alt="Preview">' });
  const external = tempProject(temp, { 'config.json': '{"checkers":["a11y"]}' });
  const target = path.join(external, 'config.json');
  const child = spawn(process.execPath, [cli, 'check', '--watch', '--json', '--only', 'a11y'], {
    cwd: root,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
    stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
    windowsHide: true,
  });
  const exited = once(child, 'exit');
  context.after(async () => {
    if (child.connected) child.disconnect();
    await exited;
    for (const cleanup of cleanups) cleanup();
  });
  assert.ok(child.stdout && child.stderr);
  let stderr = '';
  child.stderr.setEncoding('utf8').on('data', (chunk) => {
    stderr += chunk;
  });
  const lines = readline.createInterface({ input: child.stdout });
  const snapshots = lines[Symbol.asyncIterator]();
  async function report() {
    const line = await snapshots.next();
    assert.equal(line.done, false, stderr);
    return JSON.parse(line.value);
  }

  assert.deepEqual((await report()).accessibility.findings, []);
  try {
    fs.symlinkSync(target, path.join(root, 'loadwise.config.json'), 'file');
  } catch (error) {
    if (process.platform === 'win32' && error instanceof Error && 'code' in error && error.code === 'EPERM') {
      fs.linkSync(target, path.join(root, 'loadwise.config.json'));
    } else throw error;
  }
  assert.deepEqual((await report()).accessibility.findings, []);
  fs.writeFileSync(target, '{"checkers":');
  assert.match((await report()).watchError, /without a JSON report/);
  lines.close();
});

test(
  'watch refreshes when an inherited config outside the project changes',
  { timeout: 9 * scanBudgetMs },
  async (context) => {
    const cleanups: (() => void)[] = [];
    const root = tempProject(
      { after: (cleanup) => cleanups.push(cleanup) },
      {
        'project/loadwise.config.json': '{"extends":"../shared.json"}',
        'project/page.html': '<img src="photo.png">',
        'shared.json': '{"rules":{"a11y-img-missing-alt":"off"}}',
        'other.json': '{"rules":{"a11y-img-missing-alt":"off"}}',
      },
    );
    const directory = path.join(root, 'project');
    const child = spawn(process.execPath, [cli, 'check', '--watch', '--json', '--only', 'a11y'], {
      cwd: directory,
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
      stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
      windowsHide: true,
    });
    const exited = once(child, 'exit');
    assert.ok(child.stdout && child.stderr);
    let stderr = '';
    child.stderr.setEncoding('utf8').on('data', (chunk) => {
      stderr += chunk;
    });
    const lines = readline.createInterface({ input: child.stdout });
    context.after(async () => {
      lines.close();
      if (child.connected) child.disconnect();
      await exited;
      for (const cleanup of cleanups) cleanup();
    });
    const snapshots = withoutRepeats(lines);
    async function report() {
      const deadline = new AbortController();
      try {
        const result = await Promise.race([
          snapshots.next(),
          delay(scanBudgetMs, undefined, { signal: deadline.signal }).then(() =>
            assert.fail('No watch update: ' + stderr),
          ),
        ]);
        assert.equal(result.done, false, stderr);
        return JSON.parse(result.value);
      } finally {
        deadline.abort();
      }
    }

    assert.deepEqual((await report()).accessibility.findings, []);
    fs.writeFileSync(path.join(root, 'shared.json'), '{}');
    assert.equal((await report()).accessibility.findings[0]?.ruleId, 'a11y-img-missing-alt');

    fs.writeFileSync(path.join(directory, 'loadwise.config.json'), '{"extends":"../other.json"}');
    assert.deepEqual((await report()).accessibility.findings, []);
    fs.writeFileSync(path.join(root, 'other.json'), '{}');
    assert.equal((await report()).accessibility.findings[0]?.ruleId, 'a11y-img-missing-alt');

    fs.writeFileSync(path.join(directory, 'loadwise.config.json'), '{"extends":"../missing.json"}');
    assert.match((await report()).watchError, /without a JSON report/);
    fs.writeFileSync(path.join(root, 'missing.json'), '{"rules":{"a11y-img-missing-alt":"off"}}');
    assert.deepEqual((await report()).accessibility.findings, []);

    fs.writeFileSync(path.join(root, 'invalid.json'), '{"rules":');
    fs.writeFileSync(path.join(root, 'missing.json'), '{"extends":"./invalid.json"}');
    assert.match((await report()).watchError, /without a JSON report/);
    fs.writeFileSync(path.join(root, 'invalid.json'), '{}');
    assert.equal((await report()).accessibility.findings[0]?.ruleId, 'a11y-img-missing-alt');
  },
);
