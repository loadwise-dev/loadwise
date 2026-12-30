import assert from 'node:assert/strict';
import { mkdir, mkdtemp, readFile, realpath, rm, symlink, writeFile } from 'node:fs/promises';
import { registerHooks } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { projectCli, readVersion } from '../project-cli.js';

const { version: releaseVersion, scripts } = JSON.parse(
  await readFile(new URL('../../package.json', import.meta.url), 'utf8'),
);
const engineExecutable = process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine';

test('the CLI override is a machine setting', async () => {
  const extension = JSON.parse(await readFile(new URL('../package.json', import.meta.url), 'utf8'));
  assert.equal(extension.contributes.configuration.properties['loadwise.cli'].scope, 'machine');
});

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

async function engineFixture(context) {
  const root = await mkdtemp(path.join(os.tmpdir(), 'loadwise-checkout-'));
  context.after(() => rm(root, { recursive: true, force: true }));
  const override = process.env.LOADWISE_ENGINE_BINARY;
  delete process.env.LOADWISE_ENGINE_BINARY;
  context.after(() => {
    if (override === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = override;
  });
  return root;
}

test('an unpinned checkout requires a built engine or an explicit override', async (context) => {
  const root = await engineFixture(context);
  const checker = await installFixture(root, { version: releaseVersion, scripts });
  assert.equal(await projectCli(root), undefined);

  const engineDirectory = path.join(path.dirname(checker), 'engine', 'bin');
  await mkdir(engineDirectory, { recursive: true });
  const override = path.join(root, engineExecutable);
  await writeFile(override, '', { mode: 0o755 });
  process.env.LOADWISE_ENGINE_BINARY = override;
  assert.equal(await projectCli(root), checker);
  delete process.env.LOADWISE_ENGINE_BINARY;
  await writeFile(path.join(engineDirectory, engineExecutable), '', { mode: 0o755 });
  assert.equal(await projectCli(root), checker);
});

test('an install with engine pins needs its platform binary before it replaces the bundled checkers', async (context) => {
  const root = await engineFixture(context);
  const target = `${process.platform}-${process.arch}`;
  const checker = await installFixture(root, {
    version: releaseVersion,
    loadwiseEngine: { sha256: { [target]: 'dummy' } },
  });
  const messages = [];
  const select = () => projectCli(root, undefined, { log: (message) => messages.push(message) });
  assert.equal(await select(), undefined);
  assert.match(messages.pop(), /platform engine/);
  const engine = path.join(root, 'node_modules', '@loadwise', 'engine-' + target);
  await mkdir(path.join(engine, 'bin'), { recursive: true });
  const name = '@loadwise/engine-' + target;
  const packageFile = path.join(engine, 'package.json');
  await writeFile(packageFile, JSON.stringify({ name, version: releaseVersion }));
  assert.equal(await select(), undefined);
  await writeFile(path.join(engine, 'bin', engineExecutable), '', { mode: 0o755 });
  await writeFile(packageFile, JSON.stringify({ name, version: '0.6.1' }));
  assert.equal(await select(), undefined);
  await writeFile(packageFile, JSON.stringify({ name, version: releaseVersion }));
  assert.equal(await select(), checker);
  await installFixture(root, { version: releaseVersion, scripts });
  assert.equal(await select(), undefined, 'a local checkout cannot use an unpinned platform package');
});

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
    { version: '99.0.0' },
    { engines: { node: '>999' } },
    { bin: { loadwise: 'missing.js' } },
  ]) {
    await installFixture(nested, overrides);
    assert.equal(await projectCli(nested), undefined);
  }
});

test('follows the bundled server version and explains each rejected installation', async (context) => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'loadwise-range-'));
  context.after(() => rm(root, { recursive: true, force: true }));
  await mkdir(path.join(root, '.git'));
  const messages = [];
  const log = (message) => messages.push(message);
  const select = (bundledVersion) => projectCli(root, undefined, { log, bundledVersion });

  const next = await installFixture(root, { version: '0.12.3' });
  assert.equal(await select('broken'), undefined);
  assert.match(messages.pop(), /bundled server version could not be read/);
  assert.equal(await select('0.12.0'), next);
  assert.equal(await select('0.11.4'), undefined);
  assert.match(messages.pop(), /0\.12\.3 is newer than the bundled server 0\.11\.4/);

  const releaseCandidate = `${releaseVersion.split('-')[0]}-test.1`;
  const candidate = await installFixture(root, { version: releaseCandidate });
  assert.equal(await select(releaseCandidate), candidate, 'a prerelease matches the server of the same version');

  await installFixture(root, { version: '0.5.1' });
  assert.equal(await select('0.11.0'), undefined);
  assert.match(messages.pop(), /older than 0\.6\.0/);

  await installFixture(root, { version: '0.9.0-beta.1' });
  assert.equal(await select('0.11.0'), undefined);
  assert.match(messages.pop(), /0\.9\.0-beta\.1 is older than 0\.6\.0 or a prerelease/);

  await installFixture(root, { engines: { node: '>999' } });
  assert.equal(await select('0.11.0'), undefined);
  assert.match(messages.pop(), /needs Node >999/);

  // The bundled server runs on this editor's Node whatever its engines field says, so the same floor is no worse.
  const sameFloor = await installFixture(root, { engines: { node: '>999' } });
  const withFloor = (bundledNodeRange) =>
    projectCli(root, undefined, { log, bundledVersion: '0.11.0', bundledNodeRange });
  assert.equal(await withFloor('>999'), sameFloor);
  assert.equal(await withFloor('>=1000.0.0'), sameFloor);
  assert.equal(await withFloor('>=22.0.0'), undefined);
  assert.match(messages.pop(), /needs Node >999/);

  await installFixture(root, { bin: { loadwise: '../../outside.js' } });
  await writeFile(path.join(root, 'outside.js'), '');
  assert.equal(await select('0.11.0'), undefined);
  assert.match(messages.pop(), /outside the package/);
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
  // CI tests the client before building the server. Stub only the source checkout's server module.
  const workspaceModule = new URL('../../dist/lib/shared/workspaces.js', import.meta.url).href;
  const hooks = registerHooks({
    resolve(specifier, options, next) {
      if (specifier !== workspaceModule) return next(specifier, options);
      const source = `import path from 'node:path';
        export const isWorkspaceMember = (root, folder) => folder === path.join(root, 'packages', 'member');`;
      return { url: 'data:text/javascript,' + encodeURIComponent(source), shortCircuit: true };
    },
  });
  context.after(() => hooks.deregister());
  assert.equal(await projectCli(member), checker);
  assert.equal(await projectCli(independent), undefined);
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

test('a missing or unparsable manifest has no version instead of throwing', async (context) => {
  const directory = await mkdtemp(path.join(os.tmpdir(), 'loadwise-version-'));
  context.after(() => rm(directory, { recursive: true, force: true }));
  const broken = path.join(directory, 'broken.json');
  const valid = path.join(directory, 'valid.json');
  await writeFile(broken, '{ "version": ');
  await writeFile(valid, '{ "version": "1.2.3" }');
  assert.equal(await readVersion(pathToFileURL(valid).href), '1.2.3');
  assert.equal(await readVersion(pathToFileURL(broken).href), undefined);
  assert.equal(await readVersion(pathToFileURL(path.join(directory, 'absent.json')).href), undefined);
});
