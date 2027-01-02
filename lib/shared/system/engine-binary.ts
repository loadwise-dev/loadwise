// Finds the Go engine binary this run starts: LOADWISE_ENGINE_BINARY, then the checkout's own build in engine/bin,
// then the `@loadwise/engine-<platform>-<arch>` package npm installed as an optional dependency of loadwise.
// bin/go-check.ts and lib/shared/system/go-binary.ts both ask here, so the launcher and the CLI agree.
// The launcher decides before the CLI loads anything else, so only node: built-ins and two helpers without imports of
// their own are imported.
//
// What is verified, and when:
//  - every start: the installed package's name and exact version against loadwise's own, and that its binary is a file;
//  - once for each installed file: the binary's SHA-256 against the pin the release wrote into loadwise's package.json.
//    A stamp in the user's cache folder remembers the verified file by path, size, modification time and change time,
//    so later starts read a few small files instead of hashing tens of megabytes.
// The pin proves that the bytes npm delivered are the bytes this release was built with (a wrong or replaced package,
// a mirror, a damaged download). Those bytes cannot change without the file being rewritten, and a rewrite moves the
// change time, which POSIX has no call to set back, so the stamp no longer matches and the file is hashed again.
// A stamp counts only when this user wrote it and nobody else can change it. What remains is someone who can write
// both the binary and this user's files (on Windows, the binary's attributes are enough): they can as well rewrite
// loadwise's own code and the pin, and hashing on every start would not stop them either.
import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { compareText } from './compare-text.js';
import { errorCode } from './error-code.js';
import { isRecord } from './is-record.js';

const binaryVariable = 'LOADWISE_ENGINE_BINARY';
const cacheRootVariable = 'LOADWISE_SCAN_CACHE_ROOT';
const binaryName = 'loadwise-engine';
const packageScope = '@loadwise';
const packagePrefix = 'engine-';
const stampFolder = 'engine-verified';
const stampNameLength = 32;
const stampMode = 0o600;
const hashChunkBytes = 64 * 1024;
const writableByOthers = 0o022;
// The platforms a release publishes an engine package for.
const releasePlatforms = ['darwin-arm64', 'darwin-x64', 'linux-arm64', 'linux-x64', 'win32-arm64', 'win32-x64'];

/** The installed engine is missing, or is not the one this loadwise release pins. The message tells the user the fix. */
class EngineInstallError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'EngineInstallError';
  }
}

interface EngineLookup {
  /** The folder of loadwise's own package.json. Packages resolve from there, never from the scanned project. */
  packageRoot: string;
  environment: NodeJS.ProcessEnv;
  /** A relative LOADWISE_ENGINE_BINARY is resolved against this. */
  cwd: string;
  platform?: NodeJS.Platform;
  arch?: string;
  /** Answers for LOADWISE_ENGINE_BINARY and engine/bin in place of the disk. An installed package is always read. */
  exists?: (file: string) => boolean;
  /** Inspect the current installation without memoizing it or writing a verification stamp. */
  readOnly?: boolean;
}

type InstalledEngine = { binary: string | undefined } | { error: EngineInstallError };

// A scan asks many times; the installed package is inspected once per process.
const installedEngines = new Map<string, InstalledEngine>();

/** `@loadwise/engine-linux-x64`, named after Node's `process.platform` and `process.arch`. */
function enginePackageName(platform: string, arch: string): string {
  return `${packageScope}/${packagePrefix}${platform}-${arch}`;
}

function executableName(platform: string): string {
  return binaryName + (platform === 'win32' ? '.exe' : '');
}

function isFile(file: string): boolean {
  try {
    return fs.statSync(file, { throwIfNoEntry: false })?.isFile() === true;
  } catch {
    return false;
  }
}

function damagedPackage(name: string, packageFolder: string): EngineInstallError {
  return new EngineInstallError(
    `The package.json of ${name} is damaged. Delete ${packageFolder} and install loadwise again.`,
  );
}

