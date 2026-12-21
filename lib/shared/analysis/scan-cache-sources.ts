// The scan cache keys a report by the Git repository's files, but TypeScript follows imports wherever they lead.
// A checker child whose report may be stored loads this module with --import; it watches file reads, and the
// first source file read from outside the repository tells the parent not to store the report.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { syncBuiltinESMExports } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { packageRoot } from '../package-root.js';
import { realDirectory, realExistingPrefix } from '../project-root.js';
import { loadwisePackages } from './scan-cache-loadwise-packages.js';
import { forwardObservations, observeRepositoryInputs } from './scan-cache-observations.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';

/** What a cached run hands its child so the child can report sources read from outside the repository. */
export interface SourceWatch {
  topLevel: string;
  /** Files outside the repository whose contents the cache key already holds, such as tsconfig bases. */
  keyedFiles: readonly string[];
  onOutsideSource(): void;
  onMessage?(message: unknown): void;
}

const topLevelVariable = 'LOADWISE_INTERNAL_SCAN_CACHE_TOP_LEVEL';
const keyedFilesVariable = 'LOADWISE_INTERNAL_SCAN_CACHE_KEYED_FILES';
const outsideSourceSignal = 'loadwise:outside-repository-source';
// Program sources, the JSON modules they import (manifests and configs too), templates, Prisma schemas and migrations,
// OpenAPI references and Protobuf imports can change findings. A read outside the repository counts unless the parent
// keyed that exact file.
const sourceExtension = /\.(?:[cm]?[jt]sx?|vue|svelte|astro|html?|jsonc?|ya?ml|toml|sql|prisma|proto|tf|graphql|gql)$/i;
const configurationSource =
  /(?:^|[\\/])(?:\.npmrc|\.env(?:\.[^\\/]*)?|Jenkinsfile(?:\.[^\\/]*)?|(?:[^\\/]+\.)?Dockerfile(?:\.[^\\/]*)?)$/i;

function keyedFilesFromEnvironment(): string[] {
  let listed: unknown;
  try {
    listed = JSON.parse(process.env[keyedFilesVariable] || '[]');
  } catch {
    // Keying nothing only means more reads count as outside, which is the safe direction.
    return [];
  }
  return Array.isArray(listed) ? listed.filter((file) => typeof file === 'string') : [];
}

type Roots = {
  topLevel: string;
  loadwiseRoot: string;
  loadwisePackages: readonly string[];
  keyedFiles: ReadonlySet<string>;
};

function realRoots(topLevel: string): Roots {
  // The parent names keyed files as Git and TypeScript spell them, which can differ from the child's spelling.
  const keyedFiles = new Set<string>();
  // A missing file is keyed by its absence, and a lookup for it resolves through its nearest existing folder.
  for (const file of keyedFilesFromEnvironment()) keyedFiles.add(realExistingPrefix(file));
  const loadwiseRoot = fs.realpathSync.native(packageRoot);
  return {
    topLevel: fs.realpathSync.native(topLevel),
    loadwiseRoot,
    loadwisePackages: loadwisePackages(loadwiseRoot),
    keyedFiles,
  };
}

// The install markers key node_modules in the repository and in every folder above it. Any other node_modules tree is
// not keyed, apart from Loadwise's own packages, whose versions the key holds.
function keyedInstall(resolved: string, { topLevel }: Roots): boolean {
  const segments = resolved.split(/[\\/]/);
  const index = segments.indexOf('node_modules');
  if (index < 1) return false;
  const owner = segments.slice(0, index).join(path.sep) + path.sep;
  return isPathInsideOrEqual(owner, topLevel);
}

// Read APIs also take file URLs and Buffers; a descriptor was already checked when it was opened.
function pathText(file: unknown): string | undefined {
  if (typeof file === 'string') return file;
  if (file instanceof URL) return file.protocol === 'file:' ? fileURLToPath(file) : undefined;
  return Buffer.isBuffer(file) ? file.toString() : undefined;
}

// Captured before the wrappers replace it, so resolving a watched path does not watch itself.
const lstatUnwatched = fs.lstatSync;

// Captured before the wrappers replace them. The native compiler's binary lookup probes Loadwise's own install,
// including package folders that do not exist, and none of that is a project source.
const unwatchedFs: typeof fs = {
  ...fs,
  existsSync: fs.existsSync,
  lstatSync: fs.lstatSync,
  readFileSync: fs.readFileSync,
  realpathSync: fs.realpathSync,
  statSync: fs.statSync,
};

