import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { clearHandedWorkingTree, listWorkingTree } from '../../../lib/shared/system/git-inventory.js';
import { withProbeSnapshot, withoutProbeSnapshot } from '../../../lib/shared/system/probe-snapshot.js';
import { listFiles } from '../../../lib/shared/system/project-files.js';
import { tempProject } from '../temp-project.js';

function git(root: string, ...args: string[]) {
  const result = childProcess.spawnSync('git', args, { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(result.status, 0, result.stderr);
}

function repository(context: TestContext) {
  const root = tempProject(context, {
    'src/a.ts': 'export const a = 1;\n',
    'src/b.ts': 'export const b = 2;\n',
    'lib/c.js': 'module.exports = 3;\n',
  });
  git(root, 'init', '-q');
  git(root, 'add', '--', 'src/a.ts');
  return root;
}

function countListings(context: TestContext): string[] {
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

test('one check lists a Git working tree once, and a later check lists it again', (context) => {
  const root = repository(context);
  const listings = countListings(context);
  withProbeSnapshot(() => {
    const first = listWorkingTree(root);
    const second = listWorkingTree(root);
    assert.equal(second, first);
    assert.equal(listings.length, 1);
  });
  listWorkingTree(root);
  assert.equal(listings.length, 2);
});

test('work outside the snapshot, such as a post-fix rescan, sees files created during the check', (context) => {
  const root = repository(context);
  countListings(context);
  withProbeSnapshot(() => {
    const before = listFiles(root);
    fs.writeFileSync(path.join(root, 'src/new.ts'), 'export const n = 0;\n');
    assert.deepEqual(listFiles(root), before);
    const rescanned = withoutProbeSnapshot(() => listFiles(root));
    assert.deepEqual(rescanned, [...before, 'src/new.ts'].sort());
  });
  assert.ok(listFiles(root).includes('src/new.ts'));
});

test('a repeated walk in one check gives the same files without probing them again', (context) => {
  const root = repository(context);
  countListings(context);
  const probed: string[] = [];
  const originalLstat = fs.lstatSync;
  const lstat = context.mock.method(fs, 'lstatSync', (...call: Parameters<typeof originalLstat>) => {
    probed.push(String(call[0]));
    return originalLstat(...call);
  });
  context.after(() => lstat.mock.restore());
  withProbeSnapshot(() => {
    const first = listFiles(root);
    const firstProbes = probed.length;
    assert.deepEqual(listFiles(root), first);
    assert.deepEqual(listFiles(path.join(root, 'src')), ['a.ts', 'b.ts']);
    assert.ok(firstProbes > 0);
    assert.equal(probed.length, firstProbes);
  });
  assert.deepEqual(listFiles(root), ['lib/c.js', 'package.json', 'src/a.ts', 'src/b.ts']);
});
