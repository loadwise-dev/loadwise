// Caches whole checker reports keyed by everything that can change them, so rescanning an unchanged project replays
// the stored output. Analysis crosses files, so a per-file cache would be unsafe; any input change misses.
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import * as ts from 'typescript';
import { isGeneratedCacheFile, trustedCacheDirectory, writeCacheEntry } from './scan-cache-storage.js';
import { packageManifest, packagePath, packageRoot } from '../package-root.js';
import { defaultCacheDirectory } from '../../security/deps/osv.js';
import { lockfileNames } from '../../security/deps/lockfiles.js';
import type { ChildRun } from '../types/checker-run.js';
import { declaredWorkspaceDirectories } from '../workspaces.js';
import { conventionalProjectGroups } from '../conventional-projects.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import { git, gitFileListing, unmodifiedBlobIds } from './scan-cache-git.js';
import { configFileName, loadConfig } from '../config.js';
import { noteOnce } from '../reporting/coverage-notes.js';
import { parseMaintainabilityArguments } from '../../maintainability/cli/scan-arguments.js';
import { rulePackFingerprint } from '../reporting/rule-pack-fingerprint.js';
import { normalizeSlashes, relativePosix, toPosixPath } from '../system/posix-path.js';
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
} from './scan-cache-project-inputs.js';
import { loadwisePackageVersions } from './scan-cache-loadwise-packages.js';
import { inheritedSourceWatch, reportOutsideSource, type SourceWatch } from './scan-cache-sources.js';
import { collectObservations, extraInputs, readObservedRun } from './scan-cache-observations.js';

