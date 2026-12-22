import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import type { SourceFile } from 'typescript';
import type { SpecifierResolver } from '../types/module-resolver.js';
import { isPackageToolingEntry } from '../../shared/analysis/execution-context.js';
import { testPathKindInProject } from '../../shared/test-paths.js';
import { fileKey } from '../../shared/system/file-key.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

const SOURCE_EXTENSIONS = ['.ts', '.tsx', '.mts', '.cts', '.js', '.jsx', '.mjs', '.cjs'];
const RESOLUTION_SUFFIXES = ['', ...SOURCE_EXTENSIONS, ...SOURCE_EXTENSIONS.map((ext) => `/index${ext}`)];
const TYPESCRIPT_SOURCES_BY_RUNTIME_EXTENSION: Readonly<Record<string, readonly string[]>> = {
  '.js': ['.ts', '.tsx'],
  '.jsx': ['.tsx'],
  '.mjs': ['.mts'],
  '.cjs': ['.cts'],
};
const SKIPPED_DIRS = new Set([
  'node_modules',
  '.git',
  'dist',
  'build',
  'coverage',
  '.next',
  '.nuxt',
  '.turbo',
  'out',
  'tmp',
]);
const CLI_PATH_PATTERN =
  /(?:^|\/)(?:seeds?|seeders?|migrations?|scripts?|bin|cli|commands?|tools?|bench|benchmarks?)\//i;
const MAX_REACHABILITY_HOPS = 5;

interface PackageImportGraph {
  importersByTarget: Map<string, string[]>;
  cliEntrypoints: Set<string>;
}

// A resolver belongs to one scan. Reuse graphs for the duration of that scan only.
const packageGraphCaches = new WeakMap<SpecifierResolver, Map<string, PackageImportGraph>>();

// `relativeFile` is the path the scan reports, so removing its segments leaves the scan root.
function scanRootOf(fileName: string, relativeFile: string): string {
  let root = path.resolve(fileName);
  for (const segment of normalizeSlashes(relativeFile).split('/')) if (segment) root = path.dirname(root);
  return root;
}

// The climb stops at the scan root: a package.json above the project, such as a stray one in the
// home folder, would otherwise make the graph below read every file under it.
function findPackageRoot(fileName: string, scanRoot: string): string {
  let current = path.dirname(path.resolve(fileName));
  while (current !== scanRoot && current.startsWith(scanRoot)) {
    if (fs.existsSync(path.join(current, 'package.json'))) return current;
    current = path.dirname(current);
  }
  return scanRoot;
}

function isSourceFile(fileName: string): boolean {
  if (/\.d\.[cm]?ts$/i.test(fileName)) return false;
  return SOURCE_EXTENSIONS.some((ext) => fileName.endsWith(ext));
}

function scanPackageDir(dir: string, root: string, stack: string[], files: string[]): void {
  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true });
  } catch {
    return;
  }
  for (const entry of entries) {
    if (entry.isSymbolicLink()) continue;
    const fullPath = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (!SKIPPED_DIRS.has(entry.name)) stack.push(fullPath);
      continue;
    }
    if (!entry.isFile() || !isSourceFile(entry.name)) continue;
    const relative = normalizeSlashes(path.relative(root, fullPath));
    if (!testPathKindInProject(fullPath, () => relative)) files.push(fullPath);
  }
}

function collectPackageSources(root: string): string[] {
  const files: string[] = [];
  const stack = [root];
  while (stack.length > 0) {
    const dir = stack.pop();
    if (dir) scanPackageDir(dir, root, stack, files);
  }
  return files;
}

function resolveRelativeImport(
  fromFile: string,
  specifier: string,
  knownFiles: ReadonlySet<string>,
): string | undefined {
  if (!specifier.startsWith('.')) return undefined;
  const base = path.resolve(path.dirname(fromFile), specifier);
  for (const suffix of RESOLUTION_SUFFIXES) {
    const candidate = fileKey(base + suffix);
    if (knownFiles.has(candidate)) return candidate;
  }
  // ESM TypeScript imports name the emitted file, such as `./helper.js` for `helper.ts`.
  const runtimeExtension = path.extname(base);
  const withoutExtension = base.slice(0, base.length - runtimeExtension.length);
  for (const sourceExtension of TYPESCRIPT_SOURCES_BY_RUNTIME_EXTENSION[runtimeExtension] ?? []) {
    const candidate = fileKey(withoutExtension + sourceExtension);
    if (knownFiles.has(candidate)) return candidate;
  }
  return undefined;
}

function loadAliasCompilerOptions(root: string): ts.CompilerOptions | undefined {
  const configPath = path.join(root, 'tsconfig.json');
  if (!fs.existsSync(configPath)) return undefined;
  const { config, error } = ts.readConfigFile(configPath, ts.sys.readFile);
  if (error) return undefined;
  const { options } = ts.parseJsonConfigFileContent(config, ts.sys, root);
  return options.paths || options.baseUrl ? options : undefined;
}

