// Finds the tsconfig.json / jsconfig.json programs beside the scanned one, so a caller search can see callers that
// another config compiles. Probes stay inside the Git top level when there is one.
import fs from 'node:fs';
import path from 'node:path';
import * as bundledTs from 'typescript';
import { isTestSource } from '../../performance/analysis/review-context.js';
import { callerNames } from './caller-name-inventory.js';
import { fileKey } from '../system/file-key.js';
import type { Node, SourceFile } from 'typescript';
import type { ProgramAdapter } from '../types.js';

const siblingConfigsCache = new WeakMap<ProgramAdapter, SiblingConfigEntry[]>();
// Within one scan, the programs of a repository (batches of a large config, or the many configs of a
// monorepo) would each glob every sibling config and parse its files again. The scan keeps each
// config's file list per repository root and each parsed file once; it is scoped so edits are seen.
interface SiblingConfigListing {
  configPath: string;
  configKey: string;
  options: bundledTs.CompilerOptions;
  fileNames: string[];
  candidates: string[];
}

interface SiblingScanInventory {
  listingsByRoot: Map<string, SiblingConfigListing[]>;
  recordsByFile: Map<string, SiblingFileRecord | null>;
}

let scanInventory: SiblingScanInventory | undefined;

function withSiblingConfigInventory<Result>(scan: () => Result): Result {
  const previous = scanInventory;
  scanInventory = { listingsByRoot: new Map(), recordsByFile: new Map() };
  try {
    return scan();
  } finally {
    scanInventory = previous;
  }
}
const siblingProgramsCache = new WeakMap<ProgramAdapter, Map<string, bundledTs.Program>>();

const CONFIG_SKIP_DIRS = new Set([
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

interface SiblingFileRecord {
  fileName: string;
  text: string;
  names: ReadonlySet<string>;
}

interface SiblingConfigEntry {
  configPath: string;
  options: bundledTs.CompilerOptions;
  fileNames: string[];
  files: SiblingFileRecord[];
}

// The rename search asks once per candidate function, so each program's list is filtered once.
const projectSourcesCache = new WeakMap<ProgramAdapter, readonly SourceFile[]>();

function projectSources(program: ProgramAdapter): readonly SourceFile[] {
  const cached = projectSourcesCache.get(program);
  if (cached) return cached;
  const sources = (program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? []).filter(
    (source) =>
      !source.isDeclarationFile && !/[\\/]node_modules[\\/]/i.test(source.fileName) && !isTestSource(source.fileName),
  );
  projectSourcesCache.set(program, sources);
  return sources;
}

function hasWorkspaceMarker(dir: string): boolean {
  if (fs.existsSync(path.join(dir, 'pnpm-workspace.yaml')) || fs.existsSync(path.join(dir, 'lerna.json'))) return true;
  const pkgPath = path.join(dir, 'package.json');
  if (!fs.existsSync(pkgPath)) return false;
  try {
    const pkg: unknown = JSON.parse(fs.readFileSync(pkgPath, 'utf8'));
    return Boolean(pkg && typeof pkg === 'object' && 'workspaces' in pkg && pkg.workspaces);
  } catch {
    return false;
  }
}

function findGitRoot(startDir: string): string | undefined {
  for (let current = path.resolve(startDir); ; current = path.dirname(current)) {
    if (fs.existsSync(path.join(current, '.git'))) return current;
    if (path.dirname(current) === current) return undefined;
  }
}

// Probes stop at the Git top level: the scan cache keys only the repository, and a source or config read above
// it keeps the report from being stored.
function findRepoRoot(startDir: string): string {
  const gitRoot = findGitRoot(startDir);
  if (gitRoot) return gitRoot;
  let current = path.resolve(startDir);
  let fallback = current;
  while (true) {
    if (hasWorkspaceMarker(current)) fallback = current;
    const parent = path.dirname(current);
    if (parent === current) return fallback;
    current = parent;
  }
}

function findConfigDir(program: ProgramAdapter, anchor?: Node): string | undefined {
  const configPath = program.getCompilerOptions().configFilePath;
  if (typeof configPath === 'string' && configPath) return path.dirname(path.resolve(configPath));
  const startFile = anchor?.getSourceFile().fileName ?? projectSources(program)[0]?.fileName;
  if (!startFile || !fs.existsSync(startFile)) return undefined;
  let current = path.dirname(path.resolve(startFile));
  const gitRoot = findGitRoot(current);
  while (true) {
    if (fs.existsSync(path.join(current, 'tsconfig.json')) || fs.existsSync(path.join(current, 'jsconfig.json'))) {
      return current;
    }
    const parent = path.dirname(current);
    if (parent === current || current === gitRoot) return undefined;
    current = parent;
  }
}

function scanConfigDir(dir: string, ownConfigKey: string | undefined, stack: string[], configs: string[]): void {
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
      if (!CONFIG_SKIP_DIRS.has(entry.name)) stack.push(fullPath);
      continue;
    }
    if (!entry.isFile() || (entry.name !== 'tsconfig.json' && entry.name !== 'jsconfig.json')) continue;
    if (fileKey(fullPath) !== ownConfigKey) configs.push(fullPath);
  }
}

