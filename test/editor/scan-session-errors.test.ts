import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import test from 'node:test';
import { createScanSession } from '../../lib/editor/scan-session.js';
import type { LoadwiseSettings } from '../../lib/editor/scan-session.js';
import { tempProject } from '../shared/temp-project.js';

function settings(cli: string): LoadwiseSettings {
  return { enabled: true, project: '', cli, severity: 'default', codeLens: true, useProjectCheckers: false };
}

async function scanErrors(root: string, cli: string): Promise<string[]> {
  const errors: string[] = [];
  const session = createScanSession({
    root,
    name: 'errors fixture',
    defaultCli: cli,
    settings: () => settings(cli),
    log() {},
    logError: (message) => errors.push(message),
    onReports() {},
    onStatus() {},
  });
  try {
    await session.scanNow();
  } finally {
    session.dispose();
  }
  return errors;
}

const plainJavaScript = { 'package.json': '{ "private": true }\n', 'index.js': 'export const value = 1;\n' };

test('disabling the session clears all checker reports in one notification', async (context) => {
  const root = tempProject(context, plainJavaScript);
  const directory = tempProject(context, { 'empty.cjs': 'console.log(JSON.stringify({ findings: [] }));' });
  const cli = path.join(directory, 'empty.cjs');
  const current = settings(cli);
  let notifications = 0;
  const session = createScanSession({
    root,
    name: 'clear fixture',
    defaultCli: cli,
    settings: () => current,
    log() {},
    logError: assert.fail,
    onReports() {
      notifications++;
    },
    onStatus() {},
  });
  context.after(() => session.dispose());
  await session.scanNow();
  assert.ok([...session.reports()].length > 1);
  notifications = 0;
  current.enabled = false;
  await session.scanNow();
  assert.deepEqual([...session.reports()], []);
  assert.equal(notifications, 1);
});

test('a loadwise.cli setting that names a missing file is reported by the setting name', async (context) => {
  const root = tempProject(context, plainJavaScript);
  const cli = path.join(root, 'moved', 'loadwise.js');
  const access = context.mock.method(fs, 'access');
  const errors = await scanErrors(root, cli);
  assert.equal(access.mock.calls.filter(({ arguments: [file] }) => file === cli).length, 1);
  assert.ok(errors.length);
  for (const message of errors) assert.match(message, /loadwise\.cli setting names a file that does not exist/);
});

test('disposing during the CLI path check cannot start a new watcher', async (context) => {
  const root = tempProject(context, { 'tsconfig.json': '{}', 'index.ts': 'export {};' });
  const cli = path.join(root, 'index.ts');
  const access = fs.access;
  const session = createScanSession({
    root,
    name: 'cancelled watch',
    defaultCli: cli,
    settings: () => settings(cli),
    log() {},
    logError: assert.fail,
    onReports() {},
    onStatus() {},
  });
  context.after(() => session.dispose());
  let cancelled = false;
  context.mock.method(fs, 'access', async (...args: Parameters<typeof access>) => {
    await access(...args);
    if (args[0] === cli) {
      cancelled = true;
      session.dispose();
    }
  });
  await session.scanNow();
  assert.equal(cancelled, true);
  assert.equal(session.watcherPid(), undefined);
});

test('a checker that crashes with exit code 1 reports its error output instead of a JSON error', async (context) => {
  const root = tempProject(context, plainJavaScript);
  const cliDirectory = tempProject(context, { 'crash.cjs': "throw new Error('checker crashed on startup');\n" });
  const errors = await scanErrors(root, path.join(cliDirectory, 'crash.cjs'));
  assert.ok(errors.length);
  for (const message of errors) {
    assert.match(message, /checker crashed on startup/);
    assert.doesNotMatch(message, /Unexpected end of JSON input/);
  }
});

test('a watcher warning on stderr keeps the scan pending and is logged one line at a time', async (context) => {
  const root = tempProject(context, { 'tsconfig.json': '{ "include": ["index.ts"] }\n', 'index.ts': 'export {};\n' });
  const watcher = [
    "if (process.argv.includes('--watch')) {",
    "  process.stderr.write('Warning: first half ');",
    "  setImmediate(() => process.stderr.write('second half\\n'));",
    '  setInterval(() => {}, 1 << 30);',
    '} else {',
    '  process.stdout.write(JSON.stringify({ findings: [] }));',
    '}',
  ].join('\n');
  const cliDirectory = tempProject(context, { 'watcher.cjs': watcher });
  const cli = path.join(cliDirectory, 'watcher.cjs');
  const warned = Promise.withResolvers<string>();
  const errors: string[] = [];
  const session = createScanSession({
    root,
    name: 'watch fixture',
    defaultCli: cli,
    settings: () => settings(cli),
    log() {},
    logError(message) {
      errors.push(message);
      if (message.includes('second half')) warned.resolve(message);
    },
    onReports() {},
    onStatus() {},
  });
  try {
    await session.scanNow();
    assert.match(await warned.promise, /loadwise perf — Warning: first half second half$/);
    assert.deepEqual(
      errors.filter((message) => message.includes('half')),
      [await warned.promise],
    );
    assert.equal(session.isScanning(), true, 'a stderr warning is not the first report');
  } finally {
    session.dispose();
  }
});
