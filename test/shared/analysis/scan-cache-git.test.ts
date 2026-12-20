import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { gitFileListing, unmodifiedBlobIds } from '../../../lib/shared/analysis/scan-cache-git.js';
import { hashWorkingTreeBatches } from '../../../lib/shared/system/git.js';
import { tempProject, type ProjectFiles } from '../temp-project.js';

function git(root: string, ...args: string[]): string {
  const result = spawnSync('git', args, { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(result.status, 0, result.stderr);
  return result.stdout;
}

function repository(context: TestContext, files: ProjectFiles, autocrlf: 'true' | 'false') {
  const root = tempProject(context, files, { isolate: false });
  git(root, 'init', '-q');
  git(root, 'config', 'core.attributesFile', path.join(root, '.git/no-global-attributes'));
  git(root, 'config', 'core.autocrlf', autocrlf);
  git(root, 'config', 'core.safecrlf', 'false');
  git(root, 'add', '--', '.');
  return root;
}

async function assertLineEndingIds(root: string, name: string, changed: string) {
  const filename = path.join(root, name);
  const original = fs.readFileSync(filename);
  const listing = gitFileListing(root);
  assert.ok(listing);
  assert.ok(listing.tracked.has(name));
  const workingTreeId = async () => {
    // Git for Windows can leave stale stat data after status. Restage the normalized bytes
    // and check the exact same index snapshot still identifies both working-tree spellings.
    git(root, 'add', '--', name);
    assert.deepEqual(gitFileListing(root)?.indexed, listing.indexed);
    assert.equal(git(root, 'diff-files', '--name-only', '-z'), '');
    const id = (await unmodifiedBlobIds(root, listing.indexed)).get(name);
    assert.equal(id, git(root, 'hash-object', '--no-filters', '--', name).trim());
    return id;
  };
  const initialId = await workingTreeId();
  fs.writeFileSync(filename, changed);
  assert.notEqual(await workingTreeId(), initialId);
  fs.writeFileSync(filename, original);
  assert.equal(await workingTreeId(), initialId);
}

test('autocrlf preserves distinct working-tree IDs for CRLF and LF at a non-ASCII path', (context) => {
  const name = 'src/测试 文件.txt';
  const root = repository(context, { [name]: 'one\r\ntwo\r\n' }, 'true');
  return assertLineEndingIds(root, name, 'one\ntwo\n');
});

test('a text attribute preserves distinct working-tree IDs even with a bare CR', (context) => {
  const root = repository(context, { '.gitattributes': 'mixed.txt text\n', 'mixed.txt': 'one\rtwo\n' }, 'false');
  return assertLineEndingIds(root, 'mixed.txt', 'one\rtwo\r\n');
});

test('attribute batches omit converted files and preserve unrelated attributes', async (context) => {
  const root = repository(
    context,
    {
      '.gitattributes': '*.txt text\nplain.txt diff=docs\nid.txt ident\nencoded.txt working-tree-encoding=UTF-8\n',
      'plain.txt': 'a\r\nb\r\n',
      'id.txt': '$Id$\n',
      'encoded.txt': 'text\n',
    },
    'false',
  );
  const listing = gitFileListing(root);
  assert.ok(listing);
  const ids = await unmodifiedBlobIds(root, listing.indexed);
  assert.equal(ids.get('plain.txt'), git(root, 'hash-object', '--no-filters', '--', 'plain.txt').trim());
  assert.equal(ids.has('id.txt'), false);
  assert.equal(ids.has('encoded.txt'), false);
});

test('parallel checkout hashes keep batch order and discard partial output on a missing file', async (context) => {
  const first = 'src/测试 file.txt';
  const second = 'last.txt';
  const root = repository(context, { [first]: 'a\r\n', [second]: 'b\n' }, 'true');
  const rawHash = (file: string) => git(root, 'hash-object', '--no-filters', '--', file).trim();
  const outputs = await hashWorkingTreeBatches(
    root,
    [`${first}\n${second}\n`, `${first}\nmissing.txt\n`, `${second}\n`],
    1 << 20,
  );
  assert.ok(outputs);
  assert.deepEqual(outputs[0]?.trim().split(/\r?\n/), [rawHash(first), rawHash(second)]);
  assert.equal(outputs[1], undefined);
  assert.equal(outputs[2]?.trim(), rawHash(second));
});

test('paths unsafe for --stdin-paths fall back to file hashing without displacing other IDs', async (context) => {
  if (process.platform === 'win32') return context.skip('Windows disallows CR, LF and quotes in file names.');
  const fallback = ['carriage\rreturn.txt', 'line\nbreak.txt', '"quoted".txt'];
  const ordinary = 'ordinary file.txt';
  const root = repository(
    context,
    {
      ...Object.fromEntries(fallback.map((name) => [name, 'fallback\r\n'])),
      [ordinary]: 'ordinary\r\n',
    },
    'true',
  );
  const listing = gitFileListing(root);
  assert.ok(listing);
  const ids = await unmodifiedBlobIds(root, listing.indexed);
  for (const name of fallback) {
    assert.ok(listing.tracked.has(name));
    assert.equal(ids.has(name), false);
  }
  assert.equal(ids.get(ordinary), git(root, 'hash-object', '--no-filters', '--', ordinary).trim());
});
