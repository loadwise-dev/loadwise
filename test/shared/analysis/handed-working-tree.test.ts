import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import {
  acceptWorkingTreeHandoff,
  clearHandedWorkingTree,
  listWorkingTree,
  rememberHandedWorkingTree,
} from '../../../lib/shared/system/git-inventory.js';
import { tempProject } from '../temp-project.js';

function git(root: string, ...args: string[]) {
  const result = childProcess.spawnSync('git', args, { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(result.status, 0, result.stderr);
}

function repository(context: TestContext) {
  const originalDirectory = process.cwd();
  context.after(() => process.chdir(originalDirectory));
  const root = tempProject(context, { 'src/hello.ts': 'export const n = 1;\n', 'untracked.ts': '' });
  git(root, 'init', '-q');
  git(root, 'add', '--', 'src/hello.ts');
  return root;
}

function observeListings(context: TestContext) {
  const listings: string[] = [];
  const originalSpawn = childProcess.spawnSync;
  const spawn = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [, args] = call;
    if (args?.includes('ls-files') && args.includes('--others')) listings.push(String(call[2]?.cwd ?? ''));
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
    clearHandedWorkingTree();
  });
  return listings;
}

test('a handed complete listing for this cwd skips a fresh git ls-files', (context) => {
  const root = repository(context);
  const listings = observeListings(context);
  const fresh = listWorkingTree(root);
  assert.equal(fresh.ok, true);
  assert.equal(rememberHandedWorkingTree(root, fresh.stdout), path.resolve(root) === path.resolve(process.cwd()));
  if (path.resolve(root) !== path.resolve(process.cwd())) {
    process.chdir(root);
    assert.equal(rememberHandedWorkingTree(root, fresh.stdout), true);
  }
  listings.length = 0;
  const reused = listWorkingTree(root);
  assert.equal(reused.stdout, fresh.stdout);
  assert.deepEqual(listings, []);
  fs.writeFileSync(path.join(root, 'new-file.ts'), '');
  const updated = listWorkingTree(root);
  assert.equal(listings.length, 1);
  assert.match(updated.stdout, /\? new-file\.ts\0/);
});

test('a handed listing for another directory falls back to git', (context) => {
  const root = repository(context);
  const listings = observeListings(context);
  const fresh = listWorkingTree(path.join(root, 'src'));
  assert.equal(rememberHandedWorkingTree(path.join(root, 'src'), fresh.stdout), false);
  listings.length = 0;
  assert.equal(listWorkingTree(path.join(root, 'src')).ok, true);
  assert.equal(listings.length, 1);
});

test('an incomplete handed listing is ignored', (context) => {
  const root = repository(context);
  const listings = observeListings(context);
  process.chdir(root);
  assert.equal(rememberHandedWorkingTree(root, '? partial'), false);
  listings.length = 0;
  assert.equal(listWorkingTree(root).ok, true);
  assert.equal(listings.length, 1);
});

test('a failed replacement cannot replay an earlier listing', (context) => {
  const root = repository(context);
  process.chdir(root);
  assert.equal(rememberHandedWorkingTree(root, '? earlier.ts\0'), true);
  assert.equal(rememberHandedWorkingTree(root, '? broken'), false);
  assert.doesNotMatch(listWorkingTree(root).stdout, /earlier\.ts/);
});

test('handoff stays off without the marker and IPC connection', async (context) => {
  const root = repository(context);
  const listings = observeListings(context);
  await acceptWorkingTreeHandoff();
  listings.length = 0;
  assert.equal(listWorkingTree(root).ok, true);
  assert.equal(listings.length, 1);
});
