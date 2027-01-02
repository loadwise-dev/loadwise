import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { test, type TestContext } from 'node:test';
import { goCheck } from '../../bin/go-check.js';
import { packagePath } from '../../lib/shared/package-root.js';
import {
  EngineInstallError,
  forgetInstalledEngines,
  resolveEngineBinary,
  type EngineLookup,
} from '../../lib/shared/system/engine-binary.js';
import { tempProject } from './temp-project.js';

const version = '1.2.3';
const releaseTargets: { platform: NodeJS.Platform; arch: string }[] = [
  { platform: 'win32', arch: 'x64' },
  { platform: 'win32', arch: 'arm64' },
  { platform: 'linux', arch: 'x64' },
  { platform: 'linux', arch: 'arm64' },
  { platform: 'darwin', arch: 'x64' },
  { platform: 'darwin', arch: 'arm64' },
];
const supportedPlatforms = 'darwin-arm64, darwin-x64, linux-arm64, linux-x64, win32-arm64, win32-x64';
const packagingScripts = [
  'package-platforms.mjs',
  'engine-pins.mjs',
  'common.mjs',
  'platform-binary.mjs',
  'release-pins.mjs',
];
// The real notices need a Go binary and its module cache, and these binaries are stand-ins.
const noticesStub = 'export const engineNotices = () => "notices";';

function sha256(contents: string): string {
  return createHash('sha256').update(contents).digest('hex');
}

function executableName(platform: string): string {
  return platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine';
}

interface InstallOptions {
  platform?: NodeJS.Platform;
  arch?: string;
  installedVersion?: string;
  contents?: string;
  /** The hash loadwise pins for the installed platform; the binary's own unless a test breaks it. */
  pinned?: string | null;
  withBinary?: boolean;
}

/** A loadwise package whose node_modules holds the engine package of one platform, as npm installs it. */
function install(context: TestContext, options: InstallOptions = {}) {
  const {
    platform = 'linux',
    arch = 'x64',
    installedVersion = version,
    contents = 'engine',
    withBinary = true,
  } = options;
  const name = `@loadwise/engine-${platform}-${arch}`;
  const binaryFile = `node_modules/${name}/bin/${executableName(platform)}`;
  const pins = Object.fromEntries(
    releaseTargets.map((target) => [`${target.platform}-${target.arch}`, sha256('other')]),
  );
  if (options.pinned === null) delete pins[`${platform}-${arch}`];
  else pins[`${platform}-${arch}`] = options.pinned ?? sha256(contents);
  const root = tempProject(context, {
    'package.json': JSON.stringify({ name: 'loadwise', version, loadwiseEngine: { sha256: pins } }),
    [`node_modules/${name}/package.json`]: JSON.stringify({ name, version: installedVersion }),
    ...(withBinary && { [binaryFile]: contents }),
  });
  const environment: NodeJS.ProcessEnv = { LOADWISE_SCAN_CACHE_ROOT: path.join(root, 'cache') };
  const lookup: EngineLookup = { packageRoot: root, environment, cwd: root, platform, arch };
  return { root, binary: path.join(root, binaryFile), environment, lookup };
}

function runScript(root: string, name: string, ...args: string[]): void {
  const result = spawnSync(process.execPath, [path.join('scripts', 'go-engine', name), ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, GITHUB_REF_TYPE: '' },
  });
  assert.equal(result.status, 0, result.stderr);
}

test('a directory cannot serve as a configured binary or hide the installed engine', (context) => {
  const { root, binary, lookup } = install(context);
  const directory = path.join(root, 'engine', 'bin', executableName('linux'));
  fs.mkdirSync(directory, { recursive: true });
  assert.equal(resolveEngineBinary(lookup), binary);
  lookup.environment.LOADWISE_ENGINE_BINARY = directory;
  assert.equal(resolveEngineBinary(lookup, false), undefined);
  assert.throws(() => resolveEngineBinary(lookup), EngineInstallError);
});

