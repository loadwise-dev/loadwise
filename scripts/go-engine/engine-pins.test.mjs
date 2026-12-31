import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import zlib from 'node:zlib';
import { localCommandTimeoutMs, releaseTargets } from './common.mjs';
import { checkRelease, injectPins, packedManifest, tarballName } from './engine-pins.mjs';
import { enginePackageName, engineBinaryRelativePath } from './platform-binary.mjs';

const version = '1.2.3';
const script = path.join(import.meta.dirname, 'engine-pins.mjs');
const npmTimeoutMs = 120_000;
const tarBlockSize = 512;
const executableMode = 0o755;
const plainMode = 0o644;

const keyOf = ({ platform, arch }) => `${platform}-${arch}`;
const binaryOf = (target) => Buffer.from(`engine for ${keyOf(target)}`);
const sha256 = (contents) => createHash('sha256').update(contents).digest('hex');

function pinsFor(pinnedVersion = version) {
  return {
    optionalDependencies: Object.fromEntries(
      releaseTargets.map(({ platform, arch }) => [enginePackageName(platform, arch), pinnedVersion]),
    ),
    loadwiseEngine: {
      sha256: Object.fromEntries(releaseTargets.map((target) => [keyOf(target), sha256(binaryOf(target))])),
    },
  };
}

function parentManifest() {
  return {
    name: 'loadwise',
    version,
    files: ['index.js'],
    optionalDependencies: { '@ast-grep/cli-linux-x64-gnu': '0.51.4' },
  };
}

function scratch(context) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-engine-pins-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  return root;
}

/** A gzipped tarball as `npm pack` lays it out: every entry under package/. */
function writeTarball(file, entries) {
  const blocks = [];
  for (const { name, contents, mode = plainMode } of entries) {
    const header = Buffer.alloc(tarBlockSize);
    header.write(`package/${name}`, 0);
    header.write(mode.toString(8).padStart(7, '0'), 100);
    header.write(contents.length.toString(8).padStart(11, '0'), 124);
    header.write('0', 156);
    const padding = (tarBlockSize - (contents.length % tarBlockSize)) % tarBlockSize;
    blocks.push(header, contents, Buffer.alloc(padding));
  }
  blocks.push(Buffer.alloc(tarBlockSize * 2));
  fs.writeFileSync(file, zlib.gzipSync(Buffer.concat(blocks)));
}

function writeChild(
  folder,
  target,
  { manifest = {}, contents = binaryOf(target), mode = executableMode, license = 'license', notices = 'notices' } = {},
) {
  const name = enginePackageName(target.platform, target.arch);
  writeTarball(path.join(folder, tarballName(name, version)), [
    {
      name: 'package.json',
      contents: Buffer.from(JSON.stringify({ name, version, os: [target.platform], cpu: [target.arch], ...manifest })),
    },
    { name: engineBinaryRelativePath(target.platform), contents, mode },
    ...(license === null ? [] : [{ name: 'LICENSE', contents: Buffer.from(license) }]),
    ...(notices === null ? [] : [{ name: 'THIRD-PARTY-NOTICES.txt', contents: Buffer.from(notices) }]),
  ]);
}

/** A folder as go-engine.yml uploads it, and a packed loadwise that pins it. `change` breaks one of them. */
function release(context, change = () => {}) {
  const folder = scratch(context);
  const pins = pinsFor();
  const manifest = injectPins(parentManifest(), pins);
  for (const target of releaseTargets) writeChild(folder, target);
  change({ folder, manifest, pins });
  fs.writeFileSync(path.join(folder, 'engine-pins.json'), JSON.stringify(pins));
  const tarball = path.join(folder, tarballName('loadwise', version));
  writeTarball(tarball, [{ name: 'package.json', contents: Buffer.from(JSON.stringify(manifest)) }]);
  return { folder, tarball };
}

const linux = releaseTargets.find((target) => keyOf(target) === 'linux-x64');
const windows = releaseTargets.find((target) => keyOf(target) === 'win32-x64');

