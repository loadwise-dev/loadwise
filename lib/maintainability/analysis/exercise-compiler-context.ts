import path from 'node:path';
import ts from 'typescript';
import { readBoundedSource } from '../../shared/system/component-source.js';
import { fileKey } from '../../shared/system/file-key.js';
import { isPathInsideOrEqual } from '../../shared/system/path-inside.js';
import { isRecord } from '../../shared/system/is-record.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import type { DirectoryEntries } from '../../shared/fix/fix-project-membership.js';

const configPattern = /(?:^|\/)(?:tsconfig|jsconfig)(?:\.[^/]+)?\.json$/i;
const maxConfigs = 12;
const noInputs = 18003;
const compilerCommand = /(?:^|[\s;&|])tsc(?:\.cmd)?(?=\s|$)([^;&|\r\n]*)/gi;
const projectSelector = /(?:^|\s)(?:-p|--project)(?:[=\s]+(?:"([^"]*)"|'([^']*)'|([^\s]+))|$)/gi;

interface DirectoryMatcher {
  matchFiles(
    root: string,
    extensions: readonly string[] | undefined,
    excludes: readonly string[] | undefined,
    includes: readonly string[] | undefined,
    caseSensitive: boolean,
    currentDirectory: string,
    depth: number | undefined,
    getEntries: (directory: string) => DirectoryEntries,
    realpath: (file: string) => string,
  ): string[] | undefined;
}

function readInside(root: string, file: string, description: string): string | undefined {
  try {
    if (!isPathInsideOrEqual(root, path.resolve(file))) return;
    if (!isPathInsideOrEqual(root, ts.sys.realpath?.(file) ?? file)) return;
    return readBoundedSource(file, description);
  } catch {
    // Missing, linked outside the project, or non-regular evidence cannot justify contextual review.
  }
}

function directoryMatcher(compiler: typeof ts): DirectoryMatcher | undefined {
  if (!('matchFiles' in compiler) || typeof compiler.matchFiles !== 'function') return;
  const matchFiles = compiler.matchFiles;
  return {
    matchFiles(...args) {
      const files: unknown = Reflect.apply(matchFiles, undefined, args);
      if (Array.isArray(files) && files.every((file: unknown): file is string => typeof file === 'string'))
        return files;
    },
  };
}

function compilerDirectories(root: string, inventory: readonly string[]): ReadonlyMap<string, DirectoryEntries> {
  const directories = new Map<string, DirectoryEntries>([[fileKey(root), { files: [], directories: [] }]]);
  function ensure(directory: string): DirectoryEntries {
    const key = fileKey(directory);
    const existing = directories.get(key);
    if (existing) return existing;
    const entries: DirectoryEntries = { files: [], directories: [] };
    directories.set(key, entries);
    ensure(path.dirname(directory)).directories.push(path.basename(directory));
    return entries;
  }
  for (const file of inventory) {
    const absolute = path.join(root, file);
    ensure(path.dirname(absolute)).files.push(path.basename(absolute));
  }
  return directories;
}

function compilerProjectSelectors(command: string): (string | undefined)[] {
  return [...command.matchAll(compilerCommand)].flatMap(([, args]) =>
    [...args.matchAll(projectSelector)].map(
      ([, doubleQuoted, singleQuoted, bare]) => doubleQuoted ?? singleQuoted ?? bare,
    ),
  );
}

function localProjectPath(manifest: string, selector?: string): string | undefined {
  if (!selector || !/^[\w .@/\\-]+$/.test(selector) || path.win32.isAbsolute(selector)) return;
  const relative = path.posix.normalize(path.posix.join(path.posix.dirname(manifest), normalizeSlashes(selector)));
  if (relative !== '..' && !relative.startsWith('../')) return relative;
}

function scriptCompilerProjects(
  manifest: string,
  scripts: Readonly<Record<string, unknown>>,
  known: ReadonlySet<string>,
): string[] | undefined {
  const projects: string[] = [];
  for (const command of Object.values(scripts)) {
    if (typeof command !== 'string') continue;
    const selectors = compilerProjectSelectors(command);
    if (!selectors.length) continue;
    if (/(?:^|[\s;&|])(?:cd|pushd)\s/i.test(command)) return;
    for (const selector of selectors) {
      const target = localProjectPath(manifest, selector);
      if (!target) return;
      const directoryProject = path.posix.join(target, 'tsconfig.json');
      if (known.has(target)) projects.push(target);
      else if (known.has(directoryProject)) projects.push(directoryProject);
      else return;
    }
  }
  return projects;
}

function configuredCompilerProjects(root: string, inventory: readonly string[]): string[] | undefined {
  const known = new Set(inventory);
  const projects = new Set(inventory.filter((file) => configPattern.test(file)));
  for (const manifest of inventory) {
    if (path.posix.basename(manifest) !== 'package.json') continue;
    const text = readInside(root, path.join(root, manifest), 'Compiler project selectors');
    if (text === undefined) return;
    const config: unknown = ts.parseConfigFileTextToJson(manifest, text).config;
    if (!isRecord(config) || !isRecord(config.scripts)) continue;
    const targets = scriptCompilerProjects(manifest, config.scripts, known);
    if (!targets) return;
    for (const target of targets) projects.add(target);
  }
  return [...projects];
}

function compilerRoots(root: string, inventory: readonly string[]): Set<string> | undefined {
  const configs = configuredCompilerProjects(root, inventory);
  if (!configs || configs.length > maxConfigs) return;
  if (!configs.includes('tsconfig.json') && !configs.includes('jsconfig.json')) return;
  const matcher = directoryMatcher(ts);
  if (!matcher) return;
  const directories = compilerDirectories(root, inventory);
  const known = configs.map((file) => path.resolve(root, file));
  const knownPaths = new Set(known.map(fileKey));
  const files = new Set<string>();
  let complete = true;
  const host: ts.ParseConfigFileHost = {
    ...ts.sys,
    readFile: (file) => readInside(root, file, 'Exercise compiler configuration'),
    readDirectory(directory, extensions, excludes, includes, depth) {
      const staysInside = [directory, ...(includes ?? []).map((entry) => path.resolve(directory, entry))].every(
        (entry) => isPathInsideOrEqual(root, entry),
      );
      if (!staysInside) {
        complete = false;
        return [];
      }
      // Only inventoried files can be candidates. Match compiler globs without enumerating
      // physical folders that were excluded from the bounded source inventory.
      const matched = matcher.matchFiles(
        directory,
        extensions,
        excludes,
        includes,
        ts.sys.useCaseSensitiveFileNames,
        root,
        depth,
        (folder) => directories.get(fileKey(folder)) ?? { files: [], directories: [] },
        fileKey,
      );
      if (!matched) complete = false;
      return matched ?? [];
    },
    onUnRecoverableConfigFileDiagnostic() {
      complete = false;
    },
  };
  for (const config of known) {
    const parsed = ts.getParsedCommandLineOfConfigFile(config, {}, host);
    if (!complete || !parsed || parsed.errors.some((diagnostic) => diagnostic.code !== noInputs)) return;
    if (
      parsed.projectReferences?.some((reference) => !knownPaths.has(fileKey(ts.resolveProjectReferencePath(reference))))
    )
      return;
    for (const filename of parsed.fileNames) files.add(fileKey(filename));
  }
  return files;
}

export { compilerRoots, readInside };