test('a stamp path occupied by a directory leaves no temporary files and still verifies the binary', (context) => {
  const { root, binary, lookup } = install(context);
  const directory = path.join(root, 'cache', 'engine-verified');
  const stamp = sha256(binary).slice(0, 32) + '.json';
  fs.mkdirSync(path.join(directory, stamp), { recursive: true });
  assert.equal(resolveEngineBinary(lookup), binary);
  assert.deepEqual(fs.readdirSync(directory), [stamp]);
  forgetInstalledEngines();
  fs.writeFileSync(binary, 'replaced');
  assert.throws(() => resolveEngineBinary(lookup), EngineInstallError);
});

test('every release platform resolves the package the release scripts write, against the pins they inject', (context) => {
  const files: Record<string, string> = {
    'package.json': JSON.stringify({ name: 'loadwise', version, license: 'Apache-2.0' }),
    LICENSE: 'license',
    'scripts/go-engine/notices.mjs': noticesStub,
  };
  for (const name of packagingScripts)
    files[`scripts/go-engine/${name}`] = fs.readFileSync(packagePath('scripts', 'go-engine', name), 'utf8');
  for (const { platform, arch } of releaseTargets)
    files[`engine/bin/${platform}-${arch}/${executableName(platform)}`] = `engine for ${platform}-${arch}`;
  const root = tempProject(context, files);
  runScript(root, 'package-platforms.mjs', '--out', 'packages');
  runScript(root, 'engine-pins.mjs', '--inject', path.join('packages', 'engine-pins.json'));
  const scope = path.join(root, 'node_modules', '@loadwise');
  fs.mkdirSync(scope, { recursive: true });
  for (const { platform, arch } of releaseTargets)
    fs.renameSync(path.join(root, 'packages', `${platform}-${arch}`), path.join(scope, `engine-${platform}-${arch}`));

  const environment = { LOADWISE_SCAN_CACHE_ROOT: path.join(root, 'cache') };
  for (const { platform, arch } of releaseTargets) {
    const binary = resolveEngineBinary({ packageRoot: root, environment, cwd: root, platform, arch });
    assert.equal(binary, path.join(scope, `engine-${platform}-${arch}`, 'bin', executableName(platform)));
    assert.equal(fs.readFileSync(binary, 'utf8'), `engine for ${platform}-${arch}`);
  }
});

test('a platform without an installed engine package names the fix, and reads as undefined when the engine is optional', (context) => {
  const { lookup } = install(context);
  const missing = { ...lookup, platform: 'darwin' as const, arch: 'arm64' };
  assert.equal(resolveEngineBinary(missing, false), undefined);
  assert.throws(
    () => resolveEngineBinary(missing),
    (error: unknown) =>
      error instanceof EngineInstallError &&
      error.message.includes('needs the Go engine binary for darwin-arm64') &&
      error.message.includes('@loadwise/engine-darwin-arm64, which is not installed') &&
      error.message.includes(`Supported platforms: ${supportedPlatforms}.`) &&
      error.message.includes('without --omit=optional'),
  );
});

test('a platform no release serves names the supported ones, not a package to install', (context) => {
  const { lookup } = install(context);
  assert.throws(() => resolveEngineBinary({ ...lookup, platform: 'freebsd', arch: 'x64' }), {
    name: 'EngineInstallError',
    message: `Loadwise has no Go engine binary for freebsd-x64. Supported platforms: ${supportedPlatforms}. On freebsd-x64, set LOADWISE_ENGINE_BINARY to an engine built from source.`,
  });
});

test('an unbuilt checkout names the build directory only when launched from another project', (context) => {
  const manifest = JSON.stringify({ name: 'loadwise', version });
  const checkout = tempProject(
    context,
    { 'package.json': manifest, 'engine/go.mod': 'module engine\n' },
    { prefix: 'loadwise checkout ' },
  );
  const unbuilt = { packageRoot: checkout, environment: {}, cwd: checkout };
  assert.equal(resolveEngineBinary(unbuilt, false), undefined);
  assert.throws(
    () => resolveEngineBinary(unbuilt),
    /this checkout has not built it\. Run npm run build:engine, or set/,
  );
  const consumer = tempProject(context);
  assert.throws(
    () => resolveEngineBinary({ ...unbuilt, cwd: consumer }),
    (error: unknown) => {
      assert.ok(error instanceof EngineInstallError);
      assert.ok(error.message.includes(`Run npm run build:engine in the Loadwise checkout at "${checkout}"`));
      return true;
    },
  );
});