/**
 * Reads that are Loadwise's own bookkeeping, not report inputs, such as a cache's key material and store folder.
 * Captured before the wrappers replace them, so they never stop the report from being stored.
 */
const unwatchedFileSystem = { readFileSync: fs.readFileSync, readdirSync: fs.readdirSync };

// Resolving is hot: a checker stats and reads the same sources many times, and module resolution probes many
// missing siblings in the same folders, each of which resolved through a fresh realpath walk. Successful realpath
// results are remembered for the run, keyed by the path's exact spelling and holding realpath's verbatim answer.
// Every call still starts with a fresh lstat of the path it resolves: an entry whose identity changed since it was
// remembered, including a file reached through a repointed folder link or junction, resolves afresh; a path whose
// own entry is a link is never remembered, so links resolve fresh on every read; a hard-linked file is not
// remembered either, since a repointed folder link can lead to another of its names with the same identity; and a
// missing path remembers nothing, so a path that appears later resolves through its own realpath then.
const rememberedRealpaths = new Map<string, { dev: number; ino: number; resolved: string }>();
const maxRememberedRealpaths = 200_000;

// A link anywhere on the path counts, the file itself included, also inside ignored folders and under node_modules.
// A missing file resolves through its nearest existing folder, since a later read of it would land there, except
// under a dangling link, whose target can appear anywhere: that path has no known place.
function resolvedPath(absolute: string): string | undefined {
  const missing: string[] = [];
  for (let current = absolute; ; current = path.dirname(current)) {
    const entry = lstatUnwatched(current, { throwIfNoEntry: false });
    if (entry) {
      const viaLink = entry.isSymbolicLink();
      // A folder's link count counts its subfolders, not other names for it.
      const memoizable = !viaLink && (entry.isDirectory() || entry.nlink <= 1);
      const known = memoizable ? rememberedRealpaths.get(current) : undefined;
      if (known && known.dev === entry.dev && known.ino === entry.ino)
        return path.join(known.resolved, ...missing.reverse());
      try {
        const resolved = fs.realpathSync.native(current);
        if (memoizable && rememberedRealpaths.size < maxRememberedRealpaths)
          rememberedRealpaths.set(current, { dev: entry.dev, ino: entry.ino, resolved });
        return path.join(resolved, ...missing.reverse());
      } catch {
        if (viaLink) return undefined;
        // The entry vanished or refused resolution: resolve through its parent, as before.
      }
    }
    if (current === path.dirname(current)) return absolute;
    missing.push(path.basename(current));
  }
}

let observeInput: ReturnType<typeof observeRepositoryInputs> | undefined;

function isOutsideSource(argument: unknown, roots: () => Roots): boolean {
  const file = pathText(argument);
  if (file === undefined) return false;
  // On Windows even realpath opens the pipe, consuming the native compiler's one connection.
  if (process.platform === 'win32' && /^\\\\[.?]\\pipe\\/i.test(file)) return false;
  if (sourceExtension.test(file) || configurationSource.test(file)) return isOutside(file, roots);
  // A missing parent can stop module resolution. Existing markers such as pyvenv.cfg can
  // exclude a whole subtree, so their removal must invalidate the report too.
  const { topLevel } = roots();
  const absolute = absolutePath(file);
  // Preserve links before parent segments and resolve short Windows paths or aliased temp roots.
  const needsResolution = !isPathInsideOrEqual(topLevel, absolute) || absolute.split(path.sep).includes('..');
  const candidate = needsResolution ? resolvedPath(absolute) : absolute;
  if (candidate === undefined) return true;
  if (!isPathInsideOrEqual(topLevel, candidate)) return false;
  observeInput?.(topLevel, candidate, true);
  return needsResolution && unkeyedAlias(absolute, candidate);
}

// The OS temporary directory can use a short Windows name or a macOS /var alias.
// Other aliases outside the repository, and links crossed before '..', cannot be replayed.
function unkeyedAlias(absolute: string, resolved: string): boolean {
  if (!path.relative(absolute, resolved)) return false;
  const temporary = os.tmpdir();
  if (!isPathInsideOrEqual(temporary, absolute)) return true;
  const canonical = path.join(realDirectory(temporary), path.relative(temporary, absolute));
  return path.relative(canonical, resolved) !== '';
}

// A folder listing, such as a tsconfig `include` walk, finds sources that may not exist yet, so listing any folder
// outside the repository counts, whatever it holds.
function isOutsideFolder(argument: unknown, roots: () => Roots): boolean {
  const folder = pathText(argument);
  return folder !== undefined && isOutside(folder, roots);
}

