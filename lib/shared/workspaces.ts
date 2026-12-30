// Finds the packages of a monorepo and the TypeScript config each one analyses with. Supports npm/yarn
// `workspaces` (array or { packages }), pnpm-workspace.yaml and lerna.json, with the globs of lib/shared/system/glob.ts.
import fs from 'node:fs';
import path from 'node:path';
import { readJson, readText } from './workspace-manifest.js';
import { patternList, pnpmPatterns } from './workspace-patterns.js';
import { globExpression } from './system/glob.js';
import { errorCode } from './system/error-code.js';
import { noteUnreadable } from './reporting/coverage-notes.js';
import { isRecord } from './system/is-record.js';
import { isPathInsideOrEqual } from './system/path-inside.js';
import { realDirectory } from './project-root.js';
import { fileKey } from './system/file-key.js';
import { listFiles, readChildDirectory } from './system/project-files.js';
import { workspaceGitEntries } from './system/git-inventory.js';
import { unmatchedWorkspaceMessage, workspaceLookup, workspaceNameLookup } from './workspace-selector-names.js';
import { scopedWorkspaceDirectories, workspaceBoundary, workspaceBoundaryError } from './workspace-selection.js';
import { normalizeSlashes, relativePosix } from './system/posix-path.js';

export interface WorkspaceDirectory {
  name: string;
  directory: string;
}

export interface WorkspacePackage extends WorkspaceDirectory {
  config: string;
}

export const projectConfigs = ['tsconfig.json', 'jsconfig.json'];
type WorkspacePath = (filename: string) => string | undefined;
const declaredPath: WorkspacePath = (filename) => filename;

function statIfPresent(filename: string | undefined): fs.Stats | undefined {
  return filename === undefined ? undefined : fs.statSync(filename, { throwIfNoEntry: false });
}

export function isFile(filename: string | undefined): boolean {
  return statIfPresent(filename)?.isFile() === true;
}

function projectConfig(directory: string, resolvePath = declaredPath): string | undefined {
  return projectConfigs.map((name) => path.join(directory, name)).find((candidate) => isFile(resolvePath(candidate)));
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
  // Glob expansion uses disk spelling, while literal segments keep the manifest's casing.
  const included = new Map<string, string>();
  for (const pattern of patterns) {
    const exclude = pattern.startsWith('!');
    const glob = exclude ? pattern.slice(1) : pattern;
    for (const directory of expandPattern(root, glob, target, resolvePath)) {
      const key = fileKey(directory);
      if (exclude) included.delete(key);
      else if (!included.has(key)) included.set(key, directory);
    }
  }
  included.delete(fileKey(root));
  return [...included.values()]
    .filter((directory) => workspaceGlobStat(path.join(directory, 'package.json'), resolvePath)?.isFile())
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

function declaredWorkspaceDirectories(
  root: string,
  resolvePath = containedWorkspacePath(workspaceBoundary(root)),
): string[] {
  return packageDirectories(root, workspacePatterns(root, resolvePath), undefined, resolvePath);
}

// The editor extension loads this from the packaged server by path (editor/project-cli.js).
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
  const multiple = selectors.length > 1;
  const byName = workspaceNameLookup(contained, multiple);
  // Even one selector can resolve against two distinct base directories.
  const multiplePaths = multiple || caller !== root;
  const byDeclared = workspaceLookup(contained, ({ directory }) => fileKey(directory), multiplePaths);
  const byCanonical = workspaceLookup(contained, ({ directory }) => fileKey(realDirectory(directory)), multiplePaths);
  const chosen = new Set<Workspace>();
  for (const selector of selectors) {
    const resolvedCandidates = [...new Set([path.resolve(caller, selector), path.resolve(root, selector)])];
    const candidates = new Set(resolvedCandidates.map(fileKey));
    const realCandidates = new Set(
      resolvedCandidates.filter(withinBoundary).map((entry) => fileKey(realDirectory(entry))),
    );
    const paths = [...candidates].flatMap(byDeclared).concat([...realCandidates].flatMap(byCanonical));
    const names = byName(selector, paths.length > 0);
    if (!paths.length && !names.length) throw new Error(unmatchedWorkspaceMessage(selector, contained));
    for (const entry of paths) chosen.add(entry);
    for (const entry of names) chosen.add(entry);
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
function configlessCoverage(
  directory: string,
  inventory: WorkspaceFileInventory = listFiles,
  resolved?: { children: readonly string[]; nestedConfig: (file: string) => string | undefined },
) {
  const manifestFile = path.join(directory, 'package.json');
  if (!isFile(manifestFile) || projectConfig(directory)) return undefined;
  const patterns = workspacePatterns(directory);
  if (patterns.length && !hasOwnEntry(readJson(manifestFile))) return undefined;
  const children = resolved?.children ?? packageDirectories(directory, patterns);
  const packageFolders = children.map((folder) => relativePosix(directory, folder));
  const nestedConfig = resolved?.nestedConfig ?? nestedConfigLookup(directory);
  const sources: string[] = [];
  const skippedSources: string[] = [];
  for (const file of inventory(directory, packageFolders)) {
    if (!implementationSource.test(file)) continue;
    const destination = nestedConfig(file) ? skippedSources : sources;
    destination.push(path.resolve(directory, file));
  }
  return { sources, skippedSources };
}

// Check which files a selected package leaves to nested workspaces, accounting for children
// selected independently by the outer workspace.
function workspacePackageCoverage(
  directory: string,
  selectedDirectories: readonly string[],
  inventory: WorkspaceFileInventory,
) {
  const children = packageDirectories(directory, workspacePatterns(directory));
  const nestedConfig = nestedConfigLookup(directory);
  const coverage = configlessCoverage(directory, inventory, { children, nestedConfig });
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
  const nested = nestedProjectCoverage(directory, skippedSources, nestedConfig);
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

function nestedProjectCoverage(
  directory: string,
  skippedSources: readonly string[],
  nestedConfig: (file: string) => string | undefined = nestedConfigLookup(directory),
) {
  const owners = skippedSources.map(nestedConfig);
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

export {
  declaredWorkspaceDirectories,
  discoverResolvedWorkspaces,
  discoverWorkspaces,
  isWorkspaceMember,
  projectConfig,
  projectPathWithin,
  selectWorkspaces,
  configlessCoverage,
  uncheckedWorkspaces,
  workspacePackageCoverage,
  workspaceFileInventory,
  implementationSource,
  subdirectories,
};

export { isProjectDirectory } from './system/project-directory.js';
