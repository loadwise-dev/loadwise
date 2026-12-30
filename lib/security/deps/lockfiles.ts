// Reads the packages a lockfile pins: [{ name, version, direct, dev, line, declarations }]
// with one entry per name@version. `dev` is true only when every occurrence is development-only, as
// far as the lockfile says.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { valid as validVersion } from 'semver';
import { noteOnce, noteUnreadable } from '../../shared/reporting/coverage-notes.js';
import { isRecord } from '../../shared/system/is-record.js';
import { isTempRoot, safeExists } from '../../shared/project-root.js';
import type { DependencyPathTrace, Lockfile, LockfilePackage, ManifestDeclaration } from '../types/lockfile.js';
import { yarnPackages } from './yarn-lock.js';
import { parseCargoLock } from './cargo-lock.js';
import { parseJsonFile } from '../../shared/system/read-json.js';
import { maskJsonComments } from '../../shared/system/jsonc-config.js';
import { relativePosix } from '../../shared/system/posix-path.js';
import { isPathInside, isPathInsideOrEqual } from '../../shared/system/path-inside.js';

/** The dependency groups a manifest or a lockfile entry lists by name. */
interface DependencyFields {
  dependencies?: Record<string, unknown>;
  devDependencies?: Record<string, unknown>;
  optionalDependencies?: Record<string, unknown>;
  peerDependencies?: Record<string, unknown>;
}

type DependencyField = keyof DependencyFields;

/** One `packages` entry of a package-lock.json. */
interface PackageLockEntry extends DependencyFields {
  name?: string;
  version?: string;
  link?: boolean;
  dev?: boolean;
}

interface PackageLockFile {
  lockfileVersion?: number;
  packages?: Record<string, PackageLockEntry>;
}

/** A node of the indentation tree `parseYamlMaps` reads; the root has indent -1. */
interface YamlNode {
  children: Map<string, YamlNode>;
  indent: number;
  line: number;
  value: string | undefined;
}

/** A direct dependency one pnpm importer declares. */
interface ImporterDependency {
  name: string;
  version: string;
  field: DependencyField;
}

interface PnpmImporter {
  importer: string;
  node: YamlNode;
}

interface ParseContext {
  root: string;
  filename: string;
  onSkipped?: (count: number) => void;
}

type LockfileParser = (text: string, context: ParseContext) => LockfilePackage[];

/** A lockfile found on disk: where it is, who owns it, and how to read it. */
interface LockfileLocation extends Lockfile {
  file: string;
  root: string;
  parse: LockfileParser;
  skippedNestedLockfile?: string;
}

const legacyLockfileKinds: { file: string; manager: string; parse: LockfileParser }[] = [
  { file: 'npm-shrinkwrap.json', manager: 'npm', parse: parsePackageLock },
  { file: 'package-lock.json', manager: 'npm', parse: parsePackageLock },
  { file: 'pnpm-lock.yaml', manager: 'pnpm', parse: parsePnpmLock },
  { file: 'yarn.lock', manager: 'yarn', parse: parseYarnLock },
];
const newerLockfileKinds = [
  { file: 'Cargo.lock', manager: 'cargo', parse: parseCargoLock },
  { file: 'deno.lock', manager: 'deno', parse: parseDenoLock },
  { file: 'bun.lock', manager: 'bun', parse: parseBunLock },
  { file: 'bun.lockb', manager: 'bun', parse: unsupportedBunBinaryLock },
];
const manifestDependencyFields: readonly DependencyField[] = [
  'dependencies',
  'devDependencies',
  'optionalDependencies',
  'peerDependencies',
];
// Versions that are not registry releases cannot be looked up in the advisory database.
const nonRegistryVersion = /^(?:link|file|workspace|portal|patch|git|github|https?):/;

function lockfileAt(root: string, kinds: typeof legacyLockfileKinds): LockfileLocation | undefined {
  const kind = kinds.find(({ file }) => safeExists(path.join(root, file)));
  if (kind) return { ...kind, filename: path.join(root, kind.file), root };
}