function absolutePath(file: string): string {
  // `path.resolve` would drop a `..` by its text, while POSIX follows a link before the `..` that comes after it.
  return path.isAbsolute(file) ? file : `${process.cwd()}${path.sep}${file}`;
}

function isOutside(file: string, roots: () => Roots): boolean {
  const absolute = absolutePath(file);
  const resolved = resolvedPath(absolute);
  if (resolved === undefined) return true;
  const watched = roots();
  if (isPathInsideOrEqual(watched.topLevel, resolved)) {
    observeInput?.(watched.topLevel, resolved);
    // A Git-ignored link can be repointed to another in-repository module between scans.
    if (path.relative(absolute, resolved)) {
      if (!isPathInsideOrEqual(watched.topLevel, absolute) || absolute.split(path.sep).includes('..'))
        return unkeyedAlias(absolute, resolved);
      observeInput?.(watched.topLevel, absolute);
    }
    return false;
  }
  if (isLoadwiseInstall(resolved, watched)) return false;
  return !keyedInstall(resolved, watched) && !watched.keyedFiles.has(resolved);
}

const caseInsensitivePaths = process.platform === 'win32' || process.platform === 'darwin';

// Windows and macOS match a path in any letter case. TypeScript also probes its own path with the case swapped to
// learn whether the file system is case-sensitive; elsewhere that path does not exist, so a missing path matches in
// any case too, while an existing file must match exactly. The deepest of Loadwise's packages that holds a path owns
// it, and a package nested in its node_modules that is not one of Loadwise's own is no part of the install.
function isLoadwiseInstall(resolved: string, { loadwiseRoot, loadwisePackages }: Roots): boolean {
  const anyCase = caseInsensitivePaths || !lstatUnwatched(resolved, { throwIfNoEntry: false });
  const fold = (text: string) => (anyCase ? text.toLowerCase() : text);
  const target = fold(resolved);
  let owner: string | undefined;
  for (const installed of [loadwiseRoot, ...loadwisePackages]) {
    const candidate = fold(installed);
    if (isPathInsideOrEqual(candidate, target) && candidate.length > (owner?.length ?? -1)) owner = candidate;
  }
  return owner !== undefined && !path.relative(owner, target).split(path.sep).includes('node_modules');
}

function reportOutsideSource(): void {
  if (!process.send || !process.connected || !process.env[topLevelVariable]) return;
  process.send(outsideSourceSignal, undefined, undefined, () => undefined);
}

// `fs.open` takes its callback where the flags would be, and opens for reading when they are left out.
function opensForReading(flags: unknown): boolean {
  if (flags === undefined || typeof flags === 'function') return true;
  if (typeof flags === 'number')
    return (flags & (fs.constants.O_WRONLY | fs.constants.O_RDWR)) !== fs.constants.O_WRONLY;
  return typeof flags === 'string' && (flags.includes('r') || flags.includes('+'));
}

// Set once this process watches its reads.
let noteRead: ((file: unknown) => void) | undefined;
// True while Loadwise reads bookkeeping that the cache key already covers; see withoutSourceObservation.
let observationPaused = false;
let noteFolderListing: ((folder: unknown) => void) | undefined;