// Path aliases such as `@server/...` hide real callers; missing one would misclassify a server helper as CLI-only.
function resolveAliasImport(
  fromFile: string,
  specifier: string,
  knownFiles: ReadonlySet<string>,
  aliasOptions: ts.CompilerOptions | undefined,
): string | undefined {
  if (!aliasOptions || specifier.startsWith('.')) return undefined;
  const resolved = ts.resolveModuleName(specifier, fromFile, aliasOptions, ts.sys).resolvedModule;
  if (!resolved || resolved.isExternalLibraryImport) return undefined;
  const candidate = fileKey(resolved.resolvedFileName);
  return knownFiles.has(candidate) ? candidate : undefined;
}

function isCliEntrypointSource(filePath: string, relativePath: string, text: string): boolean {
  if (CLI_PATH_PATTERN.test(relativePath)) return true;
  if (text.startsWith('#!') || /\bprocess\.argv\b/.test(text)) return true;
  return isPackageToolingEntry(filePath);
}

function addImporterEdge(importersByTarget: Map<string, string[]>, targetKey: string, importerKey: string): void {
  const importers = importersByTarget.get(targetKey);
  if (!importers) {
    importersByTarget.set(targetKey, [importerKey]);
    return;
  }
  if (!importers.includes(importerKey)) importers.push(importerKey);
}

function buildPackageImportGraph(root: string): PackageImportGraph {
  const files = collectPackageSources(root);
  const knownFiles = new Set(files.map(fileKey));
  const importersByTarget = new Map<string, string[]>();
  const cliEntrypoints = new Set<string>();
  const aliasOptions = loadAliasCompilerOptions(root);

  for (const filePath of files) {
    let text: string;
    try {
      text = fs.readFileSync(filePath, 'utf8');
    } catch {
      continue;
    }
    const key = fileKey(filePath);
    const relative = normalizeSlashes(path.relative(root, filePath));
    if (isCliEntrypointSource(filePath, relative, text)) cliEntrypoints.add(key);

    const { importedFiles } = ts.preProcessFile(text, true, true);
    for (const { fileName: specifier } of importedFiles) {
      const targetKey =
        resolveRelativeImport(filePath, specifier, knownFiles) ??
        resolveAliasImport(filePath, specifier, knownFiles, aliasOptions);
      if (targetKey && targetKey !== key) addImporterEdge(importersByTarget, targetKey, key);
    }
  }

  return { importersByTarget, cliEntrypoints };
}

function getPackageImportGraph(root: string, scanResolver?: SpecifierResolver): PackageImportGraph {
  if (!scanResolver) return buildPackageImportGraph(root);
  let packageGraphCache = packageGraphCaches.get(scanResolver);
  if (!packageGraphCache) packageGraphCaches.set(scanResolver, (packageGraphCache = new Map()));
  const key = fileKey(root);
  let graph = packageGraphCache.get(key);
  if (!graph) {
    graph = buildPackageImportGraph(root);
    packageGraphCache.set(key, graph);
  }
  return graph;
}

/**
 * Returns true when `sourceFile` has at least one importer in its package (never above the scan root
 * that `relativeFile` is relative to) and every importer chain
 * reaches a CLI or script entrypoint within a small hop bound.
 */
function isCliOnlyReachableHelper(
  sourceFile: SourceFile,
  relativeFile: string,
  scanResolver?: SpecifierResolver,
): boolean {
  const root = findPackageRoot(sourceFile.fileName, scanRootOf(sourceFile.fileName, relativeFile));
  const { importersByTarget, cliEntrypoints } = getPackageImportGraph(root, scanResolver);
  const startKey = fileKey(sourceFile.fileName);
  const directImporters = importersByTarget.get(startKey);
  if (!directImporters || directImporters.length === 0) return false;

  const visited = new Set<string>([startKey]);
  const queue: Array<{ key: string; hops: number }> = directImporters.map((key) => ({ key, hops: 1 }));
  while (queue.length > 0) {
    const next = queue.shift();
    if (!next) continue;
    const { key, hops } = next;
    if (visited.has(key)) continue;
    visited.add(key);
    // An entrypoint-looking file that other code imports, such as a CQRS `commands/` handler, may run in a server.
    if (cliEntrypoints.has(key) && !importersByTarget.has(key)) continue;
    if (hops >= MAX_REACHABILITY_HOPS) return false;
    // An importer whose callers are all already visited sits on a cycle that proves nothing about CLI reachability.
    const unvisitedParents = (importersByTarget.get(key) ?? []).filter((parentKey) => !visited.has(parentKey));
    if (unvisitedParents.length === 0) return false;
    for (const parentKey of unvisitedParents) queue.push({ key: parentKey, hops: hops + 1 });
  }
  return true;
}

export { isCliOnlyReachableHelper };