test('a package without pins says to install the engine', (context) => {
  const unpinned = tempProject(context, { 'package.json': JSON.stringify({ name: 'loadwise', version }) });
  const lookup = { packageRoot: unpinned, environment: {}, cwd: unpinned, platform: 'linux' as const, arch: 'x64' };
  assert.throws(() => resolveEngineBinary(lookup), /engine-linux-x64, which is not installed/);
});

test('an engine package of another version stops the run', (context) => {
  const { lookup } = install(context, { installedVersion: '1.2.2' });
  const expected = /@loadwise\/engine-linux-x64 1\.2\.2 is installed, and loadwise 1\.2\.3 needs exactly 1\.2\.3/;
  assert.throws(() => resolveEngineBinary(lookup), expected);
  assert.throws(() => resolveEngineBinary(lookup, false), EngineInstallError);
});

test('a binary that does not match the pinned SHA-256 stops the run and leaves no stamp', (context) => {
  const { lookup, binary, root } = install(context, { pinned: 'f'.repeat(64) });
  assert.throws(
    () => resolveEngineBinary(lookup),
    (error: unknown) =>
      error instanceof EngineInstallError &&
      error.message.includes(`${binary} is not the engine this loadwise release was built with`) &&
      error.message.includes(`its SHA-256 is ${sha256('engine')}, and loadwise pins ${'f'.repeat(64)}`) &&
      error.message.includes(`Delete ${path.dirname(path.dirname(binary))} and install loadwise again`),
  );
  assert.equal(fs.existsSync(path.join(root, 'cache')), false);
});

test('an engine package without its binary or without a pin stops the run', (context) => {
  const withoutBinary = install(context, { withBinary: false });
  assert.throws(() => resolveEngineBinary(withoutBinary.lookup), /is installed without its binary/);
  const withoutPin = install(context, { pinned: null });
  assert.throws(() => resolveEngineBinary(withoutPin.lookup), /has no SHA-256 pin for @loadwise\/engine-linux-x64/);
});

test('an engine package with a damaged package.json stops the run', (context) => {
  const { lookup, binary } = install(context);
  const packageFolder = path.dirname(path.dirname(binary));
  fs.writeFileSync(path.join(packageFolder, 'package.json'), '{bad');
  assert.throws(
    () => resolveEngineBinary(lookup),
    (error: unknown) =>
      error instanceof EngineInstallError &&
      error.message.includes('package.json of @loadwise/engine-linux-x64 is damaged') &&
      error.message.includes(`${path.join('@loadwise', 'engine-linux-x64')} and install loadwise again`),
  );
});

test('LOADWISE_ENGINE_BINARY and a local build come before the installed package', (context) => {
  const { lookup, root } = install(context, { pinned: 'f'.repeat(64) });
  const custom = path.join(root, 'tools', 'engine');
  fs.mkdirSync(path.dirname(custom));
  fs.writeFileSync(custom, '');
  const override = (value: string) => ({ ...lookup, environment: { LOADWISE_ENGINE_BINARY: value } });
  assert.equal(resolveEngineBinary(override('tools/engine')), custom);
  assert.equal(resolveEngineBinary(override(custom)), custom);
  assert.equal(resolveEngineBinary(override(''), false), undefined);
  assert.equal(resolveEngineBinary(override('tools/missing'), false), undefined);
  assert.throws(() => resolveEngineBinary(override('')), /LOADWISE_ENGINE_BINARY is empty/);
  assert.throws(
    () => resolveEngineBinary(override('tools/missing')),
    /needs the Go engine binary at .*missing, which LOADWISE_ENGINE_BINARY names, and no file is there/,
  );

  assert.throws(() => resolveEngineBinary(lookup), EngineInstallError);
  const built = path.join(root, 'engine', 'bin', 'loadwise-engine');
  fs.mkdirSync(path.dirname(built), { recursive: true });
  fs.writeFileSync(built, '');
  assert.equal(resolveEngineBinary(lookup), built);
});

