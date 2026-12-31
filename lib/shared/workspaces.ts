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
import { fileKey } from './system/file-key.js';
import { readChildDirectory } from './system/project-files.js';
import { scopedWorkspaceDirectories, workspaceBoundary, workspaceBoundaryError } from './workspace-selection.js';
import { normalizeSlashes } from './system/posix-path.js';

export interface WorkspaceDirectory {
  name: string;
  directory: string;
}

interface WorkspacePackage extends WorkspaceDirectory {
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

export { discoverWorkspaces, isWorkspaceMember };

export { isProjectDirectory } from './system/project-directory.js';
