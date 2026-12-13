import assert from 'node:assert/strict';
import fs from 'node:fs';
import fsPromises from 'node:fs/promises';
import path from 'node:path';
import test from 'node:test';
import { createScanSession } from '../../lib/editor/scan-session.js';
import { tempProject } from '../shared/temp-project.js';

test('a created file updates the finished workspace probe and a deleted one walks the tree again', async (context) => {
  const root = tempProject(context, { 'README.md': '# notes\n' });
  const cliDirectory = tempProject(context, {
    'scanner.cjs': 'process.stdout.write(JSON.stringify({ findings: [] }));',
  });
  const syncReads = context.mock.method(fs, 'readdirSync');
  const configlessWalks = () => syncReads.mock.calls.filter((call) => call.arguments[0] === root).length;
  const readdir = fsPromises.readdir;
  let walks = 0;
  context.mock.method(fsPromises, 'readdir', (...args: Parameters<typeof readdir>) => {
    if (args[0] === root) walks++;
    return readdir(...args);
  });
  context.mock.timers.enable({ apis: ['setTimeout'] });
  let completed = Promise.withResolvers<void>();
  const checked: string[] = [];
  const session = createScanSession({
    root,
    name: 'probe fixture',
    defaultCli: path.join(cliDirectory, 'scanner.cjs'),
    settings: () => ({
      enabled: true,
      project: '',
      cli: '',
      severity: 'default',
      codeLens: true,
      useProjectCheckers: false,
    }),
    log: (message) => checked.push(message),
    logError: assert.fail,
    onReports() {},
    onStatus() {
      if (!session.isScanning()) completed.resolve();
    },
  });
  async function rescan(options: Parameters<typeof session.schedule>[0]) {
    completed = Promise.withResolvers<void>();
    session.schedule(options);
    context.mock.timers.runAll();
    await completed.promise;
  }
  try {
    await session.scanNow();
    assert.equal(walks, 1);
    assert.ok(!checked.some((message) => message.includes('sec-polyglot')));

    const initialWalks = configlessWalks();
    assert.ok(initialWalks > 0);
    const created = path.join(root, 'sample.py');
    fs.writeFileSync(created, 'print("sample")\n');
    await rescan({ filesAddedOrRemoved: true, createdFiles: [created] });
    assert.equal(walks, 1, 'a created file does not walk the tree again');
    assert.equal(configlessWalks(), initialWalks, 'a Python file cannot change configless source or security inputs');
    assert.ok(checked.some((message) => message.includes('sec-polyglot')));

    fs.unlinkSync(created);
    await rescan({ filesAddedOrRemoved: true });
    assert.equal(walks, 2, 'a deleted file walks the tree again');

    const firstSource = path.join(root, 'index.js');
    fs.writeFileSync(firstSource, 'export const value = 1;\n');
    await rescan({ filesAddedOrRemoved: true, createdFiles: [firstSource] });
    assert.ok(checked.some((message) => message.includes('perf-reliability')));
    const sourceWalks = configlessWalks();
    const nextSource = path.join(root, 'next.js');
    fs.writeFileSync(nextSource, 'export const next = 2;\n');
    await rescan({ filesAddedOrRemoved: true, createdFiles: [nextSource] });
    assert.equal(configlessWalks(), sourceWalks, 'another source cannot remove the source target');
  } finally {
    session.dispose();
  }
});