function readManifest(file: string, enginePackage?: string): Record<string, unknown> {
  const contents = fs.readFileSync(file, 'utf8');
  let manifest: unknown;
  try {
    manifest = JSON.parse(contents);
  } catch {
    if (enginePackage) throw damagedPackage(enginePackage, path.dirname(file));
    throw new EngineInstallError(`The Loadwise package manifest at ${file} contains invalid JSON.`);
  }
  if (!isRecord(manifest)) throw new EngineInstallError(`${file} is not a package manifest.`);
  return manifest;
}

/** The release's `loadwiseEngine.sha256` pins, keyed `<platform>-<arch>`. Empty in a checkout. */
function pinnedHashes(manifest: Record<string, unknown>): Record<string, unknown> {
  const pins = isRecord(manifest.loadwiseEngine) ? manifest.loadwiseEngine.sha256 : undefined;
  return isRecord(pins) ? pins : {};
}

// Loadwise's per-user cache folder, the same one the engine keeps its advisory cache under.
function cacheDirectory(environment: NodeJS.ProcessEnv): string {
  const configured = environment[cacheRootVariable];
  if (configured && path.isAbsolute(configured)) return configured;
  const home = os.homedir();
  const base =
    process.platform === 'win32'
      ? environment.LOCALAPPDATA || path.join(home, 'AppData', 'Local')
      : process.platform === 'darwin'
        ? path.join(home, 'Library', 'Caches')
        : environment.XDG_CACHE_HOME || path.join(home, '.cache');
  return path.join(base, 'loadwise');
}

/** The stamp's text, unless another user wrote it or could change it. Windows has no owner to compare. */
function readStamp(file: string, expectedSize: number): string | undefined {
  let descriptor: number | undefined;
  try {
    // A cache miss must not block on a pipe. These flags are absent on Windows.
    const { O_RDONLY, O_NOFOLLOW, O_NONBLOCK } = fs.constants;
    descriptor = fs.openSync(file, O_RDONLY | O_NOFOLLOW | O_NONBLOCK);
    const stats = fs.fstatSync(descriptor);
    if (!stats.isFile() || stats.size !== expectedSize) return undefined;
    const { uid, mode } = stats;
    if (process.getuid && (uid !== process.getuid() || (mode & writableByOthers) !== 0)) return undefined;
    return fs.readFileSync(descriptor, 'utf8');
  } catch {
    return undefined;
  } finally {
    if (descriptor !== undefined) fs.closeSync(descriptor);
  }
}

// Written beside the stamp and renamed into place, so a link left at the stamp's path is replaced, never written
// through, and a start that reads meanwhile sees the old stamp or the new one.
function writeStamp(file: string, stamp: string): void {
  const temporary = `${file}.${randomUUID()}.tmp`;
  try {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    const descriptor = fs.openSync(temporary, 'wx', stampMode);
    try {
      try {
        fs.writeFileSync(descriptor, stamp);
      } finally {
        fs.closeSync(descriptor);
      }
      fs.renameSync(temporary, file);
    } catch {
      fs.unlinkSync(temporary);
    }
  } catch {
    // A cache folder that cannot be written costs the hash again on the next start, nothing else.
  }
}

function binaryStamp(binary: string, pinned: string, { size, mtimeMs, ctimeMs }: fs.Stats): string {
  return JSON.stringify({ binary, sha256: pinned, size, mtimeMs, ctimeMs });
}

function hashBinary(binary: string) {
  const descriptor = fs.openSync(binary, 'r');
  try {
    const stats = fs.fstatSync(descriptor);
    const hash = createHash('sha256');
    const chunk = Buffer.alloc(hashChunkBytes);
    for (;;) {
      const bytes = fs.readSync(descriptor, chunk);
      if (!bytes) return { stats, actual: hash.digest('hex') };
      hash.update(chunk.subarray(0, bytes));
    }
  } finally {
    fs.closeSync(descriptor);
  }
}