test('injection pins the six engine packages at the exact loadwise version and keeps the other optional dependencies', () => {
  const pins = pinsFor();
  const manifest = injectPins(parentManifest(), pins);
  assert.deepEqual(manifest.optionalDependencies, {
    '@ast-grep/cli-linux-x64-gnu': '0.51.4',
    '@loadwise/engine-win32-x64': version,
    '@loadwise/engine-win32-arm64': version,
    '@loadwise/engine-linux-x64': version,
    '@loadwise/engine-linux-arm64': version,
    '@loadwise/engine-darwin-x64': version,
    '@loadwise/engine-darwin-arm64': version,
  });
  assert.deepEqual(manifest.loadwiseEngine, pins.loadwiseEngine);
  assert.deepEqual(injectPins(manifest, pins), manifest);
  assert.equal(parentManifest().loadwiseEngine, undefined);
});

test('injection refuses pins that are incomplete, of another version, malformed or more than the six targets', () => {
  const missing = pinsFor();
  delete missing.optionalDependencies['@loadwise/engine-darwin-arm64'];
  assert.throws(() => injectPins(parentManifest(), missing), /engine-darwin-arm64 at undefined.*exactly 1\.2\.3/);
  assert.throws(() => injectPins(parentManifest(), pinsFor('1.2.4')), /at 1\.2\.4.*exactly 1\.2\.3/);
  assert.throws(() => injectPins(parentManifest(), pinsFor('^1.2.3')), /exactly 1\.2\.3/);
  const unhashed = pinsFor();
  unhashed.loadwiseEngine.sha256['linux-arm64'] = 'abc';
  assert.throws(() => injectPins(parentManifest(), unhashed), /no SHA-256 for linux-arm64/);
  const extra = pinsFor();
  extra.optionalDependencies['@loadwise/engine-freebsd-x64'] = version;
  assert.throws(() => injectPins(parentManifest(), extra), /more than the six release targets/);
  assert.throws(() => injectPins(parentManifest(), {}), /exactly 1\.2\.3/);
});

test('a release whose packed loadwise and six packed children match the pins passes', (context) => {
  const { folder, tarball } = release(context);
  assert.equal(checkRelease(tarball, folder), version);
});

test('packed engine packages must include the license and third-party notices', (context) => {
  for (const [options, expected] of [
    [{ license: null }, /engine-linux-x64.*LICENSE/],
    [{ license: '' }, /engine-linux-x64.*LICENSE/],
    [{ notices: null }, /engine-linux-x64.*THIRD-PARTY-NOTICES\.txt/],
    [{ notices: '  \n' }, /engine-linux-x64.*THIRD-PARTY-NOTICES\.txt/],
  ]) {
    const { folder, tarball } = release(context, ({ folder: packages }) => writeChild(packages, linux, options));
    assert.throws(() => checkRelease(tarball, folder), expected);
  }
});

test('a packed loadwise that does not list every engine package at its exact version fails', (context) => {
  for (const [change, expected] of [
    [({ manifest }) => delete manifest.optionalDependencies['@loadwise/engine-linux-x64'], /lists the engine packages/],
    [
      ({ manifest }) => (manifest.optionalDependencies['@loadwise/engine-linux-x64'] = `^${version}`),
      /lists the engine/,
    ],
    [({ manifest }) => (manifest.optionalDependencies['@loadwise/engine-sunos-x64'] = version), /lists the engine/],
    [({ manifest }) => (manifest.loadwiseEngine.sha256['linux-x64'] = '0'.repeat(64)), /loadwise 1\.2\.3 pins/],
    [({ manifest }) => delete manifest.loadwiseEngine, /loadwise 1\.2\.3 pins undefined/],
    [({ manifest }) => (manifest.version = '1.2.4'), /needs exactly 1\.2\.4/],
  ]) {
    const { folder, tarball } = release(context, change);
    assert.throws(() => checkRelease(tarball, folder), expected);
  }
});

