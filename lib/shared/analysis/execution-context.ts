import fs from 'node:fs';
import path from 'node:path';
import { ModuleKind, ModuleResolutionKind, type SourceFile } from 'typescript';
import { ts } from './compiler.js';
import { isTempRoot, safeExists } from '../project-root.js';
import { declaredWorkspaceDirectories as workspaceDirectories } from '../workspaces.js';
import type { ProgramAdapter } from '../types.js';
import { normalizeSlashes } from '../system/posix-path.js';
import { parseJsonFile } from '../system/read-json.js';

type ExecutionRuntime = 'node-server' | 'browser' | 'cli-tooling' | 'test-fixture' | 'unknown';

interface ExecutionContext {
  runtime: ExecutionRuntime;
  reasons: string[];
}

type TestPathKind = 'test-file' | 'test-directory' | 'fixture' | 'helper' | 'e2e';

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

export function hasTestCaseFileName(file: string): boolean {
  return TEST_FILE_PATTERN.test(file) || E2E_FILE_PATTERN.test(file);
}

/** Classifies a path relative to its project, so ancestor directories do not influence the result. */
export function testPathKind(file: string): TestPathKind | undefined {
  const normalized = normalizeSlashes(file);
  const baseName = path.posix.basename(normalized);
  if (TEST_FIXTURE_PATTERN.test(normalized)) return 'fixture';
  if (TEST_HELPER_DIRECTORY_PATTERN.test(normalized) || TEST_HELPER_FILE_PATTERN.test(baseName)) return 'helper';
  if (E2E_FILE_PATTERN.test(baseName) || E2E_DIRECTORY_PATTERN.test(normalized)) return 'e2e';
  if (TEST_FILE_PATTERN.test(baseName)) return 'test-file';
  if (TEST_DIRECTORY_PATTERN.test(normalized)) return 'test-directory';
}

export function testPathKindInProject(
  file: string,
  relativeToScan?: (file: string) => string,
): TestPathKind | undefined {
  if (!path.isAbsolute(file)) return testPathKind(file);
  if (relativeToScan && !findPackageRoot(path.dirname(file))) return testPathKind(relativeToScan(file));
  return workspaceScopeForFile(file).testKind;
}

const CLI_TOOLING_PATH_PATTERN =
  /(?:^|\/)(?:tools?|scripts?|codemods?|release-notes[^/]*|bundler|startup)\/|(?:^|\/)(?:src|cli)\/commands?\//i;
const CREATE_PACKAGE_PATTERN = /^(?:packages\/(?:@[^/]+\/)?)?create-[\w-]+\//i;

const BROWSER_PATH_PATTERN =
  /(?:^|\/)(?:client-only|frontend|components|hooks|composables|views|apps\/(?:admin|dashboard)[^/]*)\//i;
const SERVER_ROUTE_PATTERN = /(?:^|\/)(?:app\/.*\/route|pages\/api\/.*)\.[cm]?[jt]s$/i;
const VENDORED_MINIFIED_PATTERN = /(?:(?:^|\/)vendor\/)|(?:[.-]min\.[cm]?js$)/i;

const UI_FRAMEWORK_IMPORTS = new Set([
  'react',
  'react-dom',
  'preact',
  'vue',
  'svelte',
  'solid-js',
  '@angular/core',
  'next/navigation',
  'next/router',
  'client-only',
]);

const SERVER_IMPORTS = new Set([
  'express',
  'fastify',
  'koa',
  'hono',
  'pg',
  'prisma',
  '@prisma/client',
  'typeorm',
  'drizzle-orm',
  'mongoose',
  'ioredis',
  'redis',
  'bullmq',
]);

const SERVER_PACKAGE_DEPS =
  /^(?:express|fastify|koa|hono|@nestjs\/|next|pg|prisma|@prisma\/|typeorm|drizzle-orm|mongoose|sequelize|@mikro-orm\/|@trpc\/server)$/;
const UI_PACKAGE_DEPS = /^(?:react|react-dom|vue|svelte|preact|solid-js|@angular\/core)$/;

const PROJECT_MARKERS = ['package.json', 'tsconfig.json', 'jsconfig.json', '.git'];
const WORKSPACE_BOUNDARY_MARKERS = ['package.json', 'pnpm-workspace.yaml', 'lerna.json', '.git'];

interface PrivateNodeEntry {
  file: string;
  dependencies: Readonly<Record<string, string>>;
}

interface PackageProfile {
  privateEntry?: PrivateNodeEntry;
  toolingEntries: Set<string>;
  bins: Set<string>;
  hasBin: boolean;
  hasNext: boolean;
  hasServerDeps: boolean;
  hasUiDeps: boolean;
}

