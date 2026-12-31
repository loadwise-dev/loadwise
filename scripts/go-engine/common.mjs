// Paths and process helpers shared by the Go engine scripts. Plain Node, so they run before `tsc` has built anything.
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { sha256Of } from './platform-binary.mjs';

const repositoryRoot = path.resolve(import.meta.dirname, '..', '..');
const engineRoot = path.join(repositoryRoot, 'engine');
const cloneDirectory = path.join(engineRoot, '.typescript-go');
const pinFile = path.join(engineRoot, 'typescript-go.pin.json');
const patchDirectory = path.join(engineRoot, 'patches');
const additionsDirectory = path.join(engineRoot, '_tsgo-additions');
const stampFile = path.join(cloneDirectory, '.loadwise-pin.json');
const binaryDirectory = path.join(engineRoot, 'bin');
const libpgQueryPinFile = path.join(engineRoot, 'libpg-query.pin.json');
const binaryName = 'loadwise-engine';
const localCommandTimeoutMs = 60_000;
const buildTimeoutMs = 30 * 60_000;

/** The Go and Node names of every platform a release ships. */
const releaseTargets = [
  { platform: 'win32', arch: 'x64', goos: 'windows', goarch: 'amd64' },
  { platform: 'win32', arch: 'arm64', goos: 'windows', goarch: 'arm64' },
  { platform: 'linux', arch: 'x64', goos: 'linux', goarch: 'amd64' },
  { platform: 'linux', arch: 'arm64', goos: 'linux', goarch: 'arm64' },
  { platform: 'darwin', arch: 'x64', goos: 'darwin', goarch: 'amd64' },
  { platform: 'darwin', arch: 'arm64', goos: 'darwin', goarch: 'arm64' },
];

// Code unit order, as a bare sort() orders strings, so generated files are the same on every machine.
function compareCodeUnits(left, right) {
  if (left === right) return 0;
  return left < right ? -1 : 1;
}

function readPin() {
  return JSON.parse(fs.readFileSync(pinFile, 'utf8'));
}

function listFiles(directory) {
  const root = fs.lstatSync(directory, { throwIfNoEntry: false });
  if (!root) return [];
  if (!root.isDirectory()) throw new Error(`Expected a directory for compiler files: ${directory}`);
  const entries = fs.readdirSync(directory, { recursive: true, withFileTypes: true });
  for (const entry of entries) {
    if (!entry.isDirectory() && !entry.isFile())
      throw new Error(`Unexpected compiler file type: ${path.join(entry.parentPath, entry.name)}`);
  }
  return entries
    .filter((entry) => entry.isFile())
    .map((entry) => path.relative(directory, path.join(entry.parentPath, entry.name)).replaceAll('\\', '/'))
    .sort();
}

/** What the clone must hold: the pinned commit plus the bytes of every patch and added file. */
function expectedStamp() {
  const hash = createHash('sha256');
  const patches = listFiles(patchDirectory).filter((name) => name.endsWith('.patch'));
  const additions = listFiles(additionsDirectory);
  for (const [directory, names] of [
    [patchDirectory, patches],
    [additionsDirectory, additions],
  ]) {
    for (const name of names) hash.update(name + '\0').update(fs.readFileSync(path.join(directory, name)));
  }
  return { commit: readPin().commit, overlay: hash.digest('hex'), patches, additions };
}

function currentStamp() {
  try {
    return JSON.parse(fs.readFileSync(stampFile, 'utf8'));
  } catch {
    return undefined;
  }
}

function isPinned() {
  const expected = expectedStamp();
  const current = currentStamp();
  return current?.commit === expected.commit && current.overlay === expected.overlay;
}

/** The Go command: `LOADWISE_GO` when set, otherwise `go` from PATH. Undefined when neither runs. */
function goCommand() {
  const candidate = process.env.LOADWISE_GO || 'go';
  const probe = spawnSync(candidate, ['version'], {
    encoding: 'utf8',
    windowsHide: true,
    timeout: localCommandTimeoutMs,
  });
  return probe.status === 0 ? candidate : undefined;
}

function run(command, args, options = {}) {
  const result = spawnSync(command, args, { stdio: 'inherit', windowsHide: true, timeout: buildTimeoutMs, ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`${command} ${args.join(' ')} exited with ${result.status}`);
  return result;
}

/**
 * Copies the PostgreSQL parser's WASM from the installed npm libpg-query into the engine's embed folder, after checking
 * the installed version and the hashes of the WASM and of the glue whose import map the Go host reproduces against
 * engine/libpg-query.pin.json. A bump of libpg-query fails here until the pin and the host's import map are updated.
 */
function embedLibpgQuery() {
  const pin = JSON.parse(fs.readFileSync(libpgQueryPinFile, 'utf8'));
  const packageDirectory = path.join(repositoryRoot, 'node_modules', pin.package);
  const manifestFile = path.join(packageDirectory, 'package.json');
  if (!fs.existsSync(manifestFile)) throw new Error(`${pin.package} is not installed: run npm install first.`);
  const { version } = JSON.parse(fs.readFileSync(manifestFile, 'utf8'));
  if (version !== pin.version)
    throw new Error(`${pin.package} ${version} is installed, but the engine is pinned to ${pin.version}.`);
  for (const [file, expected] of [
    [pin.wasm, pin.wasmSha256],
    [pin.glue, pin.glueSha256],
  ]) {
    const actual = sha256Of(path.join(packageDirectory, file));
    if (actual !== expected)
      throw new Error(
        `${pin.package}/${file} has sha256 ${actual}, but engine/libpg-query.pin.json expects ${expected}.`,
      );
  }
  const embedFile = path.join(engineRoot, pin.embed);
  if (fs.existsSync(embedFile) && sha256Of(embedFile) === pin.wasmSha256) return;
  fs.copyFileSync(path.join(packageDirectory, pin.wasm), embedFile);
}

function binaryPath(platform = process.platform, arch = process.arch) {
  const folder =
    platform === process.platform && arch === process.arch
      ? binaryDirectory
      : path.join(binaryDirectory, `${platform}-${arch}`);
  return path.join(folder, binaryName + (platform === 'win32' ? '.exe' : ''));
}

/**
 * Where a release build of a target goes. The host's own target has its folder too: engine/bin/loadwise-engine is the
 * binary scans run from, and Windows cannot overwrite it while one is running.
 */
function releaseBinaryPath(platform, arch) {
  return path.join(binaryDirectory, `${platform}-${arch}`, binaryName + (platform === 'win32' ? '.exe' : ''));
}

export {
  additionsDirectory,
  binaryDirectory,
  binaryPath,
  cloneDirectory,
  compareCodeUnits,
  currentStamp,
  embedLibpgQuery,
  engineRoot,
  expectedStamp,
  goCommand,
  isPinned,
  libpgQueryPinFile,
  listFiles,
  localCommandTimeoutMs,
  patchDirectory,
  readPin,
  releaseBinaryPath,
  releaseTargets,
  repositoryRoot,
  run,
  stampFile,
};
