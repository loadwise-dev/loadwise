import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import test from 'node:test';
import { createScanSession } from '../../lib/editor/scan-session.js';
import type { LoadwiseSettings } from '../../lib/editor/scan-session.js';
import { tempProject } from '../shared/temp-project.js';
import { eventDeadlineMilliseconds } from '../shared/event-deadline.js';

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

function coverageSession(root: string, cli: string, note: string) {
  const warnings: (string | undefined)[] = [];
  const session = createScanSession({
    root,
    name: 'coverage fixture',
    defaultCli: path.join(root, 'own-cli.js'),
    settings: () => ({ ...settings(cli), useProjectCheckers: true }),
    log() {},
    logError: (message) => assert.ok(message.includes(note)),
    onFailure: (message) => warnings.push(message),
    onReports() {},
    onStatus() {},
  });
  return { session, warnings };
}

for (const missingReport of [false, true]) {
  const problem = missingReport ? 'a failed checker' : 'skipped files';
  test(`an older project CLI signals ${problem} with exit 2 and no _coverage`, async (context) => {
    const note = missingReport ? 'Performance checker failed.' : 'Some files were skipped.';
    const report = { performance: missingReport ? null : { findings: [] }, maintainability: { findings: [] } };
    const directory = tempProject(context, {
      'legacy.cjs': `console.error(${JSON.stringify(note)});
        console.log(JSON.stringify(${JSON.stringify(report)}));
        process.exitCode = 2;`,
    });
    const root = tempProject(context, {
      ...plainJavaScript,
      'loadwise.config.json': JSON.stringify({ checkers: ['perf', 'maint'] }),
    });
    const { session, warnings } = coverageSession(root, path.join(directory, 'legacy.cjs'), note);
    context.after(() => session.dispose());
    await session.scanNow();
    assert.deepEqual(warnings, [missingReport ? undefined : note]);
    assert.equal([...session.reports()].length, missingReport ? 1 : 2);
  });
}

test('a missing source config warns only when JavaScript or TypeScript went unchecked', async (context) => {
  const note = 'No tsconfig.json or jsconfig.json was found.';
  const report = {
    performance: null,
    accessibility: null,
    _coverage: {
      performance: { status: 'incomplete', reason: 'no-source-config' },
      accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' },
    },
  };
  const directory = tempProject(context, {
    'skipped.cjs': `console.error(${JSON.stringify(note)}); console.log(${JSON.stringify(JSON.stringify(report))});`,
  });
  const cli = path.join(directory, 'skipped.cjs');
  const root = tempProject(context, {
    'loadwise.config.json': JSON.stringify({ checkers: ['perf', 'a11y'] }),
    'types.d.ts': 'export declare const count: number;',
    'main.cpp': 'int main() {}',
  });
  const { session, warnings } = coverageSession(root, cli, note);
  context.after(() => session.dispose());
  await session.scanNow();
  assert.deepEqual(warnings, []);
  await fs.writeFile(path.join(root, 'index.ts'), 'export const count = 1;');
  await session.scanNow();
  assert.deepEqual(warnings, [note]);
});

test('a markup report still warns about scripts skipped without a source config', async (context) => {
  const note = 'The performance checker read only markup and left out index.js.';
  const report = {
    performance: { findings: [] },
    _coverage: { performance: { status: 'incomplete', reason: 'no-source-config' } },
  };
  const directory = tempProject(context, {
    'partial.cjs': `console.error(${JSON.stringify(note)}); console.log(JSON.stringify(${JSON.stringify(report)}));`,
  });
  const root = tempProject(context, {
    'loadwise.config.json': JSON.stringify({ checkers: ['perf'] }),
    'index.html': '<p>Hello</p>',
    'index.js': 'export const count = 1;',
  });
  const { session, warnings } = coverageSession(root, path.join(directory, 'partial.cjs'), note);
  context.after(() => session.dispose());
  await session.scanNow();
  assert.deepEqual(warnings, [note]);
  assert.equal([...session.reports()].length, 1);
});

test('a second save lets the replacement scan publish and queues one follow-up', async (context) => {
  const directory = tempProject(context, { 'legacy.cjs': 'console.log(JSON.stringify({performance:{findings:[]}}));' });
  const root = tempProject(context, { ...plainJavaScript, 'loadwise.config.json': '{"checkers":["perf"]}' });
  const published: number[] = [];
  let scans = 0;
  let running = false;
  const finished = Promise.withResolvers<void>();
  let autosave: NodeJS.Timeout | undefined;
  const session = createScanSession({
    root,
    name: 'autosave fixture',
    defaultCli: path.join(root, 'own-cli.js'),
    settings: () => ({ ...settings(path.join(directory, 'legacy.cjs')), useProjectCheckers: true }),
    log() {},
    logError: assert.fail,
    onReports() {
      published.push(scans);
      clearInterval(autosave);
    },
    onStatus() {
      if (running === session.isScanning()) return;
      running = session.isScanning();
      if (!running) {
        if (scans === 3) finished.resolve();
        return;
      }
      scans++;
      if (scans <= 2) session.schedule({ sourceEditsOnly: true });
      if (scans === 1) autosave = setInterval(() => session.schedule({ sourceEditsOnly: true }), 100);
    },
  });
  context.after(() => {
    clearInterval(autosave);
    session.dispose();
  });
  await session.scanNow();
  const deadline = setTimeout(
    () => finished.reject(new Error('Autosave starved the next scan')),
    eventDeadlineMilliseconds(),
  );
  try {
    await finished.promise;
  } finally {
    clearTimeout(deadline);
  }
  assert.deepEqual(published, [2, 3]);
});

test('skipping several checkers or disabling the session clears their reports in one notification', async (context) => {
  const root = tempProject(context, plainJavaScript);
  const reportNames = ['performance', 'reliability', 'maintainability', 'security', 'accessibility'];
  function checkerScript(skipped: string[]) {
    const reports = Object.fromEntries(
      reportNames.map((name) => [name, skipped.includes(name) ? null : { findings: [] }]),
    );
    return `console.log(JSON.stringify(${JSON.stringify(reports)}));`;
  }
  const directory = tempProject(context, { 'empty.cjs': checkerScript([]) });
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
  assert.equal([...session.reports()].length, reportNames.length);
  notifications = 0;
  const skipped = ['performance', 'reliability'];
  await fs.writeFile(cli, checkerScript(skipped));
  await session.scanNow();
  assert.equal([...session.reports()].length, reportNames.length - skipped.length);
  assert.equal(notifications, 1);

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
