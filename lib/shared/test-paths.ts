// Which project and workspace a file belongs to, and whether its path names test code.
import path from 'node:path';
import { isTempRoot, safeExists } from './project-root.js';
import { declaredWorkspaceDirectories as workspaceDirectories } from './workspaces.js';
import { normalizeSlashes } from './system/posix-path.js';

export type TestPathKind = 'test-file' | 'test-directory' | 'fixture' | 'helper' | 'e2e';

const TEST_FILE_PATTERN = /[.-](?:i?(?:spec|test)|int-spec|test-d)\.[cm]?[jt]sx?$/i;
const TEST_DIRECTORY_PATTERN = /(?:^|\/)(?:tests?|specs?|__tests__|integration-tests?|test-d|type-tests|dtslint)\//i;
const TEST_FIXTURE_PATTERN = /(?:^|\/)(?:fixtures?|__fixtures__|__mocks__|__stories__|stories)\//i;
const TEST_HELPER_DIRECTORY_PATTERN = /(?:^|\/)(?:(?:[\w-]+-)?(?:test-utils|evals?)|sandbox|evaluations?)\//i;
const NESTED_FIXTURE_DIRECTORY = /(?:^|\/)(?:fixtures?|__fixtures__|__tests__|__mocks__)\//i;
const QUALITY_WORKSPACE_ROLE = /(?:^|\/)(quality\/(?:testing|environments)(?:\/.*)?)$/i;
const TEST_HELPER_FILE_PATTERN =
  /(?:^(?:vitest\.[^/]+\.setup|jest\.setup|playwright(?:-ct)?\.(?:config|setup))|(?:^|[._-])test[-_.]?(?:helpers?|utils?|setup|fixtures?))\.[cm]?[jt]sx?$/i;
const E2E_FILE_PATTERN = /[.-](?:ie2e|e2e(?:-ee|-spec|-test)?|cy)\.[cm]?[jt]sx?$/i;
const E2E_DIRECTORY_PATTERN = /(?:^|\/)(?:e2e|cypress|playwright)\//i;

function hasTestCaseFileName(file: string): boolean {
  return TEST_FILE_PATTERN.test(file) || E2E_FILE_PATTERN.test(file);
}

/** Classifies a path relative to its project, so ancestor directories do not influence the result. */
function testPathKind(file: string): TestPathKind | undefined {
  const normalized = normalizeSlashes(file);
  const baseName = path.posix.basename(normalized);
  if (TEST_FIXTURE_PATTERN.test(normalized)) return 'fixture';
  if (TEST_HELPER_DIRECTORY_PATTERN.test(normalized) || TEST_HELPER_FILE_PATTERN.test(baseName)) return 'helper';
  if (E2E_FILE_PATTERN.test(baseName) || E2E_DIRECTORY_PATTERN.test(normalized)) return 'e2e';
  if (TEST_FILE_PATTERN.test(baseName)) return 'test-file';
  if (TEST_DIRECTORY_PATTERN.test(normalized)) return 'test-directory';
}

function testPathKindInProject(file: string, relativeToScan?: (file: string) => string): TestPathKind | undefined {
  if (!path.isAbsolute(file)) return testPathKind(file);
  if (relativeToScan && !findPackageRoot(path.dirname(file))) return testPathKind(relativeToScan(file));
  return workspaceScopeForFile(file).testKind;
}

const PROJECT_MARKERS = ['package.json', 'tsconfig.json', 'jsconfig.json', '.git'];
const WORKSPACE_BOUNDARY_MARKERS = ['package.json', 'pnpm-workspace.yaml', 'lerna.json', '.git'];

export interface WorkspaceFileScope {
  scopedPath: string;
  testKind: TestPathKind | undefined;
}

const packageRootCache = new Map<string, string | undefined>();
const workspaceProjectRoots = new Map<string, string>();
const workspacePackagePrefixes = new Map<string, string>();
const declaredWorkspaceDirectories = new Map<string, ReadonlySet<string>>();
const workspaceFileScopes = new Map<string, WorkspaceFileScope>();
const relativeProjectPathCache = new Map<string, string>();

function ancestorWithMarker(directory: string, markers: readonly string[]): string | undefined {
  let current = path.dirname(directory);
  while (current !== directory && !isTempRoot(current)) {
    if (markers.some((marker) => safeExists(path.join(current, marker)))) return current;
    const parent = path.dirname(current);
    if (parent === current) break;
    current = parent;
  }
}

function relativePathInProject(fileName: string): string {
  const cached = relativeProjectPathCache.get(fileName);
  if (cached !== undefined) return cached;
  const resolved = path.resolve(fileName);
  const root = findPackageRoot(path.dirname(resolved));
  const rel = normalizeSlashes(root ? path.relative(root, resolved) : path.basename(resolved));
  relativeProjectPathCache.set(fileName, rel);
  return rel;
}

