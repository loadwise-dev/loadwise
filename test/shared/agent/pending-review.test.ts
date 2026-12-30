import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../temp-project.js';
import type { StatOptions } from 'node:fs';
import type { TestContext } from 'node:test';
import { prepareReviewRequest } from '../../../lib/shared/agent/review-request.js';
import { pendingReviews, readPendingReview } from '../../../lib/shared/agent/pending-review.js';
import { collidingFileIds, withFileId } from '../file-id-stats.js';

async function fixture(context: TestContext) {
  const base = process.platform === 'win32' ? path.join(os.tmpdir(), 'AI-Work') : os.tmpdir();
  await fs.mkdir(base, { recursive: true });
  const root = createTempDirectory('loadwise-inbox-', base);
  const state = path.join(root, 'state');
  const project = path.join(root, 'project');
  const child = path.join(project, 'nested-package');
  await fs.mkdir(state, { mode: 0o700 });
  await fs.mkdir(child, { recursive: true });
  for (const directory of [project, child]) await fs.writeFile(path.join(directory, 'package.json'), '{}');
  const variable = process.platform === 'win32' ? 'LOCALAPPDATA' : 'XDG_STATE_HOME';
  const previous = process.env[variable];
  process.env[variable] = state;
  context.after(() => {
    if (previous === undefined) delete process.env[variable];
    else process.env[variable] = previous;
    removeTempDirectory(root);
  });
  const save = (directory: string) =>
    prepareReviewRequest({ version: 1, command: 'fix', directory, report: { applied: [] } }, { pending: true });
  return { project, child, state, save };
}

test('project inbox supports concurrent receipts, exact package scope and cleanup by the reviewer', async (context) => {
  const { project, child, state, save } = await fixture(context);
  assert.deepEqual(await pendingReviews(project), []);
  assert.deepEqual(await fs.readdir(state), []);
  const [first, second, nested] = await Promise.all([save(project), save(project), save(child)]);
  assert.deepEqual(new Set(await pendingReviews(project)), new Set([first.file, second.file]));
  assert.deepEqual(await pendingReviews(child), [nested.file]);
  await fs.unlink(first.file);
  assert.deepEqual(await pendingReviews(project), [second.file]);
});

test('a malformed report or directory does not make healthy pending handoffs unreadable', async (context) => {
  const { project, save } = await fixture(context);
  const [available, invalid] = await Promise.all([save(project), save(project)]);
  const id = path.basename(path.dirname(invalid.file));
  const event = { version: 1, command: 'check', directory: project, report: { findings: [] } };
  for (const malformed of [
    { ...event, report: [] },
    { ...event, directory: project + '\0' },
  ]) {
    await fs.writeFile(invalid.file, JSON.stringify(malformed));
    assert.deepEqual(await pendingReviews(project), [available.file]);
    assert.equal(await readPendingReview(project, id), undefined);
  }
});

test('a workspace handoff is visible at the Git root and in the package, but not in a nested repository', async (context) => {
  const { project, child, save } = await fixture(context);
  await fs.mkdir(path.join(project, '.git'));
  const saved = await save(child);
  const id = path.basename(path.dirname(saved.file));
  for (const directory of [project, child]) {
    assert.deepEqual(await pendingReviews(directory), [saved.file]);
    assert.equal((await readPendingReview(directory, id))?.directory, child);
  }
  await fs.mkdir(path.join(child, '.git'));
  assert.deepEqual(await pendingReviews(project), []);
  assert.equal(await readPendingReview(child, id), undefined);
});

test('malformed, hard-linked, and cross-project receipts cannot appear in a prompt', async (context) => {
  const { project, child, save } = await fixture(context);
  const [receipt, foreign] = await Promise.all([save(project), save(child)]);
  await fs.copyFile(foreign.file, receipt.file);
  assert.deepEqual(await pendingReviews(project), []);
  await fs.writeFile(receipt.file, '{');
  assert.deepEqual(await pendingReviews(project), []);
  await fs.unlink(receipt.file);
  await fs.link(foreign.file, receipt.file);
  assert.deepEqual(await pendingReviews(project), []);
  await fs.unlink(receipt.file);
  const inbox = path.dirname(path.dirname(receipt.file));
  await fs.symlink(
    path.dirname(foreign.file),
    path.join(inbox, 'run-1111111111111-abcdef'),
    process.platform === 'win32' ? 'junction' : 'dir',
  );
  assert.deepEqual(await pendingReviews(project), []);
});

test('a receipt swapped for a file whose id rounds to the same number is ignored', async (context) => {
  const { project, save } = await fixture(context);
  const saved = await save(project);
  const [otherId, listedId] = collidingFileIds;
  let openedId = listedId;
  const realLstat = fs.lstat;
  const realOpen = fs.open;
  context.mock.method(fs, 'lstat', async (filename: string, options?: StatOptions) =>
    withFileId(await realLstat(filename, options), listedId),
  );
  context.mock.method(fs, 'open', async (filename: string, flags: number) => {
    const handle = await realOpen(filename, flags);
    const realStat = handle.stat.bind(handle);
    context.mock.method(handle, 'stat', async (options?: StatOptions) => withFileId(await realStat(options), openedId));
    return handle;
  });
  assert.deepEqual(await pendingReviews(project), [saved.file]);
  openedId = otherId;
  assert.deepEqual(await pendingReviews(project), []);
});

test('a workspace still sees its original inbox after a shared repository inbox is added', async (context) => {
  const { project, child, save } = await fixture(context);
  const nested = await save(child);
  await fs.mkdir(path.join(project, '.git'));
  const shared = await save(project);
  assert.deepEqual(new Set(await pendingReviews(child)), new Set([nested.file, shared.file]));
  assert.equal((await readPendingReview(child, path.basename(path.dirname(nested.file))))?.directory, child);
});