// Only one lockfile per folder is read. Name other managers' Cargo, Deno or Bun lockfiles beside
// it, since their packages get no advisory lookup.
function noteSkippedNewerLockfiles(location: LockfileLocation): void {
  if (location.skippedNestedLockfile) {
    noteOnce(
      `${location.filename}:skipped:${location.skippedNestedLockfile}`,
      `Note: dependency advice used the workspace lockfile ${location.filename}. The nearer ${location.skippedNestedLockfile} was not checked.`,
    );
  }
  const skipped = newerLockfileKinds.filter(
    ({ file, manager }) => manager !== location.manager && safeExists(path.join(location.root, file)),
  );
  if (!skipped.length) return;
  noteOnce(
    `${location.filename}:skipped-lockfiles`,
    `Note: dependency advice read only ${location.filename}; ${skipped.map(({ file }) => file).join(' and ')} in the same folder ${skipped.length === 1 ? 'was' : 'were'} not checked.`,
  );
}

// Keep the original workspace lookup for npm, pnpm and Yarn. Use the nearest newer inventory
// only when none of those exists inside the same ancestor search boundary.
function findLockfile(directory: string): LockfileLocation | undefined {
  // Real paths, because Windows may name the same folder with a short 8.3 name.
  let home: string;
  try {
    home = fs.realpathSync.native(os.homedir());
  } catch {
    home = path.resolve(os.homedir());
  }
  let newer: LockfileLocation | undefined;
  for (let current = path.resolve(directory); ; current = path.dirname(current)) {
    if (isTempRoot(current)) return newer;
    const legacy = lockfileAt(current, legacyLockfileKinds);
    if (legacy) return newer ? { ...legacy, skippedNestedLockfile: newer.filename } : legacy;
    newer ??= lockfileAt(current, newerLockfileKinds);
    const parent = path.dirname(current);
    let realParent: string | undefined;
    try {
      realParent = fs.realpathSync.native(parent);
    } catch {
      realParent = undefined;
    }
    if (parent === current || realParent === home || isTempRoot(parent)) return newer;
  }
}

function readManifest(directory: string): DependencyFields | undefined {
  try {
    return parseJsonFile(path.join(directory, 'package.json'));
  } catch (error) {
    if (!(error instanceof Error)) throw error;
    // A directory without package.json is expected; one that cannot be read or parsed loses its
    // direct-dependency marks.
    noteUnreadable({
      error,
      location: path.join(directory, 'package.json'),
      consequence: 'direct dependencies there were not marked',
    });
    return undefined;
  }
}

function manifestNames(manifest: DependencyFields | undefined, fields: readonly DependencyField[]): Set<string> {
  return new Set(fields.flatMap((field) => Object.keys(manifest?.[field] ?? {})));
}

function addPackage(packages: Map<string, LockfilePackage>, entry: LockfilePackage) {
  const { name, version, direct, dev } = entry;
  const key = `${name}@${version}`;
  const known = packages.get(key);
  if (!known) {
    packages.set(key, entry);
    return;
  }
  known.dev = known.dev && dev;
  if (known.patched || entry.patched) known.patched = Boolean(known.patched && entry.patched);
  if (entry.dependencyPathTraces) {
    known.dependencyPathTraces ??= [];
    known.dependencyPathTraces.push(...entry.dependencyPathTraces);
  }
  // Peer variants in a pnpm lockfile share one importer declaration list.
  if (known.declarations !== entry.declarations) known.declarations = known.declarations.concat(entry.declarations);
  known.direct = known.direct || direct;
}

function lineIndex(text: string, pattern: RegExp) {
  const lines = new Map<string, number>();
  text.split(/\r?\n/).forEach((lineText, index) => {
    const match = pattern.exec(lineText);
    if (match && !lines.has(match[1])) lines.set(match[1], index + 1);
  });
  return lines;
}

function npmDependencyLocation(
  entries: Record<string, PackageLockEntry>,
  directory: string,
  name: string,
): string | undefined {
  for (let parent = directory || '.'; ; parent = path.posix.dirname(parent)) {
    const location = path.posix.join(parent, 'node_modules', name);
    if (Object.hasOwn(entries, location)) return location;
    if (parent === '.' || parent === path.posix.dirname(parent)) return undefined;
  }
}

