// Caches whole checker reports keyed by everything that can change them, so rescanning an unchanged project replays
// the stored output. Analysis crosses files, so a per-file cache would be unsafe; any input change misses.
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import * as ts from 'typescript';
import { engineBinary, goEngineName, goEngineSelected } from '../system/go-binary.js';
import { isGeneratedCacheFile, trustedCacheDirectory, writeCacheEntry } from './scan-cache-storage.js';
import { packageManifest, packagePath, packageRoot } from '../package-root.js';
import { defaultCacheDirectory } from '../../security/deps/osv.js';
import { lockfileNames } from '../../security/deps/lockfiles.js';
import type { ChildRun } from '../types/checker-run.js';
import { declaredWorkspaceDirectories } from '../workspaces.js';
import { conventionalProjectGroups, conventionalProjects } from '../conventional-projects.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import { peekLaunchWorkingTree, withSharedWorkingTree } from '../system/git-inventory.js';
import { git, gitFileListing, unmodifiedBlobIds } from './scan-cache-git.js';
import { loadConfig } from '../config.js';
import { noteOnce } from '../reporting/coverage-notes.js';
import { parseMaintainabilityArguments } from '../../maintainability/cli/scan-arguments.js';
import { rulePackFingerprint } from '../reporting/rule-pack-fingerprint.js';
import { verdictsFingerprint } from '../agent/remembered-verdicts.js';
import { relativePosix, toPosixPath } from '../system/posix-path.js';
import {
  configFileEntry,
  directoryConfigFingerprint,
  fileHash,
  loadwiseConfigNames,
  projectConfigReader,
  recordingReader,
  type ProjectConfigReader,
} from './scan-cache-file-hashes.js';
import {
  addAncestorDirectories,
  hashIgnoredProjectConfigs,
  insideGitRepository,
  isLink,
  linksOutside,
  fitsKeyedFiles,
  hashListedFolderInstalls,
  hashMarkersIn,
  registryConfigFingerprint,
  scannedProject,
  targetsOutside,
  unkeyedInstall,
} from './scan-cache-project-inputs.js';
import { loadwisePackageVersions } from './scan-cache-loadwise-packages.js';
import { inheritedSourceWatch, reportOutsideSource } from './scan-cache-sources.js';
import type { SourceWatch } from '../system/source-observation.js';
import { collectObservations, createObservedRunReader, extraInputs, fileSystemNow } from './scan-cache-observations.js';

// Earlier builds can share a package version but lack engine and coverage evidence.
const formatVersion = 6;
const defaultMaxEntries = 20;
const maximumMaxEntries = 1000;
const cacheEnvironment = new Set([
  'LOADWISE_NO_CACHE',
  'LOADWISE_SCAN_CACHE_DEBUG',
  'LOADWISE_SCAN_CACHE_ROOT',
  'LOADWISE_SCAN_CACHE_MAX_ENTRIES',
  // A parent's share of cores and free memory changes every run and only sets how many workers scan.
  'LOADWISE_CONCURRENCY_BUDGET',
]);
const cacheableCommands = new Set(['check', 'perf', 'rel', 'maint', 'sec', 'a11y']);
// Subcommands that read live state (databases, advisories) or write files.
const uncachedSubcommands = new Set(['deps', 'db', 'migrations', 'fix']);
// Flags that edit files, watch, depend on git history or the network, or write side files.
const uncachedFlags = new Set([
  '--fix',
  '--watch',
  '--staged',
  // The key holds no HEAD, so committing staged lines would replay the report from before the commit.
  '--uncommitted',
  '--changed-since',
  '--write-baseline',
  '--online',
  '--review',
  // A full-project fingerprint would read outside the selected workspace scope.
  '--workspace',
]);

// Exit 2 covers invalid input, crashes and scans that skipped files; none of them is a finished
// report to replay.
const cacheableExitCodes = new Set([0, 1]);