function watchSourceReads(topLevel: string): void {
  let reported = false;
  const disableCache = () => {
    if (reported) return;
    reported = true;
    reportOutsideSource();
  };
  observeInput = observeRepositoryInputs(disableCache);
  // Resolved once, on the first watched read.
  let roots: Roots | undefined;
  const watchedRoots = () => (roots ??= realRoots(topLevel));
  const noter = (isOutsideRead: (file: unknown, roots: () => Roots) => boolean) => (file: unknown) => {
    if (reported) return;
    let outside: boolean;
    try {
      outside = isOutsideRead(file, watchedRoots);
    } catch {
      // The repository or Loadwise's install vanished mid-scan, as a concurrent install can do: the read goes ahead,
      // and the report is not stored.
      outside = true;
    }
    if (outside) disableCache();
  };
  noteRead = noter(isOutsideSource);
  const note = noteRead;
  // Each wrapper forwards every overload unchanged, which its own signature cannot spell out.
  const watched = (
    read: (...call: never[]) => unknown,
    reads: (flags: unknown) => boolean = () => true,
    noteFile: (file: unknown) => void = note,
  ) =>
    function watchedRead(this: unknown, ...call: unknown[]): unknown {
      if (!observationPaused && reads(call[1])) noteFile(call[0]);
      return Reflect.apply(read, this, call);
    };
  const noteListing = noter(isOutsideFolder);
  noteFolderListing = noteListing;
  const always = () => true;
  Object.assign(fs, {
    readdirSync: watched(fs.readdirSync, always, noteListing),
    readdir: watched(fs.readdir, always, noteListing),
    opendirSync: watched(fs.opendirSync, always, noteListing),
    opendir: watched(fs.opendir, always, noteListing),
  });
  Object.assign(fs.promises, {
    readdir: watched(fs.promises.readdir, always, noteListing),
    opendir: watched(fs.promises.opendir, always, noteListing),
  });
  // Checkers read sources synchronously (TypeScript) and asynchronously (maintainability) alike.
  Object.assign(fs, { readFileSync: watched(fs.readFileSync), readFile: watched(fs.readFile) });
  Object.assign(fs.promises, { readFile: watched(fs.promises.readFile) });
  // A descriptor or stream read starts with an open, so opening a source to read it counts as reading it.
  Object.assign(fs, {
    openSync: watched(fs.openSync, opensForReading),
    open: watched(fs.open, opensForReading),
    createReadStream: watched(fs.createReadStream),
  });
  Object.assign(fs.promises, { open: watched(fs.promises.open, opensForReading) });
  // Module resolution probes candidates before it reads one, so an outside import that is still missing, and would
  // resolve once created, shows up only as a probe.
  Object.assign(fs, {
    statSync: watched(fs.statSync),
    lstatSync: watched(fs.lstatSync),
    existsSync: watched(fs.existsSync),
    accessSync: watched(fs.accessSync),
    stat: watched(fs.stat),
    lstat: watched(fs.lstat),
    access: watched(fs.access),
    exists: watched(fs.exists),
  });
  Object.assign(fs.promises, {
    stat: watched(fs.promises.stat),
    lstat: watched(fs.promises.lstat),
    access: watched(fs.promises.access),
  });
  // Modules that imported these by name see the wrappers too.
  syncBuiltinESMExports();
}

/** Checks sources a reader outside this process loaded, such as the TypeScript 7 native compiler, as if read here. */
function noteSourcesRead(files: readonly string[]): void {
  if (noteRead) for (const file of files) noteRead(file);
}

/**
 * Runs synchronous reads of state the scan cache already keys, such as the review history behind remembered verdicts,
 * without counting them as report inputs: that history lives outside the repository and would otherwise stop every
 * report that applies verdicts from being stored.
 */
function withoutSourceObservation<Result>(run: () => Result): Result {
  const previous = observationPaused;
  observationPaused = true;
  try {
    return run();
  } finally {
    observationPaused = previous;
  }
}

/** Whether this process watches its reads, so readers on worker threads must report theirs. */
function watchesSourceReads(): boolean {
  return noteRead !== undefined;
}

/** Checks folders a worker thread listed as if listed here. */
function noteFoldersListed(folders: readonly string[]): void {
  if (noteFolderListing) for (const folder of folders) noteFolderListing(folder);
}

function isOutsideSourceSignal(message: unknown): boolean {
  return message === outsideSourceSignal;
}

/** The node arguments and environment that make a checker child watch its reads for `watch`. */
function sourceWatchSpawn(watch: SourceWatch): { execArgv: string[]; env: Record<string, string> } {
  return {
    execArgv: ['--import', pathToFileURL(import.meta.filename).href],
    env: { [topLevelVariable]: watch.topLevel, [keyedFilesVariable]: JSON.stringify(watch.keyedFiles) },
  };
}

/** The watch an uncached nested run passes on, so a grandchild's outside read still reaches the caching parent. */
function inheritedSourceWatch(): SourceWatch | undefined {
  const topLevel = process.env[topLevelVariable];
  return topLevel
    ? {
        topLevel,
        keyedFiles: keyedFilesFromEnvironment(),
        onOutsideSource: reportOutsideSource,
        onMessage: forwardObservations,
      }
    : undefined;
}

// Only a process with a parent channel installs the wrapper, for the rest of its life. Worker threads have no
// process.send and stay unwatched; maintainability's scan workers read only the project files listed for them.
const watchedTopLevel = process.env[topLevelVariable];
if (watchedTopLevel && process.send) watchSourceReads(watchedTopLevel);

export {
  inheritedSourceWatch,
  isOutsideSourceSignal,
  noteFoldersListed,
  noteSourcesRead,
  reportOutsideSource,
  sourceWatchSpawn,
  unwatchedFileSystem,
  unwatchedFs,
  watchesSourceReads,
  withoutSourceObservation,
};