// Resolve declarations from each project manifest to the nearest installed copy, including hoists.
function npmManifestOwners(entries: Record<string, PackageLockEntry>, root: string): Map<string, string[]> {
  const owners = new Map<string, string[]>();
  for (const [directory, manifest] of Object.entries(entries)) {
    if (directory && directory.split('/').some((part) => !part || part === '..' || part === 'node_modules')) continue;
    const absolute = path.resolve(root, directory);
    const relative = path.relative(root, absolute);
    if (relative.startsWith('..' + path.sep) || relative === '..' || path.isAbsolute(relative)) continue;
    for (const name of manifestNames(manifest, manifestDependencyFields)) {
      const location = npmDependencyLocation(entries, directory, name);
      if (!location) continue;
      const directories = owners.get(location) ?? [];
      directories.push(absolute);
      owners.set(location, directories);
    }
  }
  return owners;
}

const npmInstalledPackage = /(?:^|\/)node_modules\/((?:@[^/]+\/)?[^/]+)$/;
const npmDependencyName = /^(?:@[^/]+\/)?[^/]+$/;
const relativePathSegment = /(?:^|\/)\.{1,2}$/;

function npmDependencyTraces(
  entries: Record<string, PackageLockEntry>,
  owners: ReadonlyMap<string, string[]>,
  root: string,
): ReadonlyMap<string, DependencyPathTrace> {
  const traces = new Map<string, DependencyPathTrace>();
  const pending: DependencyPathTrace[] = [];
  const record = (location: string, project: string, previous?: DependencyPathTrace) => {
    if (traces.has(location)) return;
    const entry = entries[location];
    const installedName = npmInstalledPackage.exec(location)?.[1];
    if (!installedName || entry.link || !entry.version) return;
    const trace = { project, location, identity: `${entry.name ?? installedName}@${entry.version}`, previous };
    traces.set(location, trace);
    pending.push(trace);
  };
  const recordDependencies = (parent: DependencyPathTrace, directory: string, names: ReadonlySet<string>) => {
    for (const name of names) {
      if (!npmDependencyName.test(name) || relativePathSegment.test(name)) continue;
      const location = npmDependencyLocation(entries, directory, name);
      if (location) record(location, parent.project, parent);
    }
  };
  for (const [location, [directory]] of owners) {
    const project = relativePosix(root, directory) || '.';
    record(location, project);
  }
  // Visit each installed location once. Retain predecessors so only findings need to expand a path.
  for (let index = 0; index < pending.length; index++) {
    const parent = pending[index];
    const entry = entries[parent.location];
    const peerDirectory = parent.location.replace(npmInstalledPackage, '');
    recordDependencies(parent, parent.location, manifestNames(entry, ['dependencies', 'optionalDependencies']));
    recordDependencies(parent, peerDirectory, manifestNames(entry, ['peerDependencies']));
  }
  return traces;
}

function parsePackageLock(text: string, { root, filename }: ParseContext): LockfilePackage[] {
  const lock: PackageLockFile = JSON.parse(text);
  if (!lock || typeof lock !== 'object' || Array.isArray(lock)) throw new Error('Expected a package lock object.');
  if (!lock.packages || ![2, 3].includes(lock.lockfileVersion ?? 0))
    throw new Error(
      `${path.basename(filename)} lockfileVersion ${lock.lockfileVersion ?? 'unknown'} is not supported; use npm lockfile version 2 or 3.`,
    );
  const lines = lineIndex(text, /^\s*"((?:[^"]+\/)?node_modules\/[^"]+)":\s*\{/);
  if (
    typeof lock.packages !== 'object' ||
    Array.isArray(lock.packages) ||
    !Object.values(lock.packages).every(isRecord)
  )
    throw new Error('Expected package lock entries to be objects.');
  const owners = npmManifestOwners(lock.packages, root);
  const traces = npmDependencyTraces(lock.packages, owners, root);
  const packages = new Map<string, LockfilePackage>();
  for (const [location, entry] of Object.entries(lock.packages)) {
    const installed = npmInstalledPackage.exec(location)?.[1];
    if (!installed || entry.link || !entry.version) continue;
    const name = entry.name ?? installed;
    const manifestDirectories = owners.get(location) ?? [];
    const trace = traces.get(location);
    addPackage(packages, {
      name,
      version: entry.version,
      direct: manifestDirectories.length > 0,
      dev: entry.dev === true,
      line: lines.get(location) ?? 1,
      declarations: manifestDirectories.map((directory) => ({ directory, name: installed })),
      ...(trace?.previous && { dependencyPathTraces: [trace] }),
    });
  }
  return [...packages.values()];
}

