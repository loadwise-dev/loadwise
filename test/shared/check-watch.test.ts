import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { once } from 'node:events';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import test from 'node:test';
import { setTimeout as delay } from 'node:timers/promises';
import { killWindowsTree } from '../../lib/shared/check-watch-process.js';
import { tempDirectory, tempProject } from './temp-project.js';
import { removeEditorSignalFolder } from './editor-signal-cleanup.js';
import { eventDeadlineMilliseconds } from './event-deadline.js';
import { until } from '../editor/lsp-client.js';
import { formatEditor } from '../../lib/shared/formats/editor.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
// Each watch report is a fresh check that spawns the CLI and its checker processes. Under the weekly stress load one
// check took longer than 20 s on macOS, so a test's deadline grows with the number of reports it waits for.
const scanBudgetMs = 30_000;

// The exact lines the editor task matcher consumes from `check --watch --format editor`.
const editorScanStart = 'Loadwise scan started';
const editorScanEnd = 'Loadwise scan finished';
const editorScanReady = 'Loadwise watch ready';
// The path comes last so spaces and separators in it cannot shift the diagnostic fields.
const editorProblemPattern = String.raw`^loadwise \| (\d+) \| (\d+) \| (error|warning|info) \| (.+?) \| (.*?) \| ([\s\S]+)$`;

/** Skips a report equal to the one before it: Windows can announce one save twice, and each announcement is scanned. */
async function* withoutRepeats(lines: AsyncIterable<string>): AsyncGenerator<string, void> {
  let previous: string | undefined;
  for await (const line of lines) {
    if (line !== previous) yield line;
    previous = line;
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
    // A check in a terminal asks the listening editor to scan again.
    const terminalCheck = spawnSync(process.execPath, [cli, 'check', '--only', 'a11y'], {
      cwd: root,
      env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1' },
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.equal(terminalCheck.status, 1, terminalCheck.stderr);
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
    assert.ok(worker.pid);
    assert.equal(await killWindowsTree(worker.pid), true);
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
