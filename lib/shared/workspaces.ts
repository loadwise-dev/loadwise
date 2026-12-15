// Finds the packages of a monorepo and the TypeScript config each one analyses with. Supports npm/yarn
// `workspaces` (array or { packages }), pnpm-workspace.yaml and lerna.json, with the globs of lib/shared/system/glob.ts.
import fs from 'node:fs';
import path from 'node:path';
import { hasWorkspaceDeclaration, readJson, readText } from './workspace-manifest.js';
import { globExpression } from './system/glob.js';
import { errorCode } from './system/error-code.js';
import { noteUnreadable } from './reporting/coverage-notes.js';
import { isRecord } from './system/is-record.js';
import { isPathInsideOrEqual } from './system/path-inside.js';
import { isTempRoot, realDirectory } from './project-root.js';
import { fileKey } from './system/file-key.js';
import * as ts from 'typescript';
import { listFiles, readChildDirectory } from './system/project-files.js';
import { workspaceGitEntries } from './system/git-inventory.js';
import { matchUnscopedName, unmatchedWorkspaceMessage } from './workspace-selector-names.js';
import { scopedWorkspaceDirectories, workspaceBoundary, workspaceBoundaryError } from './workspace-selection.js';
import { normalizeSlashes, relativePosix } from './system/posix-path.js';

export interface WorkspaceDirectory {
  name: string;
  directory: string;
}

export interface WorkspacePackage extends WorkspaceDirectory {
  config: string;
}

const projectConfigs = ['tsconfig.json', 'jsconfig.json'];
type WorkspacePath = (filename: string) => string | undefined;
const declaredPath: WorkspacePath = (filename) => filename;

function statIfPresent(filename: string | undefined): fs.Stats | undefined {
  return filename === undefined ? undefined : fs.statSync(filename, { throwIfNoEntry: false });
}

function isFile(filename: string | undefined): boolean {
  return statIfPresent(filename)?.isFile() === true;
}

function projectConfig(directory: string, resolvePath = declaredPath): string | undefined {
  return projectConfigs.map((name) => path.join(directory, name)).find((candidate) => isFile(resolvePath(candidate)));
}

function isPlainWorkspaceGlob(pattern: string): boolean {
  // YAML permits compact mappings as flow entries and resolves unquoted base-prefixed integers.
  if (/(?:^\?(?:[ \t]|$)|:(?:[ \t]|$))/.test(pattern) || /^(?:0o[0-7]+|0x[0-9a-fA-F]+)$/.test(pattern)) return false;
  return !/^(?:[!&*]|[-+]?(?:\.\d+|\d+(?:\.\d*)?)(?:e[-+]?\d+)?$|true$|false$|null$|~$)/i.test(pattern);
}

function quotedWorkspacePattern(value: string): string | undefined {
  if (value.startsWith("'")) return value.slice(1, -1).replaceAll("''", "'");
  try {
    return JSON.parse(value);
  } catch {
    return undefined;
  }
}

function pnpmFlowPatterns(text: string, filename: string): string[] {
  const patterns: string[] = [];
  const separator = /(?:\s|#[^\r\n]*(?:\r?\n|$))*/y;
  const value = /"(?:[^"\\\r\n]|\\.)*"|'(?:[^'\r\n]|'')*'|([^\n\r,[\]{}"'#]+)(?=[,\]]|[\r\n]\s*[,\]])/y;
  let offset = 1;
  while (offset < text.length) {
    separator.lastIndex = offset;
    separator.exec(text);
    offset = separator.lastIndex;
    if (/^\][ \t]*(?:#[^\r\n]*)?(?:\r?\n|$)/.test(text.slice(offset))) return patterns;
    value.lastIndex = offset;
    const match = value.exec(text);
    if (!match) break;
    const plain = match[1];
    const pattern = plain === undefined ? quotedWorkspacePattern(match[0]) : plain.trim();
    if (!pattern?.trim() || (plain !== undefined && !isPlainWorkspaceGlob(pattern))) break;
    patterns.push(pattern);
    separator.lastIndex = value.lastIndex;
    separator.exec(text);
    offset = separator.lastIndex;
    if (text[offset] === ',') offset++;
    else if (text[offset] !== ']') break;
  }
  throw new Error(`Invalid packages flow sequence in ${filename}. Use a list of non-empty workspace globs.`);
}