/** Hashes the binary unless the stamp shows this very file already matched the pin. */
function verifyPinnedBinary(
  binary: string,
  binaryStats: fs.Stats,
  pinned: string,
  packageFolder: string,
  { environment, readOnly }: EngineLookup,
): void {
  const stamp = binaryStamp(binary, pinned, binaryStats);
  const stampName = createHash('sha256').update(binary).digest('hex').slice(0, stampNameLength) + '.json';
  const stampFile = path.join(cacheDirectory(environment), stampFolder, stampName);
  if (readStamp(stampFile, Buffer.byteLength(stamp)) === stamp) return;
  const { stats, actual } = hashBinary(binary);
  if (actual !== pinned)
    throw new EngineInstallError(
      `${binary} is not the engine this loadwise release was built with: its SHA-256 is ${actual}, and loadwise pins ${pinned}. The install is damaged or was changed. Delete ${packageFolder} and install loadwise again.`,
    );
  if (!readOnly) writeStamp(stampFile, binaryStamp(binary, pinned, stats));
}

/**
 * The binary of the engine package installed for this platform, or undefined when none is installed (optional
 * dependencies left out, or a platform no package exists for). Throws EngineInstallError when one is installed and is
 * not the one this loadwise pins.
 */
function inspectInstalledEngine(lookup: EngineLookup, platform: string, arch: string): string | undefined {
  const { packageRoot } = lookup;
  const name = enginePackageName(platform, arch);
  const loadwiseManifestFile = path.join(packageRoot, 'package.json');
  const loadwiseRequire = createRequire(loadwiseManifestFile);
  let manifestFile: string;
  try {
    manifestFile = loadwiseRequire.resolve(`${name}/package.json`);
  } catch (error) {
    if (errorCode(error) === 'MODULE_NOT_FOUND') return undefined;
    if (errorCode(error) !== 'ERR_INVALID_PACKAGE_CONFIG') throw error;
    // Resolution can fail on the parent manifest before reaching the engine package.
    readManifest(loadwiseManifestFile);
    // Node names no folder, so find the one it was reading.
    const packageFolder = (loadwiseRequire.resolve.paths(name) ?? [])
      .map((directory) => path.join(directory, name))
      .find((folder) => fs.existsSync(path.join(folder, 'package.json')));
    if (!packageFolder) throw error;
    throw damagedPackage(name, packageFolder);
  }
  const packageFolder = path.dirname(manifestFile);
  const loadwise = readManifest(loadwiseManifestFile);
  const installed = readManifest(manifestFile, name);
  if (installed.name !== name)
    throw new EngineInstallError(`${manifestFile} is ${String(installed.name)}, and loadwise expects ${name} there.`);
  if (installed.version !== loadwise.version)
    throw new EngineInstallError(
      `${name} ${String(installed.version)} is installed, and loadwise ${String(loadwise.version)} needs exactly ${String(loadwise.version)}. Install loadwise again so both come from the same release.`,
    );
  const binary = path.join(packageFolder, 'bin', executableName(platform));
  const binaryStats = fs.statSync(binary, { throwIfNoEntry: false });
  if (!binaryStats?.isFile())
    throw new EngineInstallError(
      `${name} is installed without its binary ${binary}. Delete ${packageFolder} and install loadwise again.`,
    );
  const pinned = pinnedHashes(loadwise)[`${platform}-${arch}`];
  if (typeof pinned !== 'string')
    throw new EngineInstallError(
      `${loadwiseManifestFile} has no SHA-256 pin for ${name}, so the engine installed at ${packageFolder} cannot be checked. A published loadwise always has the pin. In a checkout, build the engine with npm run build:engine or delete that folder.`,
    );
  verifyPinnedBinary(binary, binaryStats, pinned, packageFolder, lookup);
  return binary;
}

