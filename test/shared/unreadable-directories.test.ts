import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { main } from '../../lib/maintainability/cli.js';
import { loadPolicy } from '../../lib/maintainability/project.js';
import { scan } from '../../lib/maintainability/scan.js';
import { scanChangedFiles } from '../../lib/maintainability/scan-changed.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { listFiles } from '../../lib/shared/system/project-files.js';
import { discoverWorkspaces } from '../../lib/shared/workspaces.js';
import { parseReport } from '../types/cli-report.js';
import { tempProject } from './temp-project.js';

function failListing(context: TestContext, directory: string, code: string) {
  const read = fs.readdirSync;
  context.mock.method(fs, 'readdirSync', (...args: Parameters<typeof read>) => {
    if (args[0] === directory) throw Object.assign(new Error('fixture listing failed'), { code });
    return read(...args);
  });
}

for (const code of ['ENOENT', 'ENOTDIR', 'EACCES', 'EPERM']) {
  test(`an unavailable directory (${code}) does not hide sibling packages or sources`, (context) => {
    const root = tempProject(context, {
      'package.json': '{"workspaces":["*/*"]}',
      'blocked/one/package.json': '{"name":"one"}',
      'visible/two/package.json': '{"name":"two"}',
    });
    failListing(context, path.join(root, 'blocked'), code);
    assert.deepEqual(
      discoverWorkspaces(root).withoutConfig.map((workspace) => workspace.name),
      ['two'],
    );
    assert.deepEqual(listFiles(root), ['package.json', 'visible/two/package.json']);
  });
}

test('a recursive glob cannot probe manifests inside an inaccessible directory', (context) => {
  const root = tempProject(context, {
    'package.json': '{"workspaces":["**"]}',
    'blocked/one/package.json': '{"name":"one"}',
    'visible/two/package.json': '{"name":"two"}',
  });
  const blocked = path.join(root, 'blocked');
  failListing(context, blocked, 'EACCES');
  const stat = fs.statSync;
  context.mock.method(fs, 'statSync', (...args: Parameters<typeof stat>) => {
    if (args[0] === path.join(blocked, 'package.json'))
      throw Object.assign(new Error('fixture access denied'), { code: 'EACCES' });
    return stat(...args);
  });
  assert.deepEqual(
    discoverWorkspaces(root).withoutConfig.map((workspace) => workspace.name),
    ['two'],
  );
});

test('an incomplete source inventory records missing coverage in full and changed-file scans', async (context) => {
  const root = tempProject(context, {
    'blocked/one.ts': 'export const missing = 1;',
    'visible/two.ts': 'export const visible = 2;',
  });
  const blocked = path.join(root, 'blocked');
  failListing(context, blocked, 'EACCES');
  const policy = loadPolicy();
  for (const report of [await scan(root, policy), await scanChangedFiles(root, policy, ['visible/two.ts'])]) {
    assert.deepEqual(report.skippedFiles, [{ file: blocked, reason: 'Could not list directory (EACCES)' }]);
    assert.equal(report.scannedFiles, 1);
  }
});

const binary = packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
const skip = !process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(binary) && 'Go engine is not built';

test('Go preserves Node directory skips for the CLI and changed-file scans', { skip }, async (context) => {
  const original = process.env;
  context.after(() => {
    process.env = original;
  });
  process.env = { ...original };
  const root = tempProject(context, {
    'package.json': '{"private":true,"dependencies":{"lodash":"^4.0.0"}}',
    'node_modules/lodash/package.json': '{"name":"lodash"}',
    'blocked/one.ts': 'import "lodash";',
    'visible/two.ts': 'export const visible = 2;',
  });
  const blocked = path.join(root, 'blocked');
  failListing(context, blocked, 'EACCES');
  const notes: string[] = [];
  let output = '';
  context.mock.method(console, 'error', (message: string) => {
    notes.push(message);
  });
  context.mock.method(console, 'log', (message: string) => {
    output = message;
  });
  const reason = 'Could not list directory (EACCES)';
  const expectedNote = `Note: ${reason}: ${JSON.stringify(blocked)}`;
  assert.equal(await main([root, '--engine', 'go', '--json', '--include-contextual']), 2);
  const report = parseReport(output);
  assert.equal(report.scannedFiles, 1);
  assert.deepEqual(report.skippedFiles, [{ file: blocked, reason }]);
  assert.ok(!report.findings.some(({ ruleId }) => ruleId === 'unused-dependency'));
  assert.deepEqual(notes, [expectedNote]);
  notes.length = 0;
  const changed = await scanChangedFiles(root, loadPolicy(), ['visible/two.ts'], {
    mayEnableRule: (ruleId) => ruleId === 'unused-dependency',
  });
  assert.equal(changed.scannedFiles, 1);
  assert.deepEqual(changed.skippedFiles, report.skippedFiles);
  assert.ok(!changed.skippedRules?.includes('unused-dependency'));
  assert.deepEqual(notes, [expectedNote]);
});

test('unexpected errors still fail directory discovery', (context) => {
  const root = tempProject(context, { 'package.json': '{"workspaces":["packages/*"]}', 'packages/child/index.ts': '' });
  failListing(context, path.join(root, 'packages'), 'EIO');
  assert.throws(() => listFiles(root), { code: 'EIO' });
  assert.throws(() => discoverWorkspaces(root), { code: 'EIO' });
});
