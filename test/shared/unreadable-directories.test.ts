import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { listFiles } from '../../lib/shared/system/project-files.js';
import { discoverWorkspaces } from '../../lib/shared/workspaces.js';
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

test('unexpected errors still fail directory discovery', (context) => {
  const root = tempProject(context, { 'package.json': '{"workspaces":["packages/*"]}', 'packages/child/index.ts': '' });
  failListing(context, path.join(root, 'packages'), 'EIO');
  assert.throws(() => listFiles(root), { code: 'EIO' });
  assert.throws(() => discoverWorkspaces(root), { code: 'EIO' });
});