test('malformed Loadwise manifests produce an install error without printing the contents', (context) => {
  const { lookup, root } = install(context);
  fs.writeFileSync(path.join(root, 'package.json'), 'not-json');
  assert.throws(
    () => resolveEngineBinary(lookup),
    (error) => {
      assert.ok(error instanceof EngineInstallError);
      assert.match(error.message, /package\.json contains invalid JSON/);
      assert.doesNotMatch(error.message, /not-json/);
      return true;
    },
  );
});

test('a failed stamp write removes its temporary file and still verifies the binary', (context) => {
  const { lookup, root, binary } = install(context);
  const write = fs.writeFileSync;
  context.mock.method(fs, 'writeFileSync', (...args: Parameters<typeof write>) => {
    if (typeof args[0] === 'number') throw new Error('disk full');
    return write(...args);
  });
  assert.equal(resolveEngineBinary(lookup), binary);
  assert.deepEqual(fs.readdirSync(path.join(root, 'cache', 'engine-verified')), []);
});

test('hashing handles multiple chunks and a short final read', (context) => {
  const { lookup, binary } = install(context, { contents: 'x'.repeat(256 * 1024) + 'tail' });
  assert.equal(resolveEngineBinary(lookup), binary);
});

test('the installed binary is hashed once, then trusted until the file changes', (context) => {
  const { lookup, binary } = install(context);
  const reads = context.mock.method(fs, 'openSync');
  const hashes = () => reads.mock.calls.filter(({ arguments: [file] }) => file === binary).length;
  assert.equal(resolveEngineBinary(lookup), binary);
  assert.equal(hashes(), 1);
  // A later process finds the stamp; within a process the package is not inspected again.
  forgetInstalledEngines();
  assert.equal(resolveEngineBinary(lookup), binary);
  assert.equal(resolveEngineBinary(lookup), binary);
  assert.equal(hashes(), 1);

  // Same size, other bytes. The timestamp is set because a rewrite within one clock tick could keep it.
  fs.writeFileSync(binary, 'ENGINE');
  fs.utimesSync(binary, new Date(0), new Date(0));
  forgetInstalledEngines();
  assert.throws(() => resolveEngineBinary(lookup), /is not the engine this loadwise release was built with/);
  assert.equal(hashes(), 2);
});

test(
  'a stamp that other users could have changed is not trusted',
  { skip: process.platform === 'win32' && 'Windows has no file owner or mode to compare' },
  (context) => {
    const { lookup, binary, root } = install(context);
    const reads = context.mock.method(fs, 'openSync');
    const hashes = () => reads.mock.calls.filter(({ arguments: [file] }) => file === binary).length;
    assert.equal(resolveEngineBinary(lookup), binary);
    const stamps = path.join(root, 'cache', 'engine-verified');
    const [stamp] = fs.readdirSync(stamps);
    fs.chmodSync(path.join(stamps, stamp), 0o666);
    forgetInstalledEngines();
    assert.equal(resolveEngineBinary(lookup), binary);
    assert.equal(hashes(), 2);
    // The stamp written after that hash is private again, and trusted.
    assert.equal(fs.statSync(path.join(stamps, stamp)).mode & 0o777, 0o600);
    forgetInstalledEngines();
    assert.equal(resolveEngineBinary(lookup), binary);
    assert.equal(hashes(), 2);
  },
);

test('the check launcher starts the installed engine package and stops on a mismatched one', (context) => {
  const { root, binary, environment } = install(context, { arch: process.arch });
  const binDirectory = path.join(root, 'dist', 'bin');
  assert.deepEqual(goCheck(['check', '--json'], { environment, binDirectory, cwd: root, platform: 'linux' }), {
    binary,
    args: ['check', '--json'],
    launcherArgs: ['check', '--json'],
    env: {
      LOADWISE_PACKAGE_ROOT: root,
      LOADWISE_NODE_PATH: process.execPath,
      LOADWISE_NODE_VERSION: process.version,
    },
  });

  const mismatched = install(context, { arch: process.arch, installedVersion: '1.2.2' });
  const mismatchedBin = path.join(mismatched.root, 'dist', 'bin');
  assert.throws(
    () =>
      goCheck(['check'], {
        environment: mismatched.environment,
        binDirectory: mismatchedBin,
        cwd: mismatched.root,
        platform: 'linux',
      }),
    EngineInstallError,
  );
});
