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

function projectSources(program: ProgramAdapter): readonly SourceFile[] {
  const sources = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  return sources.filter(
    (source) =>
      !source.isDeclarationFile && !/[\\/]node_modules[\\/]/i.test(source.fileName) && !isTestSource(source.fileName),
  );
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
  const repoRoot = findRepoRoot(configDir);
  const inProgramKeys = new Set(projectSources(program).map((source) => fileKey(source.fileName)));
  const seenFileKeys = new Set<string>(inProgramKeys);
  const entries: SiblingConfigEntry[] = [];

  for (const configPath of discoverSiblingConfigPaths(repoRoot, ownKey)) {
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
    const files: SiblingFileRecord[] = [];
    for (const fileName of parsed.fileNames) {
      if (/\.d\.[cm]?ts$/i.test(fileName) || /[\\/]node_modules[\\/]/i.test(fileName) || isTestSource(fileName)) {
        continue;
      }
      const key = fileKey(fileName);
      if (seenFileKeys.has(key)) continue;
      seenFileKeys.add(key);
      try {
        const text = fs.readFileSync(fileName, 'utf8');
        const source = bundledTs.createSourceFile(fileName, text, bundledTs.ScriptTarget.Latest, false);
        files.push({ fileName, text, names: callerNames(source) });
      } catch {
        // Ignore unreadable files in sibling configs.
      }
    }
    if (files.length > 0) entries.push({ configPath, options: parsed.options, fileNames: parsed.fileNames, files });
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

export { projectSources, siblingConfigs, siblingProgramFor };
export type { SiblingConfigEntry };