function installedEngine(lookup: EngineLookup, platform: string, arch: string): string | undefined {
  if (lookup.readOnly) return inspectInstalledEngine(lookup, platform, arch);
  const key = [lookup.packageRoot, platform, arch].join('\0');
  let installed = installedEngines.get(key);
  if (!installed) {
    try {
      installed = { binary: inspectInstalledEngine(lookup, platform, arch) };
    } catch (error) {
      if (!(error instanceof EngineInstallError)) throw error;
      installed = { error };
    }
    installedEngines.set(key, installed);
  }
  if ('error' in installed) throw installed.error;
  return installed.binary;
}

/**
 * What a user without an engine binary reads. A source checkout has not built it; an install is on a platform no
 * release serves, or has left the optional engine package out.
 */
function missingEngineMessage({ packageRoot, cwd }: EngineLookup, platform: string, arch: string): string {
  const pinned = Object.keys(pinnedHashes(readManifest(path.join(packageRoot, 'package.json')))).sort(compareText);
  if (!pinned.length && fs.existsSync(path.join(packageRoot, 'engine', 'go.mod'))) {
    const location = path.relative(cwd, packageRoot) ? ` in the Loadwise checkout at "${packageRoot}"` : '';
    return `Loadwise needs the Go engine binary, and this checkout has not built it. Run npm run build:engine${location}, or set ${binaryVariable} to a built binary.`;
  }
  // A package built without pins still serves the platforms a release does.
  const supported = pinned.length ? pinned : releasePlatforms;
  const fromSource = `set ${binaryVariable} to an engine built from source.`;
  if (!supported.includes(`${platform}-${arch}`))
    return `Loadwise has no Go engine binary for ${platform}-${arch}. Supported platforms: ${supported.join(', ')}. On ${platform}-${arch}, ${fromSource}`;
  return `Loadwise needs the Go engine binary for ${platform}-${arch}. It comes in the optional npm package ${enginePackageName(platform, arch)}, which is not installed: it was left out, or node_modules was installed on another system. Supported platforms: ${supported.join(', ')}. On one of these, install again on this system without --omit=optional (pnpm: --no-optional, Yarn: --ignore-optional). On any other, ${fromSource}`;
}

/**
 * The absolute path of the engine binary to start. Throws EngineInstallError when there is none, and when an installed
 * engine package is of another version or its binary does not match the release's SHA-256 pin. Without `required`, a
 * missing binary is undefined instead.
 */
function resolveEngineBinary(lookup: EngineLookup, required?: true): string;
function resolveEngineBinary(lookup: EngineLookup, required: false): string | undefined;
function resolveEngineBinary(lookup: EngineLookup, required = true): string | undefined {
  const { packageRoot, environment, cwd, platform = process.platform, arch = process.arch } = lookup;
  const exists = lookup.exists ?? isFile;
  const configured = environment[binaryVariable];
  if (configured !== undefined) {
    const absolute = path.resolve(cwd, configured);
    if (configured && exists(absolute)) return absolute;
    if (!required) return undefined;
    throw new EngineInstallError(
      configured
        ? `Loadwise needs the Go engine binary at ${absolute}, which ${binaryVariable} names, and no file is there.`
        : `Loadwise needs the Go engine binary, and ${binaryVariable} is empty. Unset it, or set it to a built binary.`,
    );
  }
  const built = path.join(packageRoot, 'engine', 'bin', executableName(platform));
  if (exists(built)) return built;
  const installed = installedEngine(lookup, platform, arch);
  if (installed || !required) return installed;
  throw new EngineInstallError(missingEngineMessage(lookup, platform, arch));
}

/** Forgets the installed packages inspected so far, for tests that change an install within one process. */
function forgetInstalledEngines(): void {
  installedEngines.clear();
}

export { EngineInstallError, forgetInstalledEngines, resolveEngineBinary };
export type { EngineLookup };
