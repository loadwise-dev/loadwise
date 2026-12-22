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
    // The server's own CLI would start its engine instead of the script the test stands in.
    defaultCli: path.join(root, 'own-cli.js'),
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
  const emptyReport = 'const empty = { findings: [] };\n';
  const reportNames = ['performance', 'reliability', 'maintainability', 'security', 'accessibility'];
  const checkers = reportNames.map((name) => name + ': empty').join(', ');
  const directory = tempProject(context, {
    'empty.cjs': emptyReport + `console.log(JSON.stringify({ ${checkers} }));`,
  });
  const cli = path.join(directory, 'empty.cjs');
  const current = settings(cli);
  let notifications = 0;
  const session = createScanSession({
    root,
    name: 'clear fixture',
    defaultCli: path.join(root, 'own-cli.js'),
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

test('disposing during the CLI path check cannot start a new scan', async (context) => {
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
  assert.equal(session.isScanning(), false);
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
