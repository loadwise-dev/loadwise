import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import semver from 'semver';
import { doctorRuntime } from '../../lib/editor/doctor-runtime.js';
import { editorServerCli } from '../../lib/editor/setup-server.js';
import { packageManifest } from '../../lib/shared/package-root.js';
import { tempDirectory } from '../shared/temp-project.js';
import { writeFixtureEngine } from './setup-server-fixture.js';

function isolatedHome(context: TestContext) {
  const home = tempDirectory(context, 'loadwise-doctor-runtime-');
  context.mock.method(os, 'homedir', () => home);
  const original = process.env;
  process.env = { HOME: home, USERPROFILE: home, LOCALAPPDATA: home, XDG_DATA_HOME: home, PATH: '' };
  context.after(() => {
    process.env = original;
  });
  return home;
}

test('runtime checks find setup prerequisites without executing tools or changing the user directory', (context) => {
  const home = isolatedHome(context);
  const node = path.join(home, process.platform === 'win32' ? 'node.exe' : 'node');
  const npm = path.join(home, 'npm-cli.js');
  const missing = doctorRuntime();
  assert.equal(missing.nodePath.status, 'missing');
  assert.match(missing.nodePath.reason ?? '', /PATH/);
  assert.equal(missing.server.status, 'missing');
  assert.match(missing.server.reason ?? '', /VSIX/);
  assert.deepEqual(fs.readdirSync(home), []);
  fs.writeFileSync(node, '', { mode: 0o755 });
  fs.writeFileSync(npm, 'throw new Error("must not run npm");');
  process.env.PATH = [home, path.dirname(process.execPath)].join(path.delimiter);
  process.env.npm_execpath = npm;
  assert.equal(doctorRuntime().nodePath.status, 'invalid');
  fs.writeFileSync(node, 'untrusted executable');
  assert.equal(doctorRuntime().nodePath.status, 'unverified');
  fs.unlinkSync(node);
  const report = doctorRuntime();
  // CI also runs on cached Node releases below the supported minimum.
  const supported = semver.satisfies(process.versions.node, packageManifest.engines.node);
  assert.equal(report.nodePath.status, supported ? 'available' : 'incompatible');
  assert.equal(report.nodePath.version, process.versions.node);
  assert.equal(report.npm.status, 'available');
  assert.doesNotMatch(JSON.stringify(report), /loadwise-doctor-runtime-/);
});

test('relative Node entries resolve from the selected task workspace in PATH order', (context) => {
  const home = isolatedHome(context);
  const tools = path.join(home, 'workspace-tools');
  fs.mkdirSync(tools);
  fs.writeFileSync(path.join(tools, process.platform === 'win32' ? 'node.exe' : 'node'), 'untrusted', { mode: 0o755 });
  process.env.PATH = 'workspace-tools';
  assert.equal(doctorRuntime(home).nodePath.status, 'unverified');
  process.env.PATH += path.delimiter + path.dirname(process.execPath);
  assert.equal(doctorRuntime(home).nodePath.status, 'unverified');
  assert.equal(doctorRuntime(tools).nodePath.version, process.versions.node);
});

test('npm detection follows the platform-specific lookup used by server setup', (context) => {
  const home = isolatedHome(context);
  process.env.PATH = home;
  const windows = process.platform === 'win32';
  const candidate = windows ? path.join(home, 'node_modules/npm/bin/npm-cli.js') : path.join(home, 'npm');
  // Ignore a working npm beside the test runner to exercise the PATH fallback.
  const stat = fs.statSync;
  const bundled = path.join(path.dirname(process.execPath), 'node_modules/npm/bin/npm-cli.js');
  context.mock.method(fs, 'statSync', (file: unknown, ...options: unknown[]) =>
    file === bundled ? undefined : Reflect.apply(stat, fs, [file, ...options]),
  );
  assert.equal(doctorRuntime().npm.status, 'missing');
  fs.mkdirSync(path.dirname(candidate), { recursive: true });
  fs.writeFileSync(candidate, 'throw new Error("must not run npm");', { mode: 0o644 });
  if (!windows) {
    assert.equal(doctorRuntime().npm.status, 'missing');
    fs.chmodSync(candidate, 0o755);
  }
  assert.equal(doctorRuntime().npm.status, 'available');
  if (!windows) {
    process.env.PATH = path.relative(process.cwd(), home);
    assert.equal(doctorRuntime().npm.status, 'missing');
  }
});

test('per-user server health distinguishes incomplete files and mismatched versions without printing private data', (context) => {
  const home = isolatedHome(context);
  const cli = editorServerCli();
  assert.ok(cli.startsWith(home + path.sep));
  const root = path.resolve(path.dirname(cli), '../..');
  const manifest = path.join(root, 'package.json');
  const module = path.join(root, 'dist/lib/editor/language-server.js');
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  fs.writeFileSync(cli, 'throw new Error("must not run Loadwise");');
  fs.writeFileSync(manifest, JSON.stringify(packageManifest));
  assert.equal(doctorRuntime().server.status, 'incomplete');
  fs.mkdirSync(path.dirname(module), { recursive: true });
  fs.writeFileSync(module, 'export {};');
  writeFixtureEngine(root);
  assert.deepEqual(doctorRuntime().server, { status: 'available', version: packageManifest.version });
  fs.writeFileSync(manifest, JSON.stringify({ name: packageManifest.name, version: '0.0.1' }));
  assert.equal(doctorRuntime().server.status, 'mismatch');
  fs.writeFileSync(manifest, '{private metadata');
  const broken = doctorRuntime().server;
  assert.equal(broken.status, 'incomplete');
  assert.match(broken.reason ?? '', /editor setup/);
  assert.doesNotMatch(JSON.stringify(broken), /loadwise-doctor-runtime-|private metadata/);
});

test('doctor verifies the installed engine for a pinned server without writing a stamp', (context) => {
  const home = isolatedHome(context);
  const cache = path.join(home, 'cache');
  process.env.LOADWISE_SCAN_CACHE_ROOT = cache;
  const cli = editorServerCli();
  const root = path.resolve(cli, '../../..');
  const languageServer = path.join(root, 'dist/lib/editor/language-server.js');
  const platform = process.platform + '-' + process.arch;
  const engineName = '@loadwise/engine-' + platform;
  const engine = path.join(root, 'node_modules', engineName);
  const executable = path.join(engine, 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
  const contents = 'stand-in engine';
  const sha256 = { [platform]: createHash('sha256').update(contents).digest('hex') };
  const metadata = { name: packageManifest.name, version: packageManifest.version, loadwiseEngine: { sha256 } };
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  fs.writeFileSync(cli, 'ready');
  fs.mkdirSync(path.dirname(languageServer), { recursive: true });
  fs.writeFileSync(languageServer, 'ready');
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify(metadata));
  assert.equal(doctorRuntime().server.status, 'incomplete');

  fs.mkdirSync(path.dirname(executable), { recursive: true });
  fs.writeFileSync(path.join(engine, 'package.json'), JSON.stringify({ name: engineName, version: metadata.version }));
  fs.writeFileSync(executable, contents, { mode: 0o755 });
  assert.equal(doctorRuntime().server.status, 'available');
  assert.equal(fs.existsSync(cache), false);
  fs.writeFileSync(executable, 'damaged');
  assert.equal(doctorRuntime().server.status, 'incomplete');
});