const stats = { hits: 0, misses: 0, bypasses: 0 };
let toolFingerprint: string | undefined;
type InputSnapshot = {
  topLevel: string;
  readReport: ReturnType<typeof createObservedRunReader>;
  listed: ReadonlySet<string>;
  fingerprint: string;
  workspaceInstallFingerprint(directory: string): string | undefined;
  readProjectConfig: ProjectConfigReader;
  configFiles: ReadonlySet<string>;
};
type LaunchInputs = {
  snapshots: Map<string, Promise<InputSnapshot | undefined>>;
  startedAt?: number;
  /** The engine binary's digest by path, so one launch hashes it once rather than once per checker. */
  goBinaries: Map<string, string | undefined>;
  workingTree?: { directory: string; stdout: string };
};
let launchInputs: LaunchInputs | undefined;

export function withSharedInputFingerprint<Result>(launch: () => Result): Result {
  const previous = launchInputs;
  // A frontend preflight can supply the same full Git listing later used in the cache key.
  // Check for edits from before that first listing, even when another checker launches last.
  const startedAt = process.env.LOADWISE_NO_CACHE === '1' ? undefined : fileSystemNow();
  launchInputs = { snapshots: new Map(), goBinaries: new Map(), startedAt };
  try {
    return withSharedWorkingTree(launch);
  } finally {
    // Only the synchronous launch shares a snapshot. Later checkers should observe newer edits.
    launchInputs = previous;
  }
}

// Editing loadwise itself must invalidate every entry; sizes and mtimes of its sources are enough
// for that.
function listSources(directory: string, includeYaml = false, files: string[] = []): string[] {
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    const absolute = path.join(directory, entry.name);
    if (entry.isDirectory()) listSources(absolute, includeYaml, files);
    else if (entry.name.endsWith('.js') || entry.name.endsWith('.cjs') || (includeYaml && entry.name.endsWith('.yml')))
      files.push(absolute);
  }
  return files;
}

function loadwiseFingerprint(): string {
  if (toolFingerprint) return toolFingerprint;
  const sources = [
    ...listSources(packagePath('dist/lib')),
    ...listSources(packagePath('dist/bin')),
    ...listSources(packagePath('dist/polyglot')),
    ...listSources(packagePath('polyglot'), true),
    ...listSources(packagePath('lib/performance/vendor')),
  ].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  // Loadwise's TypeScript can be installed apart from it, and its library files are read as sources.
  const hash = crypto.createHash('sha256').update(`${packageManifest.version}\0${ts.version}\n`);
  // The source watch trusts reads inside Loadwise's dependencies, so their versions belong in the key too.
  hash.update(`${loadwisePackageVersions(packageRoot)}\n`);
  for (let index = 0; index < sources.length; index++) {
    const file = sources[index];
    const { size, mtimeMs } = fs.statSync(file);
    hash.update(`${index > 0 ? '\n' : ''}${path.relative(packageRoot, file)}\0${size}\0${mtimeMs}`);
  }
  toolFingerprint = hash.digest('hex');
  return toolFingerprint;
}

function isCacheable(args: readonly string[]): boolean {
  if (process.env.LOADWISE_NO_CACHE === '1') return false;
  if (!cacheableCommands.has(args[0])) return false;
  if (uncachedSubcommands.has(args[1])) return false;
  return !args.some((arg) => uncachedFlags.has(arg.split('=')[0]));
}

// The child resolves --engine before scanning. A rebuilt binary can keep its path, size and timestamp.
function goBinaryFingerprint(
  args: readonly string[],
  cwd: string,
  known?: Map<string, string | undefined>,
): string | undefined {
  let selected = goEngineSelected();
  for (const [index, arg] of args.entries()) {
    if (arg === '--') break;
    if (arg === '--native') selected = false;
    else if (arg === '--engine') selected = args[index + 1] === goEngineName;
    else if (arg.startsWith('--engine=')) selected = arg === `--engine=${goEngineName}`;
  }
  if (!selected) return '';
  try {
    const binary = engineBinary(cwd);
    const remembered = known?.get(binary);
    if (remembered !== undefined) return remembered;
    if (!fs.statSync(binary).isFile()) return undefined;
    fs.accessSync(binary, fs.constants.X_OK);
    const digest = crypto.createHash('sha256').update(fs.readFileSync(binary)).digest('hex');
    known?.set(binary, digest);
    return digest;
  } catch {
    // Let the checker report an unavailable engine instead of replaying an older successful run.
    return undefined;
  }
}