// A config without a manifest is its own project unless its location supplies test ownership.
function workspaceProjectRoot(projectRoot: string): string {
  const cached = workspaceProjectRoots.get(projectRoot);
  if (cached !== undefined) return cached;
  let root = projectRoot;
  while (!safeExists(path.join(root, 'package.json')) && !safeExists(path.join(root, '.git'))) {
    const parent = path.dirname(root);
    const outer = parent === root ? undefined : findPackageRoot(parent);
    if (!outer) {
      root = projectRoot;
      break;
    }
    root = outer;
  }
  if (root !== projectRoot) {
    const configPath = normalizeSlashes(path.relative(root, projectRoot)) + '/';
    const suppliesTestOwnership = [NESTED_FIXTURE_DIRECTORY, TEST_DIRECTORY_PATTERN, E2E_DIRECTORY_PATTERN].some(
      (pattern) => pattern.test(configPath),
    );
    if (!suppliesTestOwnership && !declaredHelperWorkspaceRole(root)) root = projectRoot;
  }
  workspaceProjectRoots.set(projectRoot, root);
  return root;
}

function isDeclaredWorkspace(boundary: string, directory: string): boolean {
  let directories = declaredWorkspaceDirectories.get(boundary);
  if (!directories) {
    try {
      directories = new Set(workspaceDirectories(boundary));
    } catch {
      // Contextual classification requires a readable declaration.
      directories = new Set();
    }
    declaredWorkspaceDirectories.set(boundary, directories);
  }
  return directories.has(directory);
}

function declaredHelperWorkspaceRole(directory: string): string | undefined {
  const packageName = path.basename(directory);
  const helperName = TEST_HELPER_DIRECTORY_PATTERN.test(packageName + '/') ? packageName : undefined;
  if (
    (!helperName && !QUALITY_WORKSPACE_ROLE.test(normalizeSlashes(directory))) ||
    safeExists(path.join(directory, '.git'))
  )
    return;
  let boundary = ancestorWithMarker(directory, WORKSPACE_BOUNDARY_MARKERS);
  while (boundary) {
    const role = QUALITY_WORKSPACE_ROLE.exec(normalizeSlashes(path.relative(boundary, directory)))?.[1] ?? helperName;
    if (role && isDeclaredWorkspace(boundary, directory)) return role;
    if (safeExists(path.join(boundary, '.git'))) return;
    boundary = ancestorWithMarker(boundary, WORKSPACE_BOUNDARY_MARKERS);
  }
}

// A package basename keeps roles such as test-utils and release-notes-generator visible. Quality
// helpers can sit deeper in the workspace, so keep their declared role without using an ambient path.
function workspacePackagePrefix(root: string): string {
  const cached = workspacePackagePrefixes.get(root);
  if (cached !== undefined) return cached;
  const role =
    declaredHelperWorkspaceRole(root) ?? (ancestorWithMarker(root, ['package.json']) ? path.basename(root) : '');
  const prefix = role ? `${role}/` : '';
  workspacePackagePrefixes.set(root, prefix);
  return prefix;
}

function workspaceScopeForFile(fileName: string): WorkspaceFileScope {
  const cached = workspaceFileScopes.get(fileName);
  if (cached !== undefined) return cached;
  if (workspaceFileScopes.size === 0) {
    // Rules share membership within a synchronous analysis batch. A later batch can see a changed declaration.
    queueMicrotask(() => {
      declaredWorkspaceDirectories.clear();
      workspacePackagePrefixes.clear();
      workspaceFileScopes.clear();
    });
  }
  const resolved = path.resolve(fileName);
  const projectRoot = findPackageRoot(path.dirname(resolved));
  const root = projectRoot && workspaceProjectRoot(projectRoot);
  const prefix = root ? workspacePackagePrefix(root) : '';
  const scopedPath = prefix + normalizeSlashes(root ? path.relative(root, resolved) : path.basename(resolved));
  const pathKind = testPathKind(scopedPath);
  const testKind = pathKind !== 'fixture' && QUALITY_WORKSPACE_ROLE.test(prefix) ? 'helper' : pathKind;
  const scope = { scopedPath, testKind };
  workspaceFileScopes.set(fileName, scope);
  return scope;
}

function workspaceScopedPath(fileName: string, relativeToScan?: (file: string) => string): string {
  if (relativeToScan && !findPackageRoot(path.dirname(path.resolve(fileName)))) return relativeToScan(fileName);
  return workspaceScopeForFile(fileName).scopedPath;
}

function findPackageRoot(directory: string): string | undefined {
  if (packageRootCache.has(directory)) return packageRootCache.get(directory);
  let root: string | undefined;
  if (PROJECT_MARKERS.some((marker) => safeExists(path.join(directory, marker)))) {
    root = directory;
  } else if (!isTempRoot(directory)) {
    const parent = path.dirname(directory);
    if (parent !== directory) root = findPackageRoot(parent);
  }
  // Package boundaries can move between scans even when TypeScript reuses the SourceFile.
  if (packageRootCache.size === 0) {
    queueMicrotask(() => {
      packageRootCache.clear();
      workspaceProjectRoots.clear();
      relativeProjectPathCache.clear();
    });
  }
  packageRootCache.set(directory, root);
  return root;
}

export {
  ancestorWithMarker,
  findPackageRoot,
  hasTestCaseFileName,
  relativePathInProject,
  testPathKind,
  testPathKindInProject,
  workspaceScopedPath,
  workspaceScopeForFile,
};