function splitFlowEntries(text: string): string[] {
  const entries: string[] = [];
  let start = 0;
  let depth = 0;
  let quote: string | undefined;
  for (let index = 0; index < text.length; index++) {
    const ch = text[index];
    if (quote) {
      if (ch === '\\' && quote === '"') index++;
      else if (ch === quote) quote = undefined;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
    } else if (ch === '{' || ch === '[') {
      depth++;
    } else if (ch === '}' || ch === ']') {
      depth = Math.max(0, depth - 1);
    } else if (ch === ',' && depth === 0) {
      entries.push(text.slice(start, index));
      start = index + 1;
    }
  }
  entries.push(text.slice(start));
  return entries;
}

function populateFlowMap(node: YamlNode, rawValue: string, indent: number, line: number): void {
  const inner = rawValue.slice(1, -1).trim();
  if (!inner) return;
  for (const part of splitFlowEntries(inner)) {
    const quotedKey = /^\s*(?:'(?:[^']|'')*'|"(?:[^"\\]|\\.)*")\s*:/.exec(part);
    const colon = quotedKey ? quotedKey[0].length - 1 : part.indexOf(':');
    if (colon === -1) continue;
    const rawKey = part.slice(0, colon).trim();
    const key = unquote(rawKey);
    const val = part.slice(colon + 1).trim();
    if (!key) continue;
    const child: YamlNode = {
      children: new Map(),
      indent: indent + 2,
      line,
      value: val ? unquote(val) : undefined,
    };
    if (val.startsWith('{') && val.endsWith('}')) populateFlowMap(child, val, indent + 2, line);
    node.children.set(key, child);
  }
}

// A minimal reader for the block-style YAML of a pnpm lockfile: nested maps with plain or quoted
// keys, plus inline YAML flow maps (`{ k: v }`).
function parseYamlMaps(text: string): YamlNode {
  const rootNode: YamlNode = { children: new Map(), indent: -1, line: 0, value: undefined };
  const stack = [rootNode];
  const keyPattern = /^(?:'((?:[^']|'')*)'\s*|"((?:[^"\\]|\\.)*)"\s*|(.*?)):(?:\s(.*))?$/;
  text.split(/\r?\n/).forEach((lineText, index) => {
    const trimmed = lineText.trimStart();
    if (!trimmed || trimmed.startsWith('#') || trimmed.startsWith('- ') || !lineText.includes(':')) return;
    const match = keyPattern.exec(trimmed);
    if (!match) return;
    const indent = lineText.length - trimmed.length;
    const key = (match[1]?.replaceAll("''", "'") ?? match[2] ?? match[3]).trim();
    const rawValue = match[4]?.trimStart().split(/\s#/, 1)[0].trimEnd();
    while ((stack.at(-1)?.indent ?? -1) >= indent) stack.pop();
    const node: YamlNode = {
      children: new Map(),
      indent,
      line: index + 1,
      value: rawValue ? unquote(rawValue) : undefined,
    };
    if (rawValue && rawValue.startsWith('{') && rawValue.endsWith('}')) {
      populateFlowMap(node, rawValue, indent, index + 1);
    }
    stack.at(-1)?.children.set(key, node);
    stack.push(node);
  });
  return rootNode;
}