// The dependency checks look for a lockfile in every folder up from the project, so each name counts there too.
const ancestorManifests = [
  '.git',
  'package.json',
  'lerna.json',
  'pnpm-workspace.yaml',
  '.npmrc',
  'bunfig.toml',
  ...lockfileNames,
];

function hashInstallMarkers(topLevel: string, selectedDirectories: readonly string[]): string {
  const directories = new Set(['.']);
  for (const directory of selectedDirectories) {
    const relative = relativePosix(topLevel, directory);
    addAncestorDirectories(directories, relative || '.');
  }
  const hash = crypto.createHash('sha256');
  for (const directory of directories) hashMarkersIn(hash, topLevel, directory);
  return hash.digest('hex');
}

// Node, TypeScript and workspace discovery resolve packages and read manifests from every ancestor of the scanned
// files, so installs and manifests above the repository count too, wherever the scan was launched from. A missing
// manifest is keyed as well: creating one changes the hash.
function hashAncestorInputs(hash: crypto.Hash, topLevel: string, configFiles: Set<string>): void {
  for (let directory = path.resolve(path.dirname(topLevel)); ; directory = path.dirname(directory)) {
    hash.update(`\0${directory}`);
    hashMarkersIn(hash, directory, '.');
    for (const name of ancestorManifests) {
      const manifest = path.join(directory, name);
      const stat = fs.statSync(manifest, { throwIfNoEntry: false });
      // Upward configuration searches stop at a repository boundary. A directory's presence
      // matters here, but its contents are not keyed, so a listing still vetoes the cache.
      if (name === '.git' && stat?.isDirectory()) {
        hash.update('\0.git\0directory');
        continue;
      }
      if (stat?.isFile()) hash.update(`\0${name}\0${fileHash(manifest, stat)}`);
      configFiles.add(manifest);
    }
    if (path.dirname(directory) === directory) break;
  }
}

// Declared workspace globs can select separate repositories omitted from the outer Git listing.
// Only fingerprint their installs once source coverage has been established for all selected packages.
function workspaceInstalls(topLevel: string, names: ReadonlySet<string>): InputSnapshot['workspaceInstallFingerprint'] {
  const checkedAncestors = new Set([path.normalize(topLevel)]);
  const fingerprints = new Map<string, string | undefined>();
  const coveredByRepository = (directory: string): boolean => {
    const canonical = fs.realpathSync.native(directory);
    const relative = path.relative(topLevel, canonical);
    if (path.isAbsolute(relative) || relative === '..' || relative.startsWith('..' + path.sep)) return false;
    const ancestors: string[] = [];
    for (let folder = canonical; !checkedAncestors.has(folder); folder = path.dirname(folder)) {
      if (!path.relative(topLevel, folder)) break;
      if (fs.lstatSync(path.join(folder, '.git'), { throwIfNoEntry: false })) return false;
      ancestors.push(folder);
    }
    for (const folder of ancestors) checkedAncestors.add(folder);
    return true;
  };
  return (directory) => {
    if (fingerprints.has(directory)) return fingerprints.get(directory);
    let fingerprint: string | undefined;
    try {
      const canonical = fs.realpathSync.native(directory);
      if (coveredByRepository(canonical)) {
        const workspaces = declaredWorkspaceDirectories(canonical);
        const covered = workspaces.every((workspace) => {
          const manifest = relativePosix(topLevel, path.join(workspace, 'package.json'));
          return names.has(manifest) && coveredByRepository(workspace);
        });
        // Including an inactive candidate's install is conservative and avoids another source inventory to build a cache key.
        const projects = conventionalProjectGroups(canonical).flatMap(({ projects }) =>
          projects.map(({ directory }) => directory),
        );
        // Other nested projects resolve packages from their own installs too.
        for (const { directory: nested } of conventionalProjects(canonical))
          if (!projects.includes(nested)) projects.push(nested);
        if (covered && projects.every(coveredByRepository))
          fingerprint = hashInstallMarkers(topLevel, [canonical, ...workspaces, ...projects]);
      }
    } catch {
      // Let the checker run without caching if workspace or install coverage cannot be established.
    }
    fingerprints.set(directory, fingerprint);
    return fingerprint;
  };
}

