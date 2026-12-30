import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { promisify } from 'node:util';
import {
  editorServerCli,
  editorServerVersion,
  ensureEditorServer,
  stageCheckoutEngine,
} from '../../lib/editor/setup-server.js';
import { packageManifest } from '../../lib/shared/package-root.js';
import { resolveEngineBinary } from '../../lib/shared/system/engine-binary.js';
import { tempDirectory } from '../shared/temp-project.js';
import { installEditorServerFixture, writeFixtureEngine } from './setup-server-fixture.js';

const execute = promisify(execFile);
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('registered server recognition follows platform path casing without accepting a sibling CLI', () => {
  const server = editorServerCli();
  const alternate = server.replace('node_modules', 'NODE_MODULES');
  assert.equal(editorServerVersion(server), packageManifest.version);
  assert.equal(editorServerVersion(alternate), process.platform === 'win32' ? packageManifest.version : null);
  if (process.platform === 'win32') assert.equal(editorServerVersion(server.toLowerCase()), packageManifest.version);
  assert.equal(editorServerVersion(server + '.old'), null);
});

test('a checkout stages a standalone engine that works without the original build', async (context) => {
  const checkout = tempDirectory(context, 'loadwise-checkout-');
  const installed = tempDirectory(context, 'loadwise-installed-');
  const original = process.env;
  process.env = {};
  context.after(() => {
    process.env = original;
  });
  const lookup = { packageRoot: installed, environment: {}, cwd: installed };
  await fs.writeFile(path.join(installed, 'package.json'), JSON.stringify(packageManifest));
  await fs.mkdir(path.join(checkout, 'engine'));
  await fs.writeFile(path.join(checkout, 'engine/go.mod'), 'module test');
  assert.equal(resolveEngineBinary(lookup, false), undefined);
  await assert.rejects(stageCheckoutEngine(checkout, installed), /build:engine/);
  const built = writeFixtureEngine(checkout);
  process.env.LOADWISE_ENGINE_BINARY = built;
  await stageCheckoutEngine(checkout, installed);
  const staged = resolveEngineBinary(lookup);
  assert.ok(staged.startsWith(installed + path.sep));
  if (process.platform !== 'win32') await fs.access(staged, fs.constants.X_OK);
  await fs.writeFile(built, 'rebuilt');
  assert.equal(await fs.readFile(staged, 'utf8'), 'build');
});

test('setup never hands a language client an incomplete or mismatched cached server', async (context) => {
  const home = tempDirectory(context, 'loadwise-incomplete-server-');
  const npmCli = path.join(home, 'npm-cli.js');
  await fs.writeFile(npmCli, 'process.exitCode = 1;');
  context.mock.method(os, 'homedir', () => home);
  const original = process.env;
  process.env = { HOME: home, XDG_DATA_HOME: home, LOCALAPPDATA: home, npm_execpath: npmCli };
  context.after(() => {
    process.env = original;
  });
  const entry = editorServerCli();
  assert.ok(entry.startsWith(home + path.sep));
  const root = path.resolve(entry, '../../..');
  const metadata = path.join(root, 'package.json');
  const server = path.join(root, 'dist/lib/editor/language-server.js');
  await fs.mkdir(path.dirname(entry), { recursive: true });
  await fs.writeFile(entry, 'ready');
  await fs.writeFile(metadata, JSON.stringify({ name: packageManifest.name, version: '0.0.1' }));
  await assert.rejects(ensureEditorServer(), /missing or unreadable/);
  await fs.mkdir(path.dirname(server), { recursive: true });
  await fs.writeFile(server, 'ready');
  writeFixtureEngine(root);
  await assert.rejects(ensureEditorServer(), /version differs/);
  await fs.writeFile(metadata, JSON.stringify({ name: packageManifest.name, version: packageManifest.version }));
  assert.equal((await ensureEditorServer()).args[0], entry);

  // A release can follow a source build with the same version and a different engine.
  const originalPins = Object.getOwnPropertyDescriptor(packageManifest, 'loadwiseEngine');
  context.after(() => {
    if (originalPins) Object.defineProperty(packageManifest, 'loadwiseEngine', originalPins);
    else Reflect.deleteProperty(packageManifest, 'loadwiseEngine');
  });
  Object.assign(packageManifest, { loadwiseEngine: { sha256: { test: 'release' } } });
  await assert.rejects(ensureEditorServer(), /package is inconsistent/);
});

test('stdio setup retries failed installs, atomically shares a version, and writes only launch JSON', async (context) => {
  const scratch = tempDirectory(context, 'loadwise-stdio-setup-');
  const npmCli = path.join(scratch, 'npm-cli.js');
  const env = { ...process.env, HOME: scratch, XDG_DATA_HOME: scratch, LOCALAPPDATA: scratch, npm_execpath: npmCli };
  const setup = () => execute(process.execPath, [cli, 'editor', 'setup', '--editor', 'stdio'], { cwd: scratch, env });
  await fs.writeFile(npmCli, 'process.exitCode = 1;');
  await assert.rejects(setup);
  await fs.writeFile(
    npmCli,
    installEditorServerFixture + "fs.writeFileSync(path.join(root, 'dist/lib/editor/language-server.js'), '');",
  );
  await assert.rejects(setup, /incomplete/);
  await fs.writeFile(npmCli, installEditorServerFixture + "console.log('npm chatter');");
  const [first, second] = await Promise.all([setup(), setup()]);
  assert.equal(first.stdout, second.stdout);
  const settings = JSON.parse(first.stdout);
  assert.equal(settings.command, process.execPath);
  assert.deepEqual(settings.args.slice(1), ['lsp', '--stdio']);
  assert.ok(path.isAbsolute(settings.args[0]));
  assert.equal(await fs.readFile(settings.args[0], 'utf8'), 'ready');
  await fs.writeFile(npmCli, 'process.exitCode = 1;');
  assert.equal((await setup()).stdout, first.stdout);
});