function pnpmBlockPattern(value: string, filename: string): string {
  if (!/^['"]/.test(value)) {
    const comment = value.search(/\s#/);
    const pattern = comment < 0 ? value : value.slice(0, comment).trimEnd();
    if (!isPlainWorkspaceGlob(pattern)) throw new Error('Invalid unquoted workspace glob in ' + filename);
    return pattern;
  }
  const quoted = /^(?:"(?:[^"\\]|\\.)*"|'(?:[^']|'')*')(?=\s*(?:#|$))/.exec(value);
  const pattern = quoted && quotedWorkspacePattern(quoted[0]);
  if (!pattern?.trim()) throw new Error('Invalid quoted workspace glob in ' + filename);
  return pattern;
}

// Read only the top-level packages list, which may use either sequence layout.
function pnpmPatterns(text: string, filename: string): string[] {
  const flow = /^packages[ \t]*:[ \t]*(?=\[)/m.exec(text);
  if (flow) return pnpmFlowPatterns(text.slice(flow.index + flow[0].length), filename);
  const patterns: string[] = [];
  let inPackages = false;
  for (const line of text.split(/\r?\n/)) {
    const content = line.trimEnd();
    if (!content.trim() || content.trim().startsWith('#')) continue;
    const item = inPackages && /^\s*-\s+(\S.*)$/.exec(content);
    if (item) {
      patterns.push(pnpmBlockPattern(item[1], filename));
    } else if (/^\S/.test(content)) {
      inPackages = /^packages\s*:(?:\s+#.*)?$/.test(content);
      if (!inPackages && /^packages\s*:/.test(content)) {
        throw new Error(
          `Unsupported packages list in ${filename}. Put each workspace glob on its own "- pattern" line under "packages:".`,
        );
      }
    }
  }
  return patterns;
}

function isPatternList(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((pattern) => typeof pattern === 'string' && pattern.trim());
}

function patternList(patterns: unknown, field: string, filename: string): string[] {
  if (!isPatternList(patterns)) {
    throw new Error(`${field} in ${filename} must be an array of non-empty strings.`);
  }
  return patterns;
}

function workspacePatterns(root: string, resolvePath = containedWorkspacePath(workspaceBoundary(root))): string[] {
  const manifestFile = path.join(root, 'package.json');
  const manifest = readJson(resolvePath(manifestFile));
  const declared = manifest?.workspaces;
  const fromManifest = Array.isArray(declared) ? declared : isRecord(declared) ? declared.packages : undefined;
  if (declared !== undefined) return patternList(fromManifest, 'workspaces', manifestFile);
  const pnpmFile = path.join(root, 'pnpm-workspace.yaml');
  const pnpmText = readText(resolvePath(pnpmFile));
  if (pnpmText !== undefined) return pnpmPatterns(pnpmText, pnpmFile);
  const lernaFile = path.join(root, 'lerna.json');
  const lerna = readJson(resolvePath(lernaFile));
  return lerna?.packages === undefined ? [] : patternList(lerna.packages, 'packages', lernaFile);
}

// A recursive glob can match an inaccessible directory before it tries to list its children.
function workspaceGlobStat(filename: string, resolvePath: WorkspacePath): fs.Stats | undefined {
  try {
    return statIfPresent(resolvePath(filename));
  } catch (error) {
    const code = errorCode(error);
    if (code !== 'EACCES' && code !== 'EPERM' && code !== 'ENOTDIR' && code !== 'ENOENT') throw error;
    noteUnreadable({ error, location: JSON.stringify(filename), consequence: 'skipped this workspace candidate' });
    return undefined;
  }
}

function subdirectories(directory: string | undefined): string[] {
  if (directory === undefined) return [];
  return readChildDirectory(directory)
    .filter((entry) => entry.isDirectory() && entry.name !== 'node_modules' && !entry.name.startsWith('.'))
    .map((entry) => entry.name);
}

// Directories under `directory` matching the remaining glob segments; `**` spans zero or more
// levels. A membership query visits only directories on the path to its target.
function matchSegments(
  directory: string,
  segments: readonly string[],
  search: { matches: Set<string>; target: string | undefined; resolvePath: WorkspacePath; visited: Set<string> },
): void {
  const { matches, target, resolvePath, visited } = search;
  if (target && !isPathInsideOrEqual(directory, target)) return;
  // A pattern such as **/*/** can reach the same suffix through several partitions.
  const state = segments.length + ':' + directory;
  if (visited.has(state)) return;
  visited.add(state);
  if (!segments.length) {
    if (!target || path.relative(directory, target) === '') matches.add(directory);
    return;
  }
  const [segment, ...rest] = segments;
  if (segment === '**') {
    matchSegments(directory, rest, search);
    if (target && path.relative(directory, target) === '') return;
    for (const name of subdirectories(resolvePath(directory)))
      matchSegments(path.join(directory, name), segments, search);
    return;
  }
  if (!/[*?{]/.test(segment)) {
    const next = path.join(directory, segment);
    if (workspaceGlobStat(next, resolvePath)?.isDirectory()) matchSegments(next, rest, search);
    return;
  }
  const matcher = globExpression(segment);
  for (const name of subdirectories(resolvePath(directory)))
    if (matcher.test(name)) matchSegments(path.join(directory, name), rest, search);
}

function expandPattern(
  root: string,
  pattern: string,
  target: string | undefined,
  resolvePath: WorkspacePath,
): Set<string> {
  const segments = normalizeSlashes(pattern)
    .replace(/^\.\//, '')
    .split('/')
    .filter((segment) => segment && segment !== '.')
    .filter((segment, index, all) => segment !== '**' || all[index - 1] !== '**');
  const matches = new Set<string>();
  if (segments.some((segment) => segment === '..' || segment.includes('\0'))) return matches;
  matchSegments(root, segments, { matches, target, resolvePath, visited: new Set() });
  return matches;
}

function packageDirectories(
  root: string,
  patterns: readonly string[],
  target?: string,
  resolvePath = containedWorkspacePath(workspaceBoundary(root)),
): string[] {
  const included = new Set<string>();
  for (const pattern of patterns) {
    const exclude = pattern.startsWith('!');
    const glob = exclude ? pattern.slice(1) : pattern;
    for (const directory of expandPattern(root, glob, target, resolvePath)) {
      if (exclude) included.delete(directory);
      else included.add(directory);
    }
  }
  included.delete(root);
  return [...included]
    .filter((directory) => workspaceGlobStat(path.join(directory, 'package.json'), resolvePath)?.isFile())
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

function declaredWorkspaceDirectories(
  root: string,
  resolvePath = containedWorkspacePath(workspaceBoundary(root)),
): string[] {
  return packageDirectories(root, workspacePatterns(root, resolvePath), undefined, resolvePath);
}

function isWorkspaceMember(root: string, directory: string): boolean {
  return packageDirectories(root, workspacePatterns(root), directory).some(
    (member) => path.relative(member, directory) === '',
  );
}

// { packages: [{ name, directory, config }], withoutConfig: [{ name, directory }] } for a monorepo root;
// both lists are empty when the root declares no workspaces.
// The doctor uses canonical paths for filesystem access and keeps declared paths for selectors and display.
function discoverResolvedWorkspaces(
  root: string,
  resolvePath = containedWorkspacePath(workspaceBoundary(root)),
  onUnreadableWorkspace?: () => void,
): { packages: WorkspacePackage[]; withoutConfig: WorkspaceDirectory[] } {
  const packages: WorkspacePackage[] = [];
  const withoutConfig: WorkspaceDirectory[] = [];
  for (const directory of declaredWorkspaceDirectories(root, resolvePath)) {
    try {
      const manifest = resolvePath(path.join(directory, 'package.json'));
      if (manifest === undefined) continue;
      const manifestName = readJson(manifest)?.name;
      const name = typeof manifestName === 'string' ? manifestName : path.relative(root, directory);
      const config = projectConfig(directory, resolvePath);
      if (config) packages.push({ name, directory, config });
      else withoutConfig.push({ name, directory });
    } catch (error) {
      if (!onUnreadableWorkspace) throw error;
      onUnreadableWorkspace();
    }
  }
  return { packages, withoutConfig };
}

function containedWorkspacePath(withinBoundary: (filename: string) => boolean): WorkspacePath {
  return (filename) => (withinBoundary(filename) ? filename : undefined);
}

function discoverWorkspaces(
  root: string,
  selectors: readonly string[] = [],
  caller = process.cwd(),
): { packages: WorkspacePackage[]; withoutConfig: WorkspaceDirectory[] } {
  if (!selectors.length) return discoverResolvedWorkspaces(root);
  const withinBoundary = workspaceBoundary(root);
  const resolvePath = containedWorkspacePath(withinBoundary);
  const requirePath = (filename: string): string => {
    const resolved = resolvePath(filename);
    if (resolved === undefined) throw new Error(workspaceBoundaryError);
    return resolved;
  };
  const directories = packageDirectories(root, workspacePatterns(root, requirePath), undefined, resolvePath);
  const readWorkspace = (directory: string): WorkspaceDirectory => {
    const manifestName = readJson(requirePath(path.join(directory, 'package.json')))?.name;
    return { name: typeof manifestName === 'string' ? manifestName : path.relative(root, directory), directory };
  };
  const workspaces = scopedWorkspaceDirectories(root, selectors, {
    caller,
    candidates: directories,
    withinBoundary,
    readWorkspace,
  });
  const packages: WorkspacePackage[] = [];
  const withoutConfig: WorkspaceDirectory[] = [];
  for (const workspace of workspaces) {
    const config = projectConfig(workspace.directory, requirePath);
    if (config) packages.push({ ...workspace, config });
    else withoutConfig.push(workspace);
  }
  return { packages, withoutConfig };
}

function projectPathWithin(root: string): WorkspacePath {
  // This checks the current path. Subsequent filesystem operations are separate from resolution.
  const resolvedRoot = fs.realpathSync.native(root);
  return (filename) => {
    try {
      const resolved = fs.realpathSync.native(filename);
      return isPathInsideOrEqual(resolvedRoot, resolved) ? resolved : undefined;
    } catch (error) {
      const code = errorCode(error);
      if (code === 'ENOENT' || code === 'ENOTDIR') return undefined;
      throw error;
    }
  };
}

function isPackageRoot(directory: string): boolean {
  return isFile(path.join(directory, 'package.json')) || fs.existsSync(path.join(directory, '.git'));
}

function includesSourceUnder(config: string, directory: string): boolean {
  // An uninstalled base config still leaves the include list readable.
  const parsed = ts.getParsedCommandLineOfConfigFile(
    config,
    {},
    { ...ts.sys, onUnRecoverableConfigFileDiagnostic() {} },
  );
  return (parsed?.fileNames ?? []).some(
    (file) => /\.[cm]?[jt]sx?$/i.test(file) && !/\.d\.[cm]?ts$/i.test(file) && isPathInsideOrEqual(directory, file),
  );
}

// A folder inside a package is checked with the nearest ancestor config whose program includes
// files under it, searching no higher than the package or repository root. A folder that is itself
// that root has no ancestor config.
function coveringConfig(directory: string): string | undefined {
  let current = path.resolve(directory);
  while (!isPackageRoot(current)) {
    const parent = path.dirname(current);
    if (parent === current) return undefined;
    current = parent;
    const config = projectConfigs
      .map((name) => path.join(current, name))
      .find((candidate) => isFile(candidate) && includesSourceUnder(candidate, directory));
    if (config) return config;
  }
  return undefined;
}

// Empty changed-line scans still need project rule packs, even without a compiler program.
export function sourceSettingsDirectory(project: string | undefined): string {
  const input = path.resolve(project ?? '.');
  if (isFile(input)) return path.dirname(input);
  const config = projectConfig(input) ?? coveringConfig(input);
  return config ? path.dirname(config) : input;
}

function packagesByName(workspaceRoot: string, patterns: readonly string[]): Map<string, string> {
  const packages = new Map<string, string>();
  const resolvePath = containedWorkspacePath(workspaceBoundary(workspaceRoot));
  for (const directory of packageDirectories(workspaceRoot, patterns, undefined, resolvePath)) {
    try {
      const name = readJson(resolvePath(path.join(directory, 'package.json')))?.name;
      if (typeof name === 'string') packages.set(name, directory);
    } catch {
      // A sibling with an unreadable manifest cannot resolve an import by package name.
    }
  }
  return packages;
}

// Maps each workspace package name of the monorepo around `directory` to its folder, so imports of
// a sibling package can resolve to its source before it is built or linked. A caller looking up
// many folders of one monorepo passes `packagesByRoot` to list its packages once.
function workspacePackagesAround(
  directory: string,
  packagesByRoot?: Map<string, Map<string, string>>,
): Map<string, string> {
  for (let current = path.resolve(directory); ; current = path.dirname(current)) {
    if (isTempRoot(current)) return new Map<string, string>();
    const patterns =
      isFile(path.join(current, 'package.json')) ||
      isFile(path.join(current, 'pnpm-workspace.yaml')) ||
      isFile(path.join(current, 'lerna.json'))
        ? workspacePatterns(current)
        : [];
    if (patterns.length) {
      const packages = packagesByRoot?.get(current) ?? packagesByName(current, patterns);
      packagesByRoot?.set(current, packages);
      return packages;
    }
    if (path.dirname(current) === current) return new Map<string, string>();
  }
}

const sourceExtensions = ['.ts', '.tsx', '.mts', '.cts'];
const builtFolder = /^(?:dist|build|lib|out)\//;

// The source file behind a workspace package entry, for a package that is not built or linked yet:
// its declared types or main entry moved from the build folder to src/, then src/index and index. A
// subpath maps into src/ or the package folder.
function workspaceSourceEntry(directory: string, subpath: string): string | undefined {
  let stems = [path.join('src', subpath), subpath];
  if (!subpath) {
    let manifest: Record<string, unknown>;
    try {
      manifest = readJson(path.join(directory, 'package.json')) ?? {};
    } catch {
      manifest = {};
    }
    const declared = [manifest.types, manifest.typings, manifest.main]
      .filter((entry): entry is string => typeof entry === 'string')
      .map((entry) => entry.replace(/^\.\//, '').replace(/(?:\.d)?\.[cm]?[jt]sx?$/, ''));
    stems = [...declared.flatMap((stem) => [stem.replace(builtFolder, 'src/'), stem]), 'src/index', 'index'];
  }
  const resolvedRoot = path.resolve(directory);
  for (const stem of stems) {
    if (stem.includes('\0')) continue;
    for (const suffix of [...sourceExtensions, ...sourceExtensions.map((extension) => '/index' + extension)]) {
      const candidate = path.resolve(resolvedRoot, stem + suffix);
      const relative = path.relative(resolvedRoot, candidate);
      if (!relative || relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) continue;
      if (isFile(candidate)) return candidate;
    }
  }
  return undefined;
}

// A selector is a package name or a path to its folder, relative to the working directory or to the
// root.
function selectWorkspaces<Workspace extends WorkspaceDirectory>(
  packages: readonly Workspace[],
  root: string,
  selectors: readonly string[],
  caller = process.cwd(),
): readonly Workspace[] {
  const withinBoundary = workspaceBoundary(root);
  const contained = packages.filter(({ directory }) => withinBoundary(directory));
  if (!selectors.length) return contained;
  const chosen = new Set<Workspace>();
  for (const selector of selectors) {
    const resolvedCandidates = [path.resolve(caller, selector), path.resolve(root, selector)];
    const candidates = new Set(resolvedCandidates.map(fileKey));
    const realCandidates = new Set(
      resolvedCandidates.filter(withinBoundary).map((entry) => fileKey(realDirectory(entry))),
    );
    const matched = contained.filter(
      ({ name, directory }) =>
        name === selector ||
        candidates.has(fileKey(directory)) ||
        realCandidates.has(fileKey(realDirectory(directory))),
    );
    if (!matched.length) matched.push(...matchUnscopedName(contained, selector));
    if (!matched.length) throw new Error(unmatchedWorkspaceMessage(selector, contained));
    for (const entry of matched) chosen.add(entry);
  }
  return packages.filter((entry) => chosen.has(entry));
}

const implementationSource = /(?<!\.d)\.[cm]?[jt]sx?$/i;

// The nearest sub-folder of the package holding a source with its own tsconfig.json or jsconfig.json, found
// on disk so a git-ignored config counts too.
// Siblings share the same nearest config. Keep the cache local to this inventory so the
// next scan immediately sees a newly added or removed config.
function nestedConfigLookup(directory: string) {
  const packageRoot = path.resolve(directory);
  const owners = new Map<string, string | undefined>();
  function owner(folder: string): string | undefined {
    if (folder === packageRoot || folder === path.dirname(folder)) return;
    if (owners.has(folder)) return owners.get(folder);
    const result = projectConfig(folder) ? folder : owner(path.dirname(folder));
    owners.set(folder, result);
    return result;
  }
  return (file: string) => owner(path.dirname(path.resolve(packageRoot, file)));
}

// Whether the package publishes code of its own, rather than only holding its workspace packages.
// Only Node's own entry fields count: `module` and `browser` are bundler hints, and `browser` can
// merely replace or disable dependencies.
function hasOwnEntry(manifest: Record<string, unknown> | undefined): boolean {
  return ['main', 'exports', 'bin'].some((field) => manifest?.[field] !== undefined);
}

function workspaceFolderExclusions(directory: string, patterns: readonly string[]): string[] {
  return packageDirectories(directory, patterns).map((folder) => relativePosix(directory, folder));
}

export type WorkspaceFileInventory = (directory: string, exclude?: readonly string[]) => readonly string[];

function workspaceFileInventory(root: string, shareRepositoryListings: boolean): WorkspaceFileInventory {
  if (!shareRepositoryListings) return listFiles;
  const gitEntries = workspaceGitEntries(root);
  return (directory, exclude) => listFiles(directory, exclude, undefined, gitEntries);
}

// The sources of a Node package without a config of its own, which are checked with the standalone
// defaults (ES2022, NodeNext). A workspace root keeps to its packages' configs unless it publishes
// code of its own, which is then checked outside the package folders. A source under a sub-folder's
// own tsconfig.json or jsconfig.json needs that config's settings, such as paths and decorators, so
// that folder is left out rather than checked with defaults that would misread it and let fixes
// through.
function configlessCoverage(directory: string, inventory: WorkspaceFileInventory = listFiles) {
  const manifestFile = path.join(directory, 'package.json');
  if (!isFile(manifestFile) || projectConfig(directory)) return undefined;
  const patterns = workspacePatterns(directory);
  if (patterns.length && !hasOwnEntry(readJson(manifestFile))) return undefined;
  const packageFolders = workspaceFolderExclusions(directory, patterns);
  const nestedConfig = nestedConfigLookup(directory);
  const sources: string[] = [];
  const skippedSources: string[] = [];
  for (const file of inventory(directory, packageFolders)) {
    if (!implementationSource.test(file)) continue;
    const destination = nestedConfig(file) ? skippedSources : sources;
    destination.push(path.resolve(directory, file));
  }
  return { sources, skippedSources };
}

function configlessSources(directory: string): string[] | undefined {
  const sources = configlessCoverage(directory)?.sources;
  return sources?.length ? sources : undefined;
}

// A skipped nested project may contain callers affected by edits to the loose files.
function requireCompleteConfiglessSources(
  directory: string,
  skipped = configlessCoverage(directory)?.skippedSources,
): void {
  if (skipped?.length) {
    throw new Error(
      `No tsconfig.json or jsconfig.json in ${directory} covers the sources under nested project configs. Run loadwise fix from the project folder, or add a tsconfig.json or jsconfig.json there. No fixes applied.`,
    );
  }
}

// A workspace root that publishes code of its own, as a workspace checked beside its packages.
function workspaceRootSources(root: string, inventory: WorkspaceFileInventory = listFiles) {
  if (!workspacePatterns(root).length) return undefined;
  const coverage = configlessCoverage(root, inventory);
  if (!coverage) return undefined;
  const name = readJson(path.join(root, 'package.json'))?.name;
  return { name: typeof name === 'string' ? name : '.', directory: root, ...coverage };
}

// Whether a monorepo root has a package the source checkers can read, with its own config or without.
function hasWorkspaceSources(root: string): boolean {
  const { packages, withoutConfig } = discoverWorkspaces(root);
  return packages.length > 0 || withoutConfig.some(({ directory }) => hasConfiglessProjects(directory));
}

// A package without a config that has loose sources, or admin/server folders with configs of their own.
function hasConfiglessProjects(directory: string): boolean {
  const coverage = configlessCoverage(directory);
  if (!coverage) return false;
  return coverage.sources.length > 0 || nestedProjectCoverage(directory, coverage.skippedSources).configs.length > 0;
}

// Why the source checkers find nothing to read in a folder without a config, which has no workspace
// sources and no configless sources: the clause after "no tsconfig.json or jsconfig.json in <folder>".
function missingSourcesDetail(directory: string): string {
  const manifestFile = path.join(directory, 'package.json');
  if (!isFile(manifestFile)) return '';
  if (workspacePatterns(directory).length) return missingWorkspaceSourcesDetail(directory);
  return listFiles(directory).some((file) => implementationSource.test(file))
    ? ', whose sources sit under sub-folders with their own tsconfig.json or jsconfig.json'
    : ', which has no JavaScript or TypeScript sources';
}

// Sources left out for a nested config exist, so they are named rather than reported as absent.
function missingWorkspaceSourcesDetail(root: string): string {
  const hasSkippedSources = (directory: string) => Boolean(configlessCoverage(directory)?.skippedSources.length);
  const nested = 'sit under sub-folders with their own tsconfig.json or jsconfig.json';
  let rootDetail = 'a workspace root without a main, exports or bin entry of its own';
  if (hasOwnEntry(readJson(path.join(root, 'package.json')))) {
    rootDetail = hasSkippedSources(root)
      ? `a workspace root whose own sources ${nested}`
      : 'a workspace root with no sources to check outside its workspace packages';
  }
  const packageDetail = discoverWorkspaces(root).withoutConfig.some(({ directory }) => hasSkippedSources(directory))
    ? `workspace package sources ${nested}`
    : 'no workspace package has sources to check';
  return `, ${rootDetail}, and ${packageDetail}`;
}

// Check which files a selected package leaves to nested workspaces, accounting for children
// selected independently by the outer workspace.
function workspacePackageCoverage(
  directory: string,
  selectedDirectories: readonly string[],
  inventory: WorkspaceFileInventory,
) {
  const coverage = configlessCoverage(directory, inventory);
  const children = packageDirectories(directory, workspacePatterns(directory));
  const selectedChildren = selectedDirectories.filter(
    (child) => child !== directory && isPathInsideOrEqual(directory, child),
  );
  const outsideSelectedChildren = (file: string) => !selectedChildren.some((child) => isPathInsideOrEqual(child, file));

  const nestedWorkspaceSkips =
    !coverage || children.length
      ? inventory(directory)
          .filter((file) => implementationSource.test(file))
          .map((file) => path.resolve(directory, file))
          .filter(
            (file) =>
              outsideSelectedChildren(file) &&
              (!coverage || children.some((child) => isPathInsideOrEqual(child, file))),
          )
      : [];
  const skippedSources = (coverage?.skippedSources ?? []).filter(outsideSelectedChildren);
  const nested = nestedProjectCoverage(directory, skippedSources);
  return {
    container: nestedWorkspaceSkips.length > 0,
    sources: (coverage?.sources ?? []).filter(outsideSelectedChildren),
    skippedSources: [...nested.skippedSources, ...nestedWorkspaceSkips],
    configs: nested.configs,
  };
}

// A package without a config of its own, split into `admin` and `server` folders that each have one, as
// Strapi plugins are, is checked through those folders' configs. Their sources are then theirs to check, as a
// package's own config decides which of its sources are checked; a source under a deeper config stays skipped.
const nestedProjectFolders = ['admin', 'server'];

function nestedProjectCoverage(directory: string, skippedSources: readonly string[]) {
  const owners = skippedSources.map(nestedConfigLookup(directory));
  const covered = nestedProjectFolders
    .map((folder) => path.resolve(directory, folder))
    .filter((folder) => owners.includes(folder));
  return {
    configs: covered.flatMap((folder) => projectConfig(folder) ?? []),
    skippedSources: skippedSources.filter((_file, index) => !covered.includes(owners[index] ?? '')),
  };
}

// Packages without a config whose sources cannot all be checked with the standalone defaults.
function uncheckedWorkspaces(root: string) {
  const { packages, withoutConfig } = discoverWorkspaces(root);
  const inventory = workspaceFileInventory(root, withoutConfig.length > 1);
  const directories = [...packages, ...withoutConfig].map(({ directory }) => directory);
  return withoutConfig.filter(
    ({ directory }) => workspacePackageCoverage(directory, directories, inventory).skippedSources.length,
  );
}

function requireCompleteWorkspaceSources(unchecked: readonly WorkspaceDirectory[]): void {
  if (unchecked.length) {
    throw new Error(
      'Workspace packages are missing a source config: ' +
        unchecked.map(({ name }) => name).join(', ') +
        '. No fixes applied.',
    );
  }
}

const missingFileCode = 6053;

// A missing non-relative tsconfig base (`"extends": "@org/tsconfig/base.json"`) is a package that
// is not installed; a missing relative base or input file stays fatal.
function missingPackageBase(diagnostic: ts.Diagnostic): string | undefined {
  if (diagnostic.code !== missingFileCode) return undefined;
  const missing = /'([^']+)'/.exec(ts.flattenDiagnosticMessageText(diagnostic.messageText, ' '))?.[1];
  return missing !== undefined && !/^(?:\.|\/|[a-z]:)/i.test(missing) ? missing : undefined;
}

export {
  declaredWorkspaceDirectories,
  coveringConfig,
  discoverResolvedWorkspaces,
  discoverWorkspaces,
  missingPackageBase,
  projectConfig,
  projectPathWithin,
  selectWorkspaces,
  configlessSources,
  configlessCoverage,
  requireCompleteConfiglessSources,
  requireCompleteWorkspaceSources,
  hasWorkspaceSources,
  missingSourcesDetail,
  uncheckedWorkspaces,
  workspacePackageCoverage,
  workspaceFileInventory,
  isWorkspaceMember,
  hasWorkspaceDeclaration,
  implementationSource,
  subdirectories,
  workspacePackagesAround,
  workspaceRootSources,
  workspaceSourceEntry,
};

export { isProjectDirectory } from './system/project-directory.js';