function excludeGeneratedCacheFiles(topLevel: string, cacheDirectory: string, names: Set<string>): void {
  if (!isPathInsideOrEqual(topLevel, cacheDirectory)) return;
  const relativeCache = relativePosix(topLevel, cacheDirectory) || '.';
  const generated = [...names].filter(
    (name) => path.posix.dirname(name) === relativeCache && isGeneratedCacheFile(path.join(topLevel, name)),
  );
  if (!generated.length) return;
  const tracked = git(topLevel, ['--literal-pathspecs', 'ls-files', '-z', '--cached', '--', relativeCache]);
  if (tracked === undefined) return;
  const trackedNames = new Set(tracked.split('\0'));
  for (const name of generated) if (!trackedNames.has(name)) names.delete(name);
}

// False when a config cannot be fingerprinted, so the cache must be bypassed.
function hashUnindexedDirectoryInputs(hash: crypto.Hash, directories: Iterable<string>): boolean {
  const unindexedConfigs = new Set<string>();
  for (const directory of directories) {
    for (const configName of loadwiseConfigNames) {
      const candidate = path.join(directory, configName);
      if (fs.statSync(candidate, { throwIfNoEntry: false })?.isFile()) unindexedConfigs.add(candidate);
    }
  }
  for (const filename of [...unindexedConfigs].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))) {
    const entry = configFileEntry(filename);
    if (entry.unfingerprintable) return false;
    if (entry.entry) hash.update(`\0config\0${entry.entry}`);
  }
  return true;
}

async function inputFingerprint(cwd: string, cacheDirectory: string): Promise<InputSnapshot | undefined> {
  const topLevel = git(cwd, ['rev-parse', '--show-toplevel'])?.trim();
  if (!topLevel) return undefined;
  const listing = gitFileListing(topLevel);
  if (!listing) return undefined;
  const { names, tracked } = listing;
  excludeGeneratedCacheFiles(topLevel, cacheDirectory, names);
  const hash = crypto.createHash('sha256').update(topLevel);
  // Match Git's canonical paths when cwd is a symlink or uses a Windows short name.
  let relativeCwd: string;
  try {
    relativeCwd = path.relative(topLevel, fs.realpathSync.native(cwd));
  } catch {
    return undefined;
  }
  const readProjectConfig = projectConfigReader();
  const configFiles = new Set<string>();
  const readKeyedConfig = recordingReader(readProjectConfig, configFiles);
  const blobIds = await unmodifiedBlobIds(topLevel, listing.indexed);
  let realTopLevel: string | undefined;
  const resolveTopLevel = () => (realTopLevel ??= fs.realpathSync.native(topLevel));
  for (const name of names) {
    const blobId = blobIds.get(name);
    const absolute = path.join(topLevel, name);
    const digest = blobId ? `blob:${blobId}` : fileHash(absolute, undefined, false, readKeyedConfig);
    // Git lists embedded repositories as a single path, while checkers can read files inside them.
    if (digest === undefined) return undefined;
    if (digest.startsWith('symlink:') && linksOutside(absolute, resolveTopLevel)) return undefined;
    // A linked file is keyed by its target's contents, so a checker may read an outside target directly.
    if (digest.startsWith('symlink:') && targetsOutside(absolute, resolveTopLevel)) configFiles.add(absolute);
    hash.update(`\0${name}\0${tracked.has(name) ? 'tracked' : 'untracked'}\0${digest}`);
  }
  try {
    await hashIgnoredProjectConfigs(hash, topLevel, toPosixPath(relativeCwd), names, (filename, stat) =>
      fileHash(filename, stat, false, readKeyedConfig),
    );
    hashAncestorInputs(hash, topLevel, configFiles);
    hashListedFolderInstalls(hash, topLevel, names);
    // Remembered agent verdicts change which findings are contextual, so a new or forgotten verdict needs a rescan.
    hash.update(`\0verdicts\0${verdictsFingerprint(path.resolve(cwd))}`);
  } catch {
    // Unreadable or concurrently removed package inputs cannot identify a reusable report.
    return;
  }
  if (!hashUnindexedDirectoryInputs(hash, new Set([topLevel, path.resolve(cwd)]))) return undefined;
  return {
    topLevel,
    listed: names,
    // Different workspaces can finish hashing at different times even in one
    // repository. Only consumers of this exact snapshot may share their probes.
    readReport: createObservedRunReader(),
    fingerprint: hash.digest('hex'),
    workspaceInstallFingerprint: workspaceInstalls(topLevel, names),
    readProjectConfig,
    configFiles,
  };
}