// Legacy bare reports must not share a filename with the owned record format.
const formatVersion = 5;
const defaultMaxEntries = 20;
const maximumMaxEntries = 1000;
const cacheEnvironment = new Set([
  'LOADWISE_NO_CACHE',
  'LOADWISE_SCAN_CACHE_DEBUG',
  'LOADWISE_SCAN_CACHE_ROOT',
  'LOADWISE_SCAN_CACHE_MAX_ENTRIES',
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
// No checker reads these, so they are listed by size alone instead of being read.
const binaryExtensions = new Set(
  '.png .jpg .jpeg .gif .webp .ico .bmp .pdf .zip .gz .tgz .7z .woff .woff2 .ttf .eot .otf .mp3 .mp4 .mov .webm .wasm'.split(
    ' ',
  ),
);

// Exit 2 covers invalid input, crashes and scans that skipped files; none of them is a finished
// report to replay.
const cacheableExitCodes = new Set([0, 1]);

const stats = { hits: 0, misses: 0, bypasses: 0 };
let toolFingerprint: string | undefined;
type ProjectConfigReader = (filename: string) => string | undefined;
type InputSnapshot = {
  topLevel: string;
  listed: ReadonlySet<string>;
  fingerprint: string;
  workspaceInstallFingerprint(directory: string): string | undefined;
  readProjectConfig: ProjectConfigReader;
  configFiles: ReadonlySet<string>;
};
let launchFingerprints: Map<string, InputSnapshot | undefined> | undefined;

export function withSharedInputFingerprint<Result>(launch: () => Result): Result {
  const previous = launchFingerprints;
  launchFingerprints = new Map();
  try {
    return launch();
  } finally {
    // Only the synchronous launch shares a snapshot. Later checkers should observe newer edits.
    launchFingerprints = previous;
  }
}

function sha256(content: string | Buffer): string {
  return crypto.createHash('sha256').update(content).digest('hex');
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

const loadwiseConfigNames = ['loadwise-baseline.json', 'loadwise.config.json'];
// The dependency checks look for a lockfile in every folder up from the project, so each name counts there too.
const ancestorManifests = [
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

function hashUnindexedDirectoryInputs(hash: crypto.Hash, directories: Iterable<string>): void {
  const unindexedConfigs = new Set<string>();
  for (const directory of directories) {
    for (const configName of loadwiseConfigNames) {
      const candidate = path.join(directory, configName);
      if (fs.statSync(candidate, { throwIfNoEntry: false })?.isFile()) unindexedConfigs.add(candidate);
    }
  }
  for (const filename of [...unindexedConfigs].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))) {
    const entry = configFileEntry(filename);
    if (entry.unfingerprintable) return undefined;
    if (entry.entry) hash.update(`\0config\0${entry.entry}`);
  }
}

function inputFingerprint(cwd: string, cacheDirectory: string): InputSnapshot | undefined {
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
  const blobIds = unmodifiedBlobIds(topLevel, listing.indexed);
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
    hashIgnoredProjectConfigs(hash, topLevel, toPosixPath(relativeCwd), names, (filename, stat) =>
      fileHash(filename, stat, false, readKeyedConfig),
    );
    hashAncestorInputs(hash, topLevel, configFiles);
    hashListedFolderInstalls(hash, topLevel, names);
  } catch {
    // Unreadable or concurrently removed package inputs cannot identify a reusable report.
    return;
  }
  hashUnindexedDirectoryInputs(hash, new Set([topLevel, path.resolve(cwd)]));
  return {
    topLevel,
    listed: names,
    fingerprint: hash.digest('hex'),
    workspaceInstallFingerprint: workspaceInstalls(topLevel, names),
    readProjectConfig,
    configFiles,
  };
}

// Every config file TypeScript read for a fingerprint is keyed by its contents, so a checker may read it freely.
function recordingReader(read: ProjectConfigReader, files: Set<string>): ProjectConfigReader {
  return (filename) => {
    files.add(filename);
    return read(filename);
  };
}

const maxHashedFileBytes = 16 * 1024 * 1024;
const maxRememberedProjectConfigs = 128;
const maxRememberedConfigBytes = 1024 * 1024;

function projectConfigReader(): ProjectConfigReader {
  const contents = new Map<string, string>();
  let remaining = maxRememberedConfigBytes;
  return (filename) => {
    // TypeScript uses slash-separated drive paths even when Git and Node used backslashes.
    const key = process.platform === 'win32' && /^[a-z]:[\\/]/i.test(filename) ? normalizeSlashes(filename) : filename;
    const cached = contents.get(key);
    if (cached !== undefined) return cached;
    const text = ts.sys.readFile(filename);
    if (text !== undefined && contents.size < maxRememberedProjectConfigs) {
      const bytes = Buffer.byteLength(text);
      if (bytes <= remaining) {
        contents.set(key, text);
        remaining -= bytes;
      }
    }
    return text;
  };
}

// Use TypeScript's resolver for JSONC, arrays of bases and package-based inheritance. The
// repository snapshot covers source files already, so resolving configs must not glob the project.
function projectFingerprint(absolute: string, readProjectConfig: ProjectConfigReader): string {
  const hash = crypto.createHash('sha256');
  const readFile = (filename: string): string | undefined => {
    const text = readProjectConfig(filename);
    hash.update(JSON.stringify([filename, text ?? null]));
    return text;
  };
  const config = ts.readJsonConfigFile(absolute, readFile);
  ts.parseJsonSourceFileConfigFileContent(
    config,
    { ...ts.sys, readFile, readDirectory: () => [] },
    path.dirname(absolute),
    {},
    absolute,
  );
  return hash.digest('hex');
}

function fileHash(
  absolute: string,
  existingStat?: fs.Stats,
  namedConfig = false,
  readProjectConfig = ts.sys.readFile,
): string | undefined {
  try {
    const stat = existingStat ?? fs.lstatSync(absolute);
    if (
      (namedConfig || /^[jt]sconfig(?:\..+)?\.json$/i.test(path.basename(absolute))) &&
      (stat.isFile() || stat.isSymbolicLink())
    ) {
      return projectFingerprint(absolute, readProjectConfig);
    }
    if (stat.isSymbolicLink()) return linkHash(absolute);
    if (stat.isDirectory()) return undefined;
    if (!stat.isFile()) return `special:${stat.mode}`;
    if (binaryExtensions.has(path.extname(absolute).toLowerCase()) || stat.size > maxHashedFileBytes) {
      return `size:${stat.size}:${stat.mtimeMs}`;
    }
    return sha256(fs.readFileSync(absolute));
  } catch {
    // Deleted tracked files and unreadable entries still count as distinct states.
    return 'missing';
  }
}

// Checkers read through a link, so a linked file is keyed by its contents as well as by where it points.
function linkHash(absolute: string): string {
  const link = `symlink:${sha256(fs.readlinkSync(absolute))}`;
  const target = fs.statSync(absolute, { throwIfNoEntry: false });
  return target?.isFile() ? `${link}:${fileHash(absolute, target)}` : link;
}

type ConfigEntry = { entry?: string; unfingerprintable?: true };

function configFileEntry(candidate: string, loadwiseConfig = path.basename(candidate) === configFileName): ConfigEntry {
  let stat: fs.Stats | undefined;
  try {
    stat = fs.statSync(candidate, { throwIfNoEntry: false });
  } catch {
    // An inaccessible config cannot be fingerprinted, so bypass the cache.
    return { unfingerprintable: true };
  }
  if (!stat?.isFile()) return {};
  // Pass the statSync result (which follows symlinks) so symlinked configs hash target contents.
  let hash: string | undefined;
  if (loadwiseConfig) {
    try {
      hash = sha256(JSON.stringify(loadConfig({ directory: path.dirname(candidate), explicit: candidate })));
    } catch {
      return { unfingerprintable: true };
    }
  } else {
    hash = fileHash(candidate, stat);
  }
  if (!hash || hash === 'missing') return { unfingerprintable: true };
  return { entry: `${candidate}\0${hash}` };
}

function directoryConfigFingerprint(directory: string, stopAt: string): string | undefined {
  const entries: string[] = [];
  let current = path.resolve(directory);
  const boundary = path.resolve(stopAt);
  while (true) {
    for (const configName of ['loadwise-baseline.json', 'loadwise.config.json']) {
      const result = configFileEntry(path.join(current, configName));
      if (result.unfingerprintable) return undefined;
      if (result.entry) entries.push(result.entry);
    }
    if (current === boundary) break;
    const parent = path.dirname(current);
    if (parent === current) break;
    current = parent;
  }
  return entries.join('\0');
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

function cacheKey(
  args: readonly string[],
  cwd: string,
  cacheDirectory: string,
):
  | {
      key: string;
      packFingerprint: string | undefined;
      topLevel: string;
      keyedFiles: string[];
      listed: ReadonlySet<string>;
    }
  | undefined {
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
  const snapshotOf = (root: string): InputSnapshot | undefined => {
    const lookupKey = root + '\0' + cacheDirectory;
    if (launchFingerprints && !launchFingerprints.has(lookupKey)) {
      launchFingerprints.set(lookupKey, inputFingerprint(root, cacheDirectory));
    }
    return launchFingerprints ? launchFingerprints.get(lookupKey) : inputFingerprint(root, cacheDirectory);
  };
  // Scanning a repository from a folder outside any repository (`loadwise check path/to/app`) snapshots the scanned
  // one. The launch folder's own configs still count, and finding paths stay relative to it through `directory`.
  let inputRoot = directory;
  let inputs = snapshotOf(directory);
  let launchConfigs = '';
  if (!inputs && !insideGitRepository(directory)) {
    const project = scannedProject(args, directory);
    const launch = project && directoryConfigFingerprint(directory, directory);
    if (project && launch !== undefined) {
      inputRoot = project;
      inputs = snapshotOf(project);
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
  // Outside files are allowed only when the key already covers them.
  const keyedFiles = [...configFiles].filter((file) => !isPathInsideOrEqual(topLevel, file) || isLink(file));
  // Too many to hand to the checker: scanning uncached beats failing to start it.
  if (!fitsKeyedFiles(keyedFiles)) return undefined;
  return {
    key: crypto.createHash('sha256').update(JSON.stringify(parts)).digest('hex'),
    packFingerprint,
    topLevel,
    keyedFiles,
    listed: inputs.listed,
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

// hashListedFolderInstalls covers every ancestor of a Git-listed file. An ignored source can
// also resolve through a private install in a folder outside that inventory.
function unkeyedInstall(listed: ReadonlySet<string>, seen: ReadonlyMap<string, string>): boolean {
  let owners: Set<string> | undefined;
  for (const name of seen.keys()) {
    if (!name.endsWith('/node_modules/')) continue;
    const owner = path.posix.dirname(name);
    if (listed.has(owner + '/package.json')) continue;
    if (!owners) {
      owners = new Set();
      for (const file of listed) addAncestorDirectories(owners, path.posix.dirname(file));
    }
    if (!owners.has(owner)) return true;
  }
  return false;
}

// Replays a stored { code, stdout, stderr } for identical inputs, otherwise runs and stores reports
// that completed.
async function cachedRun(
  args: readonly string[],
  cwd: string,
  run: (receiveFingerprint?: (fingerprint: string) => void, sourceWatch?: SourceWatch) => Promise<ChildRun>,
): Promise<ChildRun> {
  // One outer check owns the dependency inventory for all its children, including cache hits.
  const inherited = inheritedSourceWatch();
  if (inherited) return run(undefined, inherited);
  const cacheable = isCacheable(args);
  const directory = cacheable ? trustedCacheDirectory(cacheDirectory(), false, noteUntrustedCache(args[0])) : undefined;
  const cache = directory && cacheKey(args, cwd, directory);
  if (!directory || !cache) {
    stats.bypasses++;
    cacheDiagnostic('bypass', args[0], cacheable && !directory);
    return run();
  }
  const name = `${cache.key}.json`;
  const stored = readObservedRun(path.join(directory, name), cache.topLevel);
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
  const result = await run(receiveFingerprint, sourceWatch);
  if (cacheableExitCodes.has(result.code) && cache.packFingerprint === usedPackFingerprint && !readOutsideSource) {
    if (unkeyedInstall(cache.listed, seen)) return result;
    const inputs = extraInputs(cache.topLevel, cache.listed, seen);
    if (inputs) writeCacheEntry(directory, name, { ...result, inputs }, maxCacheEntries(), trackedCacheEntries);
  }
  return result;
}

export { cachedRun, stats };