function unquote(value: string) {
  return /^(['"]).*\1$/.test(value) ? value.slice(1, -1) : value;
}

// 'name@1.2.3(peer@4.5.6)', '/name@1.2.3' and the older '/name/1.2.3_peer' all name one package
// version.
function splitPnpmKey(key: string): { name: string; version: string } | undefined {
  const identity = /^\/?((?:@[^/]+\/)?[^/@(]+)[/@]([^_(]+)/.exec(key);
  if (!identity) return undefined;
  return { name: identity[1], version: identity[2] };
}

function pnpmImporters(lock: YamlNode): PnpmImporter[] {
  const importers = lock.children.get('importers');
  if (importers) return [...importers.children].map(([importer, node]) => ({ importer, node }));
  return [{ importer: '.', node: lock }];
}

// name -> { version, dev } for the direct dependencies one importer declares.
function importerDependencies(importerNode: YamlNode): ImporterDependency[] {
  const result: ImporterDependency[] = [];
  for (const field of manifestDependencyFields) {
    for (const [name, node] of importerNode.children.get(field)?.children ?? []) {
      const version = node.children.get('version')?.value ?? node.value;
      if (version && !nonRegistryVersion.test(version)) result.push({ name, version, field });
    }
  }
  return result;
}

function pnpmProductionKeys(lock: YamlNode, importers: readonly PnpmImporter[]): Set<string> | undefined {
  const snapshots = lock.children.get('snapshots');
  if (!snapshots) return undefined;
  const reached = new Set<string>();
  const pending: string[] = [];
  for (const { node } of importers) {
    for (const { name, version, field } of importerDependencies(node)) {
      if (field !== 'devDependencies') pending.push(pnpmReference(name, version));
    }
  }
  for (let key = pending.pop(); key !== undefined; key = pending.pop()) {
    if (reached.has(key)) continue;
    reached.add(key);
    const snapshot = snapshots.children.get(key);
    for (const field of ['dependencies', 'optionalDependencies']) {
      queuePnpmDependencies(snapshot, field, pending);
    }
  }
  return reached;
}

function queuePnpmDependencies(snapshot: YamlNode | undefined, field: string, pending: string[]) {
  for (const [name, node] of snapshot?.children.get(field)?.children ?? []) {
    if (node.value) pending.push(pnpmReference(name, node.value));
  }
}

function pnpmReference(name: string, version: string): string {
  const reference = version.replace(/^npm:/, '');
  // An importer can give just the version and a peer suffix containing its own @.
  if (reference.includes('_') && validVersion(reference.split('_', 1)[0])) return `${name}@${reference}`;
  return splitPnpmKey(reference) ? reference.replace(/^\//, '') : `${name}@${reference}`;
}

function parsePnpmLock(text: string, { root }: ParseContext): LockfilePackage[] {
  const lock = parseYamlMaps(text);
  const importers = pnpmImporters(lock);
  const declarations = new Map<string, ManifestDeclaration[]>();
  for (const { importer, node } of importers) {
    const directory = path.resolve(root, importer);
    if (!isPathInsideOrEqual(root, directory)) continue;
    for (const { name, version } of importerDependencies(node)) {
      const parsed = splitPnpmKey(pnpmReference(name, version));
      if (!parsed) continue;
      const key = `${parsed.name}@${parsed.version}`;
      const declaration = declarations.get(key) ?? [];
      declaration.push({ directory, name });
      declarations.set(key, declaration);
    }
  }
  const productionKeys = pnpmProductionKeys(lock, importers);
  const productionVersions = new Set(
    [...(productionKeys ?? [])].map(splitPnpmKey).map((parsed) => parsed && `${parsed.name}@${parsed.version}`),
  );
  const packages = new Map<string, LockfilePackage>();
  for (const [key, node] of lock.children.get('packages')?.children ?? []) {
    const parsed = splitPnpmKey(key);
    if (!parsed || nonRegistryVersion.test(parsed.version)) continue;
    const dev = productionKeys
      ? !productionVersions.has(`${parsed.name}@${parsed.version}`)
      : node.children.get('dev')?.value === 'true';
    const declaration = declarations.get(`${parsed.name}@${parsed.version}`);
    addPackage(packages, {
      ...parsed,
      direct: Boolean(declaration),
      dev,
      line: node.line,
      declarations: declaration ?? [],
    });
  }
  return [...packages.values()];
}

function parseYarnLock(text: string, { root }: ParseContext): LockfilePackage[] {
  const packages = new Map<string, LockfilePackage>();
  for (const entry of yarnPackages(text, root, readManifest(root))) addPackage(packages, entry);
  return [...packages.values()];
}

const registryPin = /^((?:@[a-z0-9._-]+\/)?[a-z0-9._-]+)@(\d[^_]*)(?:_(.+))?$/i;
const publicNpmRegistry = /^https:\/\/registry\.npmjs\.org(?:\/|$)/;
// Workspace, linked and local file packages come from the project itself, not from a registry.
const localBunIdentity = /^(?:@[^/@]+\/)?[^@]+@(?:workspace|link|file):/;

function pinnedNpmPackage(key: string, line: number, allowPeerSuffix = false): LockfilePackage | undefined {
  const identity = registryPin.exec(key);
  if (!identity) return;
  const [, name, version, peerSuffix] = identity;
  if (!validVersion(version) || (!allowPeerSuffix && peerSuffix)) return;
  return { name, version, line, direct: false, dev: false, declarations: [], productionReachability: 'unknown' };
}

function denoUsesDefaultRegistry(root: string): boolean {
  // A lock without an explicit tarball does not establish the registry when either npmrc can override it.
  return (
    !process.env.NPM_CONFIG_REGISTRY &&
    !process.env.npm_config_registry &&
    !npmrcOverridesRegistry(path.join(root, '.npmrc')) &&
    !npmrcOverridesRegistry(path.join(os.homedir(), '.npmrc'))
  );
}

function parseDenoLock(text: string, { root, filename, onSkipped }: ParseContext): LockfilePackage[] {
  const lock: unknown = JSON.parse(text);
  if (!isRecord(lock) || lock.version !== '5') {
    const version = isRecord(lock) && typeof lock.version === 'string' ? lock.version : 'unknown';
    throw new Error(`deno.lock version ${version} is not supported; use Deno lockfile version 5.`);
  }
  if (lock.npm !== undefined && !isRecord(lock.npm)) throw new Error('deno.lock has an invalid npm package map.');
  const npm = lock.npm ?? {};
  const jsrCount = isRecord(lock.jsr) ? Object.keys(lock.jsr).length : 0;
  const urlCount = new Set([lock.remote, lock.redirects].filter(isRecord).flatMap((map) => Object.keys(map))).size;
  const lines = lineIndex(text, /^\s*"([^"]+)":\s*\{/);
  const defaultRegistry = denoUsesDefaultRegistry(root);
  const packages = new Map<string, LockfilePackage>();
  let unsupportedNpmCount = 0;
  for (const [key, entry] of Object.entries(npm)) {
    const pin =
      isRecord(entry) &&
      (entry.tarball === undefined
        ? defaultRegistry
        : typeof entry.tarball === 'string' && publicNpmRegistry.test(entry.tarball)) &&
      pinnedNpmPackage(key, lines.get(key) ?? 1, true);
    if (pin) addPackage(packages, pin);
    else unsupportedNpmCount++;
  }
  const skipped = jsrCount + urlCount + unsupportedNpmCount;
  if (skipped) {
    onSkipped?.(skipped);
    noteOnce(
      `${filename}:deno-advisory-inputs`,
      `Note: dependency advice skipped ${jsrCount} JSR, ${urlCount} URL and ${unsupportedNpmCount} non-public-registry or unresolved npm identities in ${filename}.`,
    );
  }
  return [...packages.values()];
}

function npmrcOverridesRegistry(filename: string): boolean {
  try {
    return /^[^\S\r\n\u2028\u2029]*(?:@[^:\s]+:)?registry\s*=/im.test(fs.readFileSync(filename, 'utf8'));
  } catch (error) {
    return !isRecord(error) || (error.code !== 'ENOENT' && error.code !== 'ENOTDIR');
  }
}

function bunUsesDefaultRegistry(root: string): boolean {
  const home = os.homedir();
  const { BUN_CONFIG_REGISTRY, NPM_CONFIG_REGISTRY, NPM_CONFIG_USERCONFIG, XDG_CONFIG_HOME } = process.env;
  const configHome = XDG_CONFIG_HOME && path.isAbsolute(XDG_CONFIG_HOME) ? XDG_CONFIG_HOME : home;
  const userNpmrc = NPM_CONFIG_USERCONFIG ? path.resolve(root, NPM_CONFIG_USERCONFIG) : path.join(configHome, '.npmrc');
  // An empty lockfile entry carries no provenance when Bun's default or scoped registry can be overridden.
  return (
    !BUN_CONFIG_REGISTRY &&
    !NPM_CONFIG_REGISTRY &&
    !process.env.npm_config_registry &&
    !safeExists(path.join(root, 'bunfig.toml')) &&
    !safeExists(path.join(configHome, '.bunfig.toml')) &&
    !npmrcOverridesRegistry(path.join(root, '.npmrc')) &&
    !npmrcOverridesRegistry(userNpmrc) &&
    (configHome === home || Boolean(NPM_CONFIG_USERCONFIG) || !npmrcOverridesRegistry(path.join(home, '.npmrc')))
  );
}

const stringsAndTrailingCommas = /"(?:\\[\s\S]|[^"\\])*"|,(?=\s*[}\]])/g;

// bun.lock is JSON with comments and trailing commas.
function parseBunLockJson(filename: string, text: string): unknown {
  try {
    const json = maskJsonComments(filename, text.replace(/^\uFEFF/, ''));
    return JSON.parse(json.replaceAll(stringsAndTrailingCommas, (token) => (token === ',' ? '' : token)));
  } catch {
    throw new Error('bun.lock could not be parsed as text JSON with comments.');
  }
}

function parseBunLock(text: string, { root, filename, onSkipped }: ParseContext): LockfilePackage[] {
  const lock = parseBunLockJson(filename, text);
  if (!isRecord(lock) || typeof lock.lockfileVersion !== 'number' || ![0, 1, 2, 3].includes(lock.lockfileVersion)) {
    throw new Error('bun.lock uses an unsupported lockfile version; use Bun text lockfile version 0, 1, 2 or 3.');
  }
  if (!isRecord(lock.packages)) throw new Error('bun.lock has an invalid packages map.');
  const lines = lineIndex(text, /^\s*"([^"]+)":\s*\[/);
  const defaultRegistry = bunUsesDefaultRegistry(root);
  const packages = new Map<string, LockfilePackage>();
  let skipped = 0;
  for (const [key, entry] of Object.entries(lock.packages)) {
    const [identity, registry] = Array.isArray(entry) ? entry : [];
    if (typeof identity === 'string' && localBunIdentity.test(identity)) continue;
    const pin =
      typeof identity === 'string' &&
      typeof registry === 'string' &&
      ((registry === '' && defaultRegistry) || publicNpmRegistry.test(registry)) &&
      pinnedNpmPackage(identity, lines.get(key) ?? 1);
    if (pin) addPackage(packages, pin);
    else skipped++;
  }
  if (skipped) {
    onSkipped?.(skipped);
    noteOnce(
      `${filename}:bun-advisory-inputs`,
      `Note: dependency advice skipped ${skipped} non-public-registry or unresolved identities in ${filename}.`,
    );
  }
  return [...packages.values()];
}

function unsupportedBunBinaryLock(): never {
  throw new Error(
    'Legacy bun.lockb is not supported; run bun install --save-text-lockfile --frozen-lockfile --lockfile-only to produce bun.lock.',
  );
}

function readLockfilePackages(lockfile: LockfileLocation, onSkipped?: (count: number) => void): LockfilePackage[] {
  const text = fs.readFileSync(lockfile.filename, 'utf8');
  noteSkippedNewerLockfiles(lockfile);
  return lockfile.parse(text, { root: lockfile.root, filename: lockfile.filename, onSkipped });
}

// Cache only for this scan so edits and workspace link changes are visible on the next run.
function createManifestLocator(root: string) {
  let realRoot: string | undefined;
  const manifests = new Map<string, string[]>();
  function readManifest(filename: string): string[] {
    try {
      realRoot ??= fs.realpathSync.native(root);
      const manifest = fs.realpathSync.native(filename);
      if (!isPathInside(realRoot, manifest)) return [];
      return fs.readFileSync(manifest, 'utf8').split(/\r?\n/);
    } catch {
      // Missing and unreadable manifests fall back to the lockfile.
      return [];
    }
  }

  return (declarations: readonly ManifestDeclaration[]) => {
    for (const { name, directory } of declarations) {
      const filename = path.join(directory, 'package.json');
      let lines = manifests.get(filename);
      if (!lines) {
        lines = readManifest(filename);
        manifests.set(filename, lines);
      }
      const needle = JSON.stringify(name) + ':';
      const index = lines.findIndex((lineText) => lineText.trimStart().startsWith(needle));
      if (index >= 0) return { file: filename, line: index + 1 };
    }
  };
}

export { findLockfile, readLockfilePackages, createManifestLocator };