// Returns the fingerprint entries for one argument, or undefined when the cache must be bypassed.
function namedArgumentEntries(
  args: readonly string[],
  index: number,
  directory: string,
  inputs: InputSnapshot,
  configFiles: Set<string>,
): string[] | undefined {
  const arg = args[index];
  const candidate = arg.startsWith('-') && arg.includes('=') ? arg.slice(arg.indexOf('=') + 1) : arg;
  if (!candidate) return [''];
  const absolute = path.resolve(directory, candidate);
  // The checker opens the named input and reads its target when it is a symlink.
  let stat: fs.Stats | undefined;
  try {
    stat = fs.statSync(absolute, { throwIfNoEntry: false });
  } catch {
    return undefined;
  }
  if (stat?.isDirectory()) {
    const install = inputs.workspaceInstallFingerprint(absolute);
    if (install === undefined) return undefined;
    const fingerprint = directoryConfigFingerprint(absolute, directory);
    return fingerprint === undefined ? undefined : [fingerprint, install];
  }
  const flag = candidate === arg ? args[index - 1] : arg.split('=')[0];
  const namedProject = flag === '-p' || flag === '--project';
  if (!stat?.isFile() && !(namedProject && stat?.isSymbolicLink())) return [''];
  const namedLoadwiseConfig = flag === '--loadwise-config' || (flag === '--config' && args[0] === 'check');
  const config = namedLoadwiseConfig ? configFileEntry(absolute, true) : undefined;
  if (config?.unfingerprintable) return undefined;
  // The key holds a named config's contents, so the checker may read it, and through it its target.
  if (config) configFiles.add(absolute);
  const readProjectConfig = recordingReader(inputs.readProjectConfig, configFiles);
  const entries = [config?.entry ?? fileHash(absolute, stat, namedProject, readProjectConfig) ?? ''];
  // A selected subproject may read an ignored config or baseline beside its tsconfig.
  const projectDirectory = path.dirname(absolute);
  if (!stat?.isFile() || projectDirectory === directory) return entries;
  const fingerprint = directoryConfigFingerprint(projectDirectory, directory);
  return fingerprint === undefined ? undefined : [...entries, fingerprint];
}

type CacheKey = Pick<InputSnapshot, 'topLevel' | 'listed' | 'readReport'> & {
  key: string;
  goBinary: string;
  packFingerprint: string | undefined;
  keyedFiles: string[];
};

