import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { hasFrontendSourcesInWorkspaces, mayHavePerfMarkup } from '../../../lib/accessibility/frontend-detect.js';
import { workspaceTarget } from '../../../lib/performance/cli/cli-policy.js';
import { gitFileListing, unmodifiedBlobIds } from '../../../lib/shared/analysis/scan-cache-git.js';
import { listWorkingTree, withSharedWorkingTree } from '../../../lib/shared/system/git-inventory.js';
import { listFiles } from '../../../lib/shared/system/project-files.js';
import { configlessCoverage } from '../../../lib/shared/workspaces.js';
import { tempProject } from '../temp-project.js';

const source = 'src/hello world.tsx';
const preflightLimit = 128 * 1024 * 1024;
const cacheLimit = 256 * 1024 * 1024;

function git(root: string, ...args: string[]) {
  const result = childProcess.spawnSync('git', args, { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(result.status, 0, result.stderr);
}

function repository(context: TestContext) {
  const root = tempProject(context, {
    [source]: 'export const count = 1',
    'untracked.ts': '',
    '.gitignore': 'ignored.ts\n',
    'ignored.ts': '',
  });
  git(root, 'init', '-q');
  git(root, 'add', '--', source);
  return root;
}

function observeListings(context: TestContext, preflight?: { stdout?: string; stderr?: string; status?: number }) {
  const limits: (number | undefined)[] = [];
  const originalSpawn = childProcess.spawnSync;
  const spawn = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [, args, options] = call;
    const result = originalSpawn(...call);
    if (args?.includes('ls-files') && args.includes('--others')) {
      limits.push(options?.maxBuffer);
      if (preflight && args.includes('--')) return { ...result, ...preflight };
    }
    return result;
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  return limits;
}

test('a partial or malformed working-tree hash batch falls back to per-file reads', async (context) => {
  const root = repository(context);
  git(root, 'config', 'core.autocrlf', 'true');
  git(root, 'add', '--', '.gitignore');
  const listing = gitFileListing(root);
  assert.ok(listing);
  const originalSpawn = childProcess.spawnSync;
  const valid = 'a'.repeat(40) + '\n';
  let stdout = valid;
  let checks = 0;
  const spawn = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const result = originalSpawn(...call);
    if (!call[1]?.includes('hash-object')) return result;
    assert.ok(call[1].includes('--no-filters'));
    assert.ok(!call[1].includes('-w'));
    checks++;
    return { ...result, stdout };
  });
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
  });
  for (const invalid of [valid, valid + 'not-a-digest\n', valid.repeat(3)]) {
    stdout = invalid;
    assert.equal((await unmodifiedBlobIds(root, listing.indexed)).size, 0);
  }
  assert.equal(checks, 3);
});

test('accessibility preflight supplies only the complete root listing and never replaces index revalidation', async (context) => {
  const root = repository(context);
  const expected = gitFileListing(root);
  assert.ok(expected?.names.has('untracked.ts'));
  assert.ok(!expected?.names.has('ignored.ts'));
  assert.deepEqual(expected?.tracked, new Set([source]));
  const limits = observeListings(context);
  await withSharedWorkingTree(async () => {
    assert.equal(hasFrontendSourcesInWorkspaces(root, []), true);
    const listing = gitFileListing(root);
    assert.ok(listing);
    assert.deepEqual(listing, expected);
    assert.deepEqual(limits, [preflightLimit]);
    assert.ok((await unmodifiedBlobIds(root, listing.indexed)).has(source));
    fs.writeFileSync(path.join(root, source), 'export const count = 2');
    git(root, 'add', '--', source);
    assert.equal((await unmodifiedBlobIds(root, listing.indexed)).size, 0);
  });
});

test('workspace and markup planning use one Git listing but keep their own coverage', (context) => {
  const root = tempProject(context, {
    'package.json': JSON.stringify({ private: true, workspaces: ['packages/*'] }),
    'packages/web/package.json': '{"name":"web"}',
    'packages/web/main.ts': '',
    'packages/shared/package.json': '{"name":"shared"}',
    'packages/shared/lib.ts': '',
    'index.html': '',
  });
  git(root, 'init', '-q');
  const limits = observeListings(context);
  withSharedWorkingTree((gitEntries) => {
    const workspace = workspaceTarget({ project: root, workspace: [] }, []);
    assert.deepEqual(workspace?.standaloneFiles.map((file) => path.basename(file)).sort(), ['lib.ts', 'main.ts']);
    assert.equal(mayHavePerfMarkup(root, gitEntries), true);
  });
  assert.deepEqual(limits, [preflightLimit]);
});