interface CachedPackageProfile {
  stamp: string;
  profile: PackageProfile;
}

interface CachedExecutionContext {
  result: ExecutionContext;
  root: string | undefined;
  profile: PackageProfile | undefined;
  scopedPath: string;
}

interface WorkspaceFileScope {
  scopedPath: string;
  testKind: TestPathKind | undefined;
}

const noProgram = {};
const programContexts = new WeakMap<object, WeakMap<SourceFile, CachedExecutionContext>>();
const packageProfileCache = new Map<string, CachedPackageProfile>();
// Long-lived processes (watch, LSP) reuse unchanged SourceFiles, so cached results are revalidated
// against the manifest. Each root is stat'd once per synchronous task, which covers a whole scan.
const verifiedProfileRoots = new Set<string>();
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

function manifestStamp(manifestPath: string): string {
  try {
    const stat = fs.statSync(manifestPath, { throwIfNoEntry: false });
    return stat ? `${stat.mtimeMs}:${stat.size}` : '';
  } catch {
    return '';
  }
}

function markProfileVerified(root: string): void {
  if (verifiedProfileRoots.size === 0) queueMicrotask(() => verifiedProfileRoots.clear());
  verifiedProfileRoots.add(root);
}

const operatorScript = /^(?:(?:pre|post)?(?:build|pack|package)|backup|copy|generate|seed)(?:[-_:]|$)/i;
const nodeScriptCommand =
  /^\s*(?:node|tsx|ts-node)(?:\s+(?:-r|--require)\s+(?:"[^"]+"|'[^']+'|[\w@./-]+))*\s+("[^"]+"|'[^']+'|[\w@./-]+)\s*$/;

function collectOtherScriptFiles(command: string, root: string, files: Set<string>): void {
  // Other commands can add flags, environment assignments or shell wrappers around the same entry.
  for (const token of command.matchAll(/(?:^|[\s"'=])([^\s"';&|]+)/g)) {
    const entry = token[1].replace(/^[\w-]+=/, '');
    if (/^.+\.[cm]?[jt]sx?$/i.test(entry)) files.add(path.resolve(root, entry));
  }
}

function packageToolingEntries(root: string, scripts?: Record<string, string>): Set<string> {
  const entries = new Set<string>();
  const otherScriptFiles = new Set<string>();
  for (const [name, command] of Object.entries(scripts ?? {})) {
    if (typeof command !== 'string') continue;
    if (!operatorScript.test(name)) {
      collectOtherScriptFiles(command, root, otherScriptFiles);
      continue;
    }
    const script = nodeScriptCommand.exec(command)?.[1]?.replaceAll(/^['"]|['"]$/g, '');
    if (!script || !/\.[cm]?[jt]sx?$/i.test(script)) continue;
    const absolute = path.resolve(root, script);
    const relative = path.relative(root, absolute);
    if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) continue;
    entries.add(absolute);
  }
  for (const file of entries) if (otherScriptFiles.has(file)) entries.delete(file);
  return entries;
}

function isPackageToolingEntry(file: string): boolean {
  const absolute = path.resolve(file);
  const root = findPackageRoot(path.dirname(absolute));
  return root !== undefined && packageProfileForRoot(root).toolingEntries.has(absolute);
}

function packageProfileForRoot(root: string): PackageProfile {
  const cached = packageProfileCache.get(root);
  if (cached && verifiedProfileRoots.has(root)) return cached.profile;
  const manifestPath = path.join(root, 'package.json');
  const stamp = manifestStamp(manifestPath);
  markProfileVerified(root);
  if (cached?.stamp === stamp) return cached.profile;
  const bins = new Set<string>();
  let toolingEntries = new Set<string>();
  let hasNext = false;
  let hasServerDeps = false;
  let hasUiDeps = false;
  let privateEntry: PrivateNodeEntry | undefined;
  try {
    if (stamp) {
      const parsed: {
        private?: boolean;
        main?: string;
        bin?: string | Record<string, string>;
        scripts?: Record<string, string>;
        dependencies?: Record<string, string>;
        devDependencies?: Record<string, string>;
        optionalDependencies?: Record<string, string>;
        peerDependencies?: Record<string, string>;
      } = parseJsonFile(manifestPath);
      if (parsed.private === true && typeof parsed.main === 'string' && /\.[cm]?js$/i.test(parsed.main)) {
        const entry = path.resolve(root, parsed.main);
        const relative = path.relative(root, entry);
        if (relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative))
          privateEntry = {
            file: entry,
            dependencies: { ...parsed.peerDependencies, ...parsed.dependencies, ...parsed.optionalDependencies },
          };
      }
      const raw = typeof parsed.bin === 'string' ? [parsed.bin] : parsed.bin ? Object.values(parsed.bin) : [];
      for (const entry of raw) {
        if (typeof entry === 'string') bins.add(path.resolve(root, entry));
      }
      toolingEntries = packageToolingEntries(root, parsed.scripts);
      const depNames = [...Object.keys(parsed.dependencies ?? {}), ...Object.keys(parsed.peerDependencies ?? {})];
      hasNext = depNames.includes('next') || Object.hasOwn(parsed.devDependencies ?? {}, 'next');
      hasServerDeps = depNames.some((dep) => SERVER_PACKAGE_DEPS.test(dep));
      hasUiDeps = depNames.some((dep) => UI_PACKAGE_DEPS.test(dep));
    }
  } catch {
    // Ignore unreadable or malformed package.json files.
  }
  const profile: PackageProfile = {
    bins,
    toolingEntries,
    hasBin: bins.size > 0,
    hasNext,
    hasServerDeps,
    hasUiDeps,
    privateEntry,
  };
  packageProfileCache.set(root, { stamp, profile });
  return profile;
}

export function privateNodeEntry(file: string): PrivateNodeEntry | undefined {
  const root = findPackageRoot(path.dirname(path.resolve(file)));
  return root === undefined ? undefined : packageProfileForRoot(root).privateEntry;
}

function packageUsesNext(file: string): boolean {
  const root = findPackageRoot(path.dirname(path.resolve(file)));
  return root !== undefined && packageProfileForRoot(root).hasNext;
}

function isPackageBinEntry(fileName: string, profile: PackageProfile | undefined): boolean {
  if (!profile || !profile.hasBin) return false;
  const resolved = path.resolve(fileName);
  if (profile.bins.has(resolved)) return true;
  // Compiled .js bin entries correspond to .ts sources in the same location.
  const asJs = resolved.replace(/\.ts$/i, '.js');
  return asJs !== resolved && profile.bins.has(asJs);
}

function importSpecifiers(sourceFile: SourceFile): string[] {
  const specifiers: string[] = [];
  for (const statement of sourceFile.statements) {
    if (
      ts.isImportDeclaration(statement) &&
      !statement.importClause?.isTypeOnly &&
      ts.isStringLiteral(statement.moduleSpecifier)
    ) {
      specifiers.push(statement.moduleSpecifier.text);
    }
  }
  return specifiers;
}

function hasUseClientDirective(sourceFile: SourceFile): boolean {
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isStringLiteral(statement.expression)) return false;
    if (statement.expression.text === 'use client') return true;
  }
  return false;
}

// Both engines receive the compiler options parsed by bundled TypeScript.
const nodeModuleKinds = new Set([
  ModuleKind.CommonJS,
  ModuleKind.Node16,
  ModuleKind.Node18,
  ModuleKind.Node20,
  ModuleKind.NodeNext,
]);
const nodeResolutions = new Set([
  ModuleResolutionKind.Node10,
  ModuleResolutionKind.Node16,
  ModuleResolutionKind.NodeNext,
]);

function hasDomOnlyTsconfig(
  program: Pick<ProgramAdapter, 'getCompilerOptions'> | undefined,
  profile: PackageProfile | undefined,
): boolean {
  if (!program || profile?.hasServerDeps) return false;
  const options = program.getCompilerOptions();
  const libs = Array.isArray(options.lib) ? options.lib.map((entry) => String(entry).toLowerCase()) : [];
  const hasDomLib = libs.some((entry) => entry === 'dom' || entry.startsWith('dom.') || entry.includes('lib.dom'));
  if (!hasDomLib) return false;
  // Node module/resolution targets run on Node even when `dom` is included for global fetch/URL.
  if (options.module !== undefined && nodeModuleKinds.has(options.module)) return false;
  if (options.moduleResolution !== undefined && nodeResolutions.has(options.moduleResolution)) return false;
  // Omitted `types` lets TypeScript auto-include @types/node; only an explicit types list excluding
  // `node` (and not merely a test-runner global like vitest/globals) indicates a DOM-only project.
  if (!Array.isArray(options.types) || options.types.length === 0) return false;
  const types = options.types.map((entry) => String(entry).toLowerCase());
  return !types.includes('node') && !types.some((entry) => entry.includes('vitest') || entry.includes('jest'));
}

const generatedName = /(?:^|\/)(?:__generated__|generated)\/|(?:^|\.)(?:generated|gen)\.[cm]?[jt]sx?$|\.min\.js$/i;

export function isGeneratedPath(fileName: string): boolean {
  return generatedName.test(normalizeSlashes(fileName));
}

function isVendoredMinified(fileName: string): boolean {
  const normalized = normalizeSlashes(fileName);
  return VENDORED_MINIFIED_PATTERN.test(normalized);
}

function classifyTestOrCli(
  sourceFile: SourceFile,
  relative: string,
  { scopedPath, testKind }: WorkspaceFileScope,
  profile: PackageProfile | undefined,
): ExecutionContext | undefined {
  if (testKind) {
    return { runtime: 'test-fixture', reasons: ['test-fixture path or filename'] };
  }
  const reasons: string[] = [];
  if (sourceFile.text.startsWith('#!') && /\bnode\b/.test(sourceFile.text.split(/\r?\n/, 1)[0])) {
    reasons.push('node shebang');
  }
  if (isPackageBinEntry(sourceFile.fileName, profile)) reasons.push('package.json bin entry');
  if (profile?.hasBin && !profile.hasServerDeps) reasons.push('CLI-only package manifest');
  if (
    CLI_TOOLING_PATH_PATTERN.test(relative) ||
    CLI_TOOLING_PATH_PATTERN.test(scopedPath) ||
    CREATE_PACKAGE_PATTERN.test(scopedPath)
  ) {
    reasons.push('cli/tooling path');
  }
  return reasons.length > 0 ? { runtime: 'cli-tooling', reasons } : undefined;
}

function classifyBrowserOrServer(
  sourceFile: SourceFile,
  relative: string,
  scoped: string,
  profile: PackageProfile | undefined,
  program: Pick<ProgramAdapter, 'getCompilerOptions'> | undefined,
): ExecutionContext {
  const normalized = normalizeSlashes(sourceFile.fileName);
  const imports = importSpecifiers(sourceFile);
  if (SERVER_ROUTE_PATTERN.test(relative) || SERVER_ROUTE_PATTERN.test(scoped)) {
    return { runtime: 'node-server', reasons: ['server route handler file'] };
  }
  const reasons: string[] = [];
  if (/\.[jt]sx$/i.test(normalized)) reasons.push('.tsx/.jsx extension');
  if (hasUseClientDirective(sourceFile)) reasons.push("'use client' directive");
  if (imports.some((spec) => UI_FRAMEWORK_IMPORTS.has(spec))) reasons.push('UI framework import');
  if (BROWSER_PATH_PATTERN.test(relative) || BROWSER_PATH_PATTERN.test(scoped)) reasons.push('browser path');
  if (profile?.hasUiDeps && !profile.hasServerDeps && !profile.hasBin) reasons.push('browser-only package manifest');
  if (reasons.length > 0) return { runtime: 'browser', reasons };
  if (imports.some((spec) => spec.startsWith('node:') || SERVER_IMPORTS.has(spec) || spec.startsWith('@nestjs/'))) {
    return { runtime: 'node-server', reasons: ['node/server import'] };
  }
  if (hasDomOnlyTsconfig(program, profile)) return { runtime: 'browser', reasons: ['DOM-only tsconfig lib'] };
  return { runtime: 'unknown', reasons: [] };
}

/**
 * Classifies a TypeScript/JavaScript source file into its primary execution runtime so rules across
 * all pillars can demote or skip findings that do not apply to that environment.
 */
export function classifyExecutionContext(
  sourceFile: SourceFile,
  program?: Pick<ProgramAdapter, 'getCompilerOptions'>,
): ExecutionContext {
  const pkgRoot = findPackageRoot(path.dirname(path.resolve(sourceFile.fileName)));
  const profile = pkgRoot ? packageProfileForRoot(pkgRoot) : undefined;
  const scope = workspaceScopeForFile(sourceFile.fileName);
  const key = program ?? noProgram;
  let cache = programContexts.get(key);
  if (!cache) {
    cache = new WeakMap();
    programContexts.set(key, cache);
  }
  const existing = cache.get(sourceFile);
  if (existing?.scopedPath === scope.scopedPath && existing.root === pkgRoot && existing.profile === profile) {
    return existing.result;
  }
  const relative = relativePathInProject(sourceFile.fileName);
  const result =
    classifyTestOrCli(sourceFile, relative, scope, profile) ??
    classifyBrowserOrServer(sourceFile, relative, scope.scopedPath, profile, program);
  cache.set(sourceFile, { result, root: pkgRoot, profile, scopedPath: scope.scopedPath });
  return result;
}

export { hasUseClientDirective, isPackageToolingEntry, isVendoredMinified, packageUsesNext, workspaceScopedPath };