async function cacheKey(
  args: readonly string[],
  cwd: string,
  cacheDirectory: string,
  launch: LaunchInputs | undefined,
): Promise<CacheKey | undefined> {
  const directory = path.resolve(cwd);
  let packFingerprint: string | undefined;
  if (args[0] === 'maint') {
    try {
      const { values, positionals } = parseMaintainabilityArguments(args.slice(1));
      const configured = values['loadwise-config'];
      const explicit = configured === undefined ? undefined : path.resolve(directory, configured);
      const project = path.resolve(directory, positionals[0] ?? '.');
      const rules = loadConfig({ directory: project, explicit })?.declarativeRules;
      packFingerprint = rulePackFingerprint(rules);
    } catch {
      // Let the checker report invalid config or missing packs. An old report must not hide them.
      return;
    }
  }
  const snapshotOf = (root: string) => {
    if (!launch) return inputFingerprint(root, cacheDirectory);
    const lookupKey = root + '\0' + cacheDirectory;
    const existing = launch.snapshots.get(lookupKey);
    if (existing) return existing;
    const pending = inputFingerprint(root, cacheDirectory);
    launch.snapshots.set(lookupKey, pending);
    return pending;
  };
  // Scanning a repository from a folder outside any repository (`loadwise check path/to/app`) snapshots the scanned
  // one. The launch folder's own configs still count, and finding paths stay relative to it through `directory`.
  let inputRoot = directory;
  let inputs = await snapshotOf(directory);
  let launchConfigs = '';
  if (!inputs && !insideGitRepository(directory)) {
    const project = scannedProject(args, directory);
    const launch = project && directoryConfigFingerprint(directory, directory);
    if (project && launch !== undefined) {
      inputRoot = project;
      inputs = await snapshotOf(project);
      launchConfigs = launch;
    }
  }
  if (!inputs) return undefined;
  const cwdInstall = inputs.workspaceInstallFingerprint(inputRoot);
  if (cwdInstall === undefined) return undefined;
  const registryConfig = registryConfigFingerprint();
  if (registryConfig === undefined) return undefined;
  const environment = Object.keys(process.env)
    .filter((name) => name.startsWith('LOADWISE_') && !cacheEnvironment.has(name))
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .map((name) => `${name}=${process.env[name]}`);
  // A config file named in the args may live outside the repository.
  const namedFiles: string[] = [];
  const configFiles = new Set([...inputs.configFiles, ...registryConfig.files]);
  // launchConfigs keys the launch folder's own configs.
  if (inputRoot !== directory) for (const name of loadwiseConfigNames) configFiles.add(path.join(directory, name));
  for (const index of args.keys()) {
    const entries = namedArgumentEntries(args, index, directory, inputs, configFiles);
    if (!entries) return undefined;
    namedFiles.push(...entries);
  }
  const topLevel = inputs.topLevel;
  const goBinary = goBinaryFingerprint(args, directory, launch?.goBinaries);
  if (goBinary === undefined) return undefined;
  const parts = [
    formatVersion,
    loadwiseFingerprint(),
    directory,
    args,
    namedFiles,
    packFingerprint,
    environment,
    inputs.fingerprint,
    cwdInstall,
    launchConfigs,
    registryConfig.fingerprint,
  ];
  if (goBinary) parts.push(goBinary);
  // Outside files are allowed only when the key already covers them.
  const keyedFiles = [...configFiles].filter((file) => !isPathInsideOrEqual(topLevel, file) || isLink(file));
  // Too many to hand to the checker: scanning uncached beats failing to start it.
  if (!fitsKeyedFiles(keyedFiles)) return undefined;
  return {
    key: crypto.createHash('sha256').update(JSON.stringify(parts)).digest('hex'),
    goBinary,
    packFingerprint,
    topLevel,
    keyedFiles,
    listed: inputs.listed,
    readReport: inputs.readReport,
  };
}

function cacheDirectory() {
  const configured = process.env.LOADWISE_SCAN_CACHE_ROOT;
  return path.join(configured && path.isAbsolute(configured) ? configured : defaultCacheDirectory(), 'scan-results');
}

function maxCacheEntries(): number {
  const configured = process.env.LOADWISE_SCAN_CACHE_MAX_ENTRIES;
  if (!configured || !/^\d+$/.test(configured)) return defaultMaxEntries;
  const limit = Number(configured);
  return limit > 0 ? Math.min(limit, maximumMaxEntries) : defaultMaxEntries;
}

function cacheDiagnostic(action: 'hit' | 'miss' | 'bypass', command: string, unsafeDirectory = false): void {
  if (process.env.LOADWISE_SCAN_CACHE_DEBUG !== '1') return;
  const checker = cacheableCommands.has(command) ? command : 'checker';
  const hint = unsafeDirectory
    ? ' (untrusted or unavailable cache directory)'
    : action === 'bypass' && process.env.LOADWISE_NO_CACHE === '1'
      ? ' (LOADWISE_NO_CACHE=1)'
      : '';
  console.error(`Loadwise scan cache ${action} for ${checker} at ${JSON.stringify(cacheDirectory())}${hint}.`);
}

// Said once per process. Editor scans stay quiet, and a whole `check` launched in-process (the review MCP
// server) leaves the note to the check it spawns, which reports it with its other notes.
function noteUntrustedCache(command: string): ((folder: string) => void) | undefined {
  if (process.env.LOADWISE_EDITOR_SCAN === '1' || command === 'check') return;
  const reason =
    process.platform === 'win32'
      ? 'is outside your user profile or is a link; set LOADWISE_SCAN_CACHE_ROOT to a folder in your user profile'
      : 'is owned by another user or writable by group or others; remove that write access or set LOADWISE_SCAN_CACHE_ROOT to a private folder';
  return (folder) =>
    noteOnce('scan-cache-untrusted', `Note: the scan cache is off because ${JSON.stringify(folder)} ${reason}.`);
}

