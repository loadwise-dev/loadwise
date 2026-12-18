// Paths and process helpers shared by the Go engine scripts. Plain Node, so they run before `tsc` has built anything.
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

const repositoryRoot = path.resolve(import.meta.dirname, '..', '..');
const engineRoot = path.join(repositoryRoot, 'engine');
const cloneDirectory = path.join(engineRoot, '.typescript-go');
const pinFile = path.join(engineRoot, 'typescript-go.pin.json');
const patchDirectory = path.join(engineRoot, 'patches');
const additionsDirectory = path.join(engineRoot, '_tsgo-additions');
const stampFile = path.join(cloneDirectory, '.loadwise-pin.json');
const binaryDirectory = path.join(engineRoot, 'bin');
const binaryName = 'loadwise-engine';

/** The Go and Node names of every platform a release ships. */
const releaseTargets = [
  { platform: 'win32', arch: 'x64', goos: 'windows', goarch: 'amd64' },
  { platform: 'win32', arch: 'arm64', goos: 'windows', goarch: 'arm64' },
  { platform: 'linux', arch: 'x64', goos: 'linux', goarch: 'amd64' },
  { platform: 'linux', arch: 'arm64', goos: 'linux', goarch: 'arm64' },
  { platform: 'darwin', arch: 'x64', goos: 'darwin', goarch: 'amd64' },
  { platform: 'darwin', arch: 'arm64', goos: 'darwin', goarch: 'arm64' },
];

function readPin() {
  return JSON.parse(fs.readFileSync(pinFile, 'utf8'));
}

function listFiles(directory) {
  if (!fs.existsSync(directory)) return [];
  return fs
    .readdirSync(directory, { recursive: true, withFileTypes: true })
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
  const probe = spawnSync(candidate, ['version'], { encoding: 'utf8', windowsHide: true });
  return probe.status === 0 ? candidate : undefined;
}

function run(command, args, options = {}) {
  const result = spawnSync(command, args, { stdio: 'inherit', windowsHide: true, ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`${command} ${args.join(' ')} exited with ${result.status}`);
  return result;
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
  currentStamp,
  engineRoot,
  expectedStamp,
  goCommand,
  isPinned,
  listFiles,
  patchDirectory,
  readPin,
  releaseBinaryPath,
  releaseTargets,
  repositoryRoot,
  run,
  stampFile,
};
