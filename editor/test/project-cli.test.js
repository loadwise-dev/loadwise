import assert from 'node:assert/strict';
import { mkdir, mkdtemp, readFile, realpath, rm, symlink, writeFile } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { projectCli } from '../project-cli.js';

const { version: releaseVersion } = JSON.parse(await readFile(new URL('../../package.json', import.meta.url), 'utf8'));

async function installFixture(root, overrides = {}) {
  const directory = path.join(root, 'node_modules', 'loadwise');
  await mkdir(directory, { recursive: true });
  await writeFile(
    path.join(directory, 'package.json'),
    JSON.stringify({
      name: 'loadwise',
      version: '0.6.1',
      bin: { loadwise: 'checker.js' },
      ...overrides,
    }),
  );
  const checker = path.join(directory, 'checker.js');
  await writeFile(checker, '');
  return realpath(checker);
}

test('selects the nearest compatible project installation, including hoisted dependencies', async (context) => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'loadwise-project-'));
  context.after(() => rm(root, { recursive: true, force: true }));
  const nested = path.join(root, 'packages', 'app');
  await mkdir(nested, { recursive: true });
  await mkdir(path.join(root, '.git'));
  assert.equal(await projectCli(nested), undefined);
  const hoisted = await installFixture(root);
  assert.equal(await projectCli(nested), hoisted);
  const local = await installFixture(nested, { version: releaseVersion });
  assert.equal(
    await projectCli(nested),
    local,
    `Release ${releaseVersion} was rejected as a project CLI. Verify its report compatibility before adjusting the supported range.`,
  );

  for (const version of ['0.9.0-rc.1', '0.9.0', '0.10.5', '0.11.0']) {
    const compatible = await installFixture(nested, { version });
    assert.equal(await projectCli(nested), compatible, version);
  }

  for (const overrides of [
    { version: '0.5.1' },
    { version: '0.9.0-beta.1' },
    { version: '0.9.1-rc.1' },
    { version: '0.11.0-rc.1' },
    { version: '0.12.0' },
    { engines: { node: '>999' } },
    { bin: { loadwise: 'missing.js' } },
  ]) {
    await installFixture(nested, overrides);
    assert.equal(await projectCli(nested), undefined);
  }
});

test('stops at the opened repository, including a worktree with a .git file', async (context) => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'loadwise-boundary-'));
  context.after(() => rm(root, { recursive: true, force: true }));
  await installFixture(root);
  const checkout = path.join(root, 'checkout');
  await mkdir(checkout);
  await writeFile(path.join(checkout, '.git'), 'gitdir: ../metadata');
  assert.equal(await projectCli(checkout), undefined);
});

test('an exported workspace without Git only uses a hoisted package for a declared member', async (context) => {
  const root = await realpath(await mkdtemp(path.join(os.tmpdir(), 'loadwise-workspace-')));
  context.after(() => rm(root, { recursive: true, force: true }));
  const checker = await installFixture(root);
  const member = path.join(root, 'packages', 'member');
  const independent = path.join(root, 'independent');
  await mkdir(member, { recursive: true });
  await mkdir(independent);
  const isMember = (candidate, folder) => candidate === root && folder === member;
  assert.equal(await projectCli(member, isMember), checker);
  assert.equal(await projectCli(independent, isMember), undefined);
});

test('resolves linked package installations and selects only relative entries inside the resolved package', async (context) => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'loadwise-linked-'));
  context.after(() => rm(root, { recursive: true, force: true }));
  const store = path.join(root, 'store');
  const checker = await installFixture(store);
  const installed = path.dirname(checker);
  await mkdir(path.join(root, 'node_modules'));
  await symlink(installed, path.join(root, 'node_modules', 'loadwise'), 'junction');
  assert.equal(await projectCli(root), checker);

  const siblingChecker = await installFixture(path.join(root, 'sibling'));
  await symlink(path.dirname(siblingChecker), path.join(installed, 'linked-directory'), 'junction');
  for (const entry of [checker, path.relative(installed, siblingChecker), 'linked-directory/checker.js']) {
    await installFixture(store, { bin: { loadwise: entry } });
    assert.equal(await projectCli(root), undefined);
  }
});