function trackedCacheEntries(directory: string): ReadonlySet<string> | undefined {
  for (let ancestor = directory; ; ancestor = path.dirname(ancestor)) {
    if (process.env.GIT_DIR || fs.lstatSync(path.join(ancestor, '.git'), { throwIfNoEntry: false })) {
      const listing = git(directory, ['ls-files', '-z', '--cached', '--', '.']);
      // An unreadable index is not permission to replace or remove repository files.
      return listing === undefined ? undefined : new Set(listing.split('\0').filter(Boolean));
    }
    if (path.dirname(ancestor) === ancestor) return new Set();
  }
}

// Replays a stored { code, stdout, stderr } for identical inputs, otherwise runs and stores reports
// that completed.
function launchWorkingTree(launch: LaunchInputs | undefined): { directory: string; stdout: string } | undefined {
  if (launch && !launch.workingTree) {
    const listing = peekLaunchWorkingTree();
    if (listing) launch.workingTree = listing;
  }
  return launch?.workingTree;
}

async function cachedRun(
  args: readonly string[],
  cwd: string,
  run: (
    receiveFingerprint?: (fingerprint: string) => void,
    sourceWatch?: SourceWatch,
    workingTreeListing?: { directory: string; stdout: string },
  ) => Promise<ChildRun>,
): Promise<ChildRun> {
  // One outer check owns the dependency inventory for all its children, including cache hits.
  const inherited = inheritedSourceWatch();
  if (inherited) return run(undefined, inherited);
  const cacheable = isCacheable(args);
  const directory = cacheable ? trustedCacheDirectory(cacheDirectory(), false, noteUntrustedCache(args[0])) : undefined;
  // A listed file the child saw change after this moment may differ from the contents the key hashed.
  // Capture the launch before hashing yields. A later launch must see fresh inputs.
  const launch = launchInputs;
  launchWorkingTree(launch);
  const keyStartedAt = directory ? (launch ? launch.startedAt : fileSystemNow()) : undefined;
  const cache = directory && (await cacheKey(args, cwd, directory, launch));
  if (!directory || !cache || keyStartedAt === undefined) {
    stats.bypasses++;
    cacheDiagnostic('bypass', args[0], cacheable && !directory);
    return run(undefined, undefined, launchWorkingTree(launch));
  }
  const name = `${cache.key}.json`;
  const stored = cache.readReport(path.join(directory, name), cache.topLevel);
  if (stored) {
    stats.hits++;
    cacheDiagnostic('hit', args[0]);
    return stored;
  }
  cacheDiagnostic('miss', args[0]);
  stats.misses++;
  // The child can load different pack contents after the parent builds the cache key.
  let usedPackFingerprint: string | undefined;
  const receiveFingerprint =
    cache.packFingerprint === undefined
      ? undefined
      : (fingerprint: string) => {
          usedPackFingerprint = fingerprint;
        };
  // The key covers the repository only, so a report that read sources outside it is not stored.
  let readOutsideSource = false;
  const seen = new Map<string, string>();
  const sourceWatch: SourceWatch = {
    topLevel: cache.topLevel,
    keyedFiles: cache.keyedFiles,
    onMessage(message) {
      if (!collectObservations(message, seen)) readOutsideSource = true;
    },
    onOutsideSource() {
      readOutsideSource = true;
      reportOutsideSource();
    },
  };
  const result = await run(receiveFingerprint, sourceWatch, launchWorkingTree(launch));
  if (cacheableExitCodes.has(result.code) && cache.packFingerprint === usedPackFingerprint && !readOutsideSource) {
    if (unkeyedInstall(cache.listed, seen)) return result;
    if (cache.goBinary && cache.goBinary !== goBinaryFingerprint(args, cwd)) return result;
    const inputs = extraInputs(cache.topLevel, cache.listed, seen, keyStartedAt);
    if (inputs) writeCacheEntry(directory, name, { ...result, inputs }, maxCacheEntries(), trackedCacheEntries);
  }
  return result;
}

export { cachedRun, stats };