test('a packed child that is not the pinned, executable binary of its platform fails', (context) => {
  for (const [options, target, expected] of [
    [{ contents: Buffer.from('another build') }, linux, /engine-linux-x64 holds a binary with SHA-256 .* pins/],
    [{ mode: plainMode }, linux, /mode 644 and would not start/],
    [
      { manifest: { version: '1.2.2' } },
      linux,
      /engine-linux-x64@1\.2\.2, expected @loadwise\/engine-linux-x64@1\.2\.3/,
    ],
    [{ manifest: { name: '@loadwise/engine-linux-arm64' } }, linux, /expected @loadwise\/engine-linux-x64@1\.2\.3/],
    [{ manifest: { scripts: { postinstall: 'node x.js' } } }, linux, /carries npm scripts/],
    [{ manifest: { os: ['linux', 'darwin'] } }, linux, /must install only on linux x64/],
  ]) {
    const { folder, tarball } = release(context, ({ folder: packages }) => writeChild(packages, target, options));
    assert.throws(() => checkRelease(tarball, folder), expected);
  }
  // Windows has no executable bit to keep.
  const plain = release(context, ({ folder: packages }) => writeChild(packages, windows, { mode: plainMode }));
  assert.equal(checkRelease(plain.tarball, plain.folder), version);
  const missing = release(context, ({ folder: packages }) =>
    fs.rmSync(path.join(packages, tarballName('@loadwise/engine-darwin-x64', version))),
  );
  assert.throws(() => checkRelease(missing.tarball, missing.folder), /ENOENT.*loadwise-engine-darwin-x64-1\.2\.3\.tgz/);
});

function run(...args) {
  return spawnSync(process.execPath, [script, ...args], {
    encoding: 'utf8',
    windowsHide: true,
    timeout: localCommandTimeoutMs,
  });
}

test('the command injects into the named package.json and reports a failed check', (context) => {
  const { folder, tarball } = release(context);
  const packageFile = path.join(folder, 'package.json');
  fs.writeFileSync(packageFile, JSON.stringify(parentManifest()));
  const injected = run('--inject', path.join(folder, 'engine-pins.json'), '--package', packageFile);
  assert.equal(injected.status, 0, injected.stderr);
  assert.deepEqual(JSON.parse(fs.readFileSync(packageFile, 'utf8')), injectPins(parentManifest(), pinsFor()));
  assert.equal(run('--check', tarball, folder).status, 0);
  writeChild(folder, linux, { contents: Buffer.from('another build') });
  const failed = run('--check', tarball, folder);
  assert.equal(failed.status, 1);
  assert.match(failed.stderr, /Error: @loadwise\/engine-linux-x64 holds a binary/);
  assert.equal(run().status, 1);
});

// npm-cli.js sits beside node on Windows and under ../lib on Linux and macOS.
const npmCli = [
  process.env.npm_execpath,
  path.join(path.dirname(process.execPath), 'node_modules', 'npm', 'bin', 'npm-cli.js'),
  path.join(path.dirname(process.execPath), '..', 'lib', 'node_modules', 'npm', 'bin', 'npm-cli.js'),
].find((file) => file && path.basename(file) === 'npm-cli.js' && fs.existsSync(file));

test(
  'the tarball npm packs after injection lists the six engine packages at the exact version',
  { skip: !npmCli && 'npm is not installed beside this Node' },
  (context) => {
    const { folder } = release(context);
    const parent = path.join(folder, 'parent');
    fs.mkdirSync(parent);
    fs.writeFileSync(path.join(parent, 'index.js'), '');
    fs.writeFileSync(path.join(parent, 'package.json'), JSON.stringify(parentManifest()));
    const injected = run(
      '--inject',
      path.join(folder, 'engine-pins.json'),
      '--package',
      path.join(parent, 'package.json'),
    );
    assert.equal(injected.status, 0, injected.stderr);
    const packed = path.join(folder, 'packed');
    fs.mkdirSync(packed);
    const pack = spawnSync(
      process.execPath,
      [npmCli, 'pack', '--ignore-scripts', '--offline', '--no-update-notifier', '--pack-destination', packed],
      {
        cwd: parent,
        encoding: 'utf8',
        windowsHide: true,
        timeout: npmTimeoutMs,
        env: { ...process.env, npm_config_cache: path.join(folder, 'npm-cache') },
      },
    );
    assert.equal(pack.status, 0, pack.stderr);
    const tarball = path.join(packed, tarballName('loadwise', version));
    const manifest = packedManifest(tarball);
    for (const { platform, arch } of releaseTargets)
      assert.equal(manifest.optionalDependencies[enginePackageName(platform, arch)], version);
    assert.equal(Object.keys(manifest.loadwiseEngine.sha256).length, releaseTargets.length);
    assert.equal(checkRelease(tarball, folder), version);
  },
);