function discoverSiblingConfigPaths(root: string, ownConfigKey: string | undefined): string[] {
  const configs: string[] = [];
  const stack = [root];
  while (stack.length > 0) {
    const dir = stack.pop();
    if (dir) scanConfigDir(dir, ownConfigKey, stack, configs);
  }
  return configs;
}

// Every config under the repository with its non-test, non-declaration sources, in discovery order.
function siblingConfigListings(repoRoot: string): SiblingConfigListing[] {
  // Distinct filesystem paths can fold to the same fileKey on Windows.
  const rootKey = path.resolve(repoRoot);
  const known = scanInventory?.listingsByRoot.get(rootKey);
  if (known) return known;
  const listings: SiblingConfigListing[] = [];
  for (const configPath of discoverSiblingConfigPaths(repoRoot, undefined)) {
    const read = bundledTs.readConfigFile(configPath, bundledTs.sys.readFile);
    if (read.error || !read.config) continue;
    const parsed = bundledTs.parseJsonConfigFileContent(
      read.config,
      bundledTs.sys,
      path.dirname(configPath),
      undefined,
      // The file name applies jsconfig.json defaults, such as including JavaScript without allowJs.
      configPath,
    );
    const candidates = parsed.fileNames.filter(
      (fileName) =>
        !/\.d\.[cm]?ts$/i.test(fileName) && !/[\\/]node_modules[\\/]/i.test(fileName) && !isTestSource(fileName),
    );
    listings.push({
      configPath,
      configKey: fileKey(configPath),
      options: parsed.options,
      fileNames: parsed.fileNames,
      candidates,
    });
  }
  scanInventory?.listingsByRoot.set(rootKey, listings);
  return listings;
}

function siblingFileRecord(fileName: string): SiblingFileRecord | null {
  const key = path.resolve(fileName);
  const known = scanInventory?.recordsByFile.get(key);
  if (known !== undefined) return known;
  let record: SiblingFileRecord | null = null;
  try {
    const text = fs.readFileSync(fileName, 'utf8');
    record = { fileName, text, names: callerNames({ fileName, text }) };
  } catch {
    // Ignore unreadable files in sibling configs.
  }
  scanInventory?.recordsByFile.set(key, record);
  return record;
}

function siblingConfigs(program: ProgramAdapter, anchor?: Node): SiblingConfigEntry[] {
  const cached = siblingConfigsCache.get(program);
  if (cached) return cached;
  const configDir = findConfigDir(program, anchor);
  if (!configDir) {
    siblingConfigsCache.set(program, []);
    return [];
  }
  const rawOwn = program.getCompilerOptions().configFilePath;
  const ownKey = typeof rawOwn === 'string' && rawOwn ? fileKey(rawOwn) : undefined;
  // A file belongs to this program, or else to the first sibling config that lists it.
  const seenFileKeys = new Set(projectSources(program).map((source) => fileKey(source.fileName)));
  const entries: SiblingConfigEntry[] = [];
  for (const listing of siblingConfigListings(findRepoRoot(configDir))) {
    if (listing.configKey === ownKey) continue;
    const files: SiblingFileRecord[] = [];
    for (const fileName of listing.candidates) {
      const key = fileKey(fileName);
      if (seenFileKeys.has(key)) continue;
      seenFileKeys.add(key);
      const record = siblingFileRecord(fileName);
      if (record) files.push(record);
    }
    if (files.length > 0) {
      entries.push({ configPath: listing.configPath, options: listing.options, fileNames: listing.fileNames, files });
    }
  }
  siblingConfigsCache.set(program, entries);
  return entries;
}

function siblingProgramFor(program: ProgramAdapter, entry: SiblingConfigEntry): bundledTs.Program {
  let byConfig = siblingProgramsCache.get(program);
  if (!byConfig) {
    byConfig = new Map();
    siblingProgramsCache.set(program, byConfig);
  }
  const key = fileKey(entry.configPath);
  let sibling = byConfig.get(key);
  if (!sibling) {
    sibling = bundledTs.createProgram(entry.fileNames, entry.options);
    byConfig.set(key, sibling);
  }
  return sibling;
}

export { projectSources, siblingConfigs, siblingProgramFor, withSiblingConfigInventory };
export type { SiblingConfigEntry };