test('configless source planning reuses markup discovery only within one launch', (context) => {
  const root = repository(context);
  const limits = observeListings(context);
  const sources = () =>
    withSharedWorkingTree((gitEntries) => {
      assert.equal(mayHavePerfMarkup(root, gitEntries), false);
      return configlessCoverage(root, (directory, exclude) => listFiles(directory, exclude, undefined, gitEntries))
        ?.sources;
    });
  const added = path.join(root, 'later.ts');
  assert.deepEqual(
    sources(),
    [source, 'untracked.ts'].map((file) => path.join(root, file)),
  );
  fs.writeFileSync(added, '');
  assert.ok(sources()?.includes(added));
  assert.deepEqual(limits, [preflightLimit, preflightLimit]);
});

test('sharing Git paths still checks each current file, even across nested launches', (context) => {
  const root = repository(context);
  const limits = observeListings(context);
  withSharedWorkingTree((outerEntries) => {
    assert.ok(listFiles(root, [], undefined, outerEntries).includes(source));
    fs.renameSync(path.join(root, source), path.join(root, 'moved.tsx'));
    withSharedWorkingTree((innerEntries) => {
      assert.ok(listFiles(root, [], undefined, innerEntries).includes('moved.tsx'));
      assert.equal(outerEntries(root), undefined);
    });
    assert.ok(outerEntries(root)?.entries.includes(source));
    assert.ok(!listFiles(root, [], undefined, outerEntries).includes(source));
  });
  assert.deepEqual(limits, [preflightLimit, preflightLimit]);
});

test('a preflight below the root cannot narrow the cache listing', (context) => {
  const root = repository(context);
  const limits = observeListings(context);
  withSharedWorkingTree((gitEntries) => {
    assert.equal(listWorkingTree(path.join(root, 'src')).ok, true);
    assert.equal(gitEntries(root), undefined);
    assert.ok(gitFileListing(root)?.names.has('untracked.ts'));
  });
  assert.deepEqual(limits, [preflightLimit, cacheLimit]);
});

test('a preflight ends at the synchronous boundary of a launch', async (context) => {
  const root = repository(context);
  const limits = observeListings(context);
  await withSharedWorkingTree(async (gitEntries) => {
    assert.equal(listWorkingTree(root).ok, true);
    assert.ok(gitEntries(root)?.entries.includes(source));
    assert.equal(gitEntries(path.join(root, 'src')), undefined);
    await Promise.resolve();
    assert.equal(gitEntries(root), undefined);
    fs.writeFileSync(path.join(root, 'later.ts'), '');
    assert.ok(gitFileListing(root)?.names.has('later.ts'));
  });
  assert.deepEqual(limits, [preflightLimit, cacheLimit]);
});

for (const [reason, result] of Object.entries({
  'accompanied by a warning': { stderr: 'warning: directory not readable' },
  incomplete: { stdout: '? partial' },
  malformed: { stdout: 'bad record\0' },
  failed: { status: 1 },
})) {
  test(`the cache requests its own listing when preflight output is ${reason}`, (context) => {
    const root = repository(context);
    const limits = observeListings(context, result);
    withSharedWorkingTree((gitEntries) => {
      listWorkingTree(root);
      assert.equal(gitEntries(root), undefined);
      assert.ok(gitFileListing(root)?.tracked.has(source));
    });
    assert.deepEqual(limits, [preflightLimit, cacheLimit]);
  });
}

test('Git location overrides disable reuse on either side of the listing', (context) => {
  const root = repository(context);
  const limits = observeListings(context);
  const previous = process.env.GIT_INDEX_FILE;
  context.after(() => {
    if (previous === undefined) delete process.env.GIT_INDEX_FILE;
    else process.env.GIT_INDEX_FILE = previous;
  });
  const alternate = path.join(root, '.git', 'alternate-index');
  withSharedWorkingTree((gitEntries) => {
    listWorkingTree(root);
    process.env.GIT_INDEX_FILE = alternate;
    assert.equal(gitEntries(root), undefined);
    assert.equal(gitFileListing(root)?.tracked.size, 0);
  });
  withSharedWorkingTree((gitEntries) => {
    listWorkingTree(root);
    delete process.env.GIT_INDEX_FILE;
    assert.equal(gitEntries(root), undefined);
    assert.ok(gitFileListing(root)?.tracked.has(source));
  });
  assert.deepEqual(limits, [preflightLimit, cacheLimit, preflightLimit, cacheLimit]);
});
