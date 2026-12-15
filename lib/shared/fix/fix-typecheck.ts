import path from 'node:path';
import * as ts from 'typescript';
import { isTempRoot, safeExists } from '../project-root.js';
import type { FileUpdate } from '../types/fix-run.js';

// Semantic error codes that indicate a fix broke identifier resolution, types, or async context.
// A private declaration, a renamed export or removal of the last module marker also breaks importers.
const IMPORT_RESOLUTION_CODES = new Set([2305, 2306, 2307, 2459, 2460, 2614, 2724]);
const GATED_ERROR_CODES = new Set([2304, 2322, 2339, 2345, 2554, 1308, ...IMPORT_RESOLUTION_CODES]);
// Bounds the work spent looking for importers of an edited file in a large program.
const MAX_SCANNED_FILES = 5000;
const MAX_CHECKED_IMPORTERS = 200;
const TS_FILE_PATTERN = /\.[cm]?tsx?$/i;

function findTsConfig(directory: string): { path?: string; hitGitRoot: boolean } {
  let current = path.resolve(directory);
  for (;;) {
    if (isTempRoot(current)) return { hitGitRoot: false };
    const candidate = path.join(current, 'tsconfig.json');
    if (safeExists(candidate)) return { path: candidate, hitGitRoot: false };
    // Stop at the enclosing Git repository root so an unrelated parent tsconfig never claims an independent repo.
    if (safeExists(path.join(current, '.git'))) return { hitGitRoot: true };
    const parent = path.dirname(current);
    if (parent === current) return { hitGitRoot: false };
    current = parent;
  }
}

function fileIdentity(fileName: string): string {
  const resolved = path.resolve(fileName);
  return ts.sys.useCaseSensitiveFileNames ? resolved : resolved.toLowerCase();
}

// Config lookups of one fix run, whose files on disk do not change: parsed configs by path, and the config that
// type-checks each edited file.
interface ConfigLookups {
  parsed: Map<string, ts.ParsedCommandLine | undefined>;
  owners: Map<string, string | undefined>;
}

// Keyed by the run's baseline map, so a later run (a `--watch` pass or an editor request) reads the configs afresh.
const configLookupsByRun = new WeakMap<object, ConfigLookups>();

function runConfigLookups(run: object | undefined): ConfigLookups {
  const existing = run && configLookupsByRun.get(run);
  if (existing) return existing;
  const lookups: ConfigLookups = { parsed: new Map(), owners: new Map() };
  if (run) configLookupsByRun.set(run, lookups);
  return lookups;
}

function parseConfig(tsconfigPath: string, lookups: ConfigLookups): ts.ParsedCommandLine | undefined {
  if (lookups.parsed.has(tsconfigPath)) return lookups.parsed.get(tsconfigPath);
  const configFile = ts.readConfigFile(tsconfigPath, ts.sys.readFile);
  const parsed = configFile.error
    ? undefined
    : ts.parseJsonConfigFileContent(configFile.config, ts.sys, path.dirname(tsconfigPath), undefined, tsconfigPath);
  lookups.parsed.set(tsconfigPath, parsed);
  return parsed;
}

// The config itself or a project it references, at any depth, whose files include `file`.
function listingConfig(
  tsconfigPath: string,
  file: string,
  visited: Set<string>,
  lookups: ConfigLookups,
): string | undefined {
  if (visited.has(tsconfigPath)) return undefined;
  visited.add(tsconfigPath);
  const parsed = parseConfig(tsconfigPath, lookups);
  if (!parsed) return undefined;
  if (parsed.fileNames.some((name) => fileIdentity(name) === fileIdentity(file))) return tsconfigPath;
  for (const reference of parsed.projectReferences ?? []) {
    const owner = listingConfig(ts.resolveProjectReferencePath(reference), file, visited, lookups);
    if (owner) return owner;
  }
  return undefined;
}

// A solution-style tsconfig ("files": [] with "references", as Vite and many monorepos ship) has no compiler options of
// its own: the referenced config that lists the file type-checks it. Undefined when no config lists the file, so the
// file is reported as unchecked instead of being checked with TypeScript's defaults.
function gateConfig(tsconfigPath: string, file: string, lookups: ConfigLookups): string | undefined {
  const key = tsconfigPath + '\0' + fileIdentity(file);
  if (lookups.owners.has(key)) return lookups.owners.get(key);
  const owner = findGateConfig(tsconfigPath, file, lookups);
  lookups.owners.set(key, owner);
  return owner;
}

function findGateConfig(tsconfigPath: string, file: string, lookups: ConfigLookups): string | undefined {
  const parsed = parseConfig(tsconfigPath, lookups);
  if (!parsed?.projectReferences?.length) return tsconfigPath;
  const owner = listingConfig(tsconfigPath, file, new Set(), lookups);
  if (owner) return owner;
  return parsed.fileNames.length ? tsconfigPath : undefined;
}

function diagnosticCounts(
  program: ts.Program,
  file: string,
  codes: ReadonlySet<number> = GATED_ERROR_CODES,
): Map<string, number> {
  const counts = new Map<string, number>();
  const sourceFile = program.getSourceFile(file);
  if (!sourceFile) return counts;
  for (const diagnostic of program.getSemanticDiagnostics(sourceFile)) {
    if (!codes.has(diagnostic.code)) continue;
    const text = ts.flattenDiagnosticMessageText(diagnostic.messageText, ' ');
    const key = `TS${diagnostic.code}: ${text}`;
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return counts;
}

interface CachedProjectConfig {
  parsed: ts.ParsedCommandLine;
  baseHost: ts.CompilerHost;
  rootNames: string[];
  rootKeys: Set<string>;
  getCanonicalFileName: (fileName: string) => string;
  cachedFileExists: (key: string, fileName: string) => boolean;
  cachedDirectoryExists?: (directoryName: string) => boolean;
  cachedReadFile: (key: string, fileName: string) => string | undefined;
  cachedGetSourceFile: (
    key: string,
    fileName: string,
    languageVersion: ts.ScriptTarget | ts.CreateSourceFileOptions,
    onError?: (message: string) => void,
    shouldCreateNewSourceFile?: boolean,
  ) => ts.SourceFile | undefined;
}

interface TrialBaseline {
  originals: ReadonlyMap<string, string | undefined>;
  project: CachedProjectConfig;
  program: ts.Program;
}

function loadProjectConfig(tsconfigPath: string): CachedProjectConfig | undefined {
  const readFile = (filePath: string): string | undefined => ts.sys.readFile(filePath);
  const configFile = ts.readConfigFile(tsconfigPath, readFile);
  if (configFile.error) return undefined;
  const parsed = ts.parseJsonConfigFileContent(
    configFile.config,
    ts.sys,
    path.dirname(tsconfigPath),
    undefined,
    tsconfigPath,
  );
  const baseHost = ts.createCompilerHost(parsed.options);
  const getCanonicalFileName = baseHost.getCanonicalFileName.bind(baseHost);
  const canonicalKey = (fileName: string) => getCanonicalFileName(path.resolve(fileName));

  const originalGetSourceFile = baseHost.getSourceFile.bind(baseHost);
  const originalFileExists = baseHost.fileExists.bind(baseHost);
  const originalDirectoryExists = baseHost.directoryExists?.bind(baseHost);
  const originalReadFile = baseHost.readFile.bind(baseHost);

  const fileExistsCache = new Map<string, boolean>();
  const directoryExistsCache = new Map<string, boolean>();
  const readFileCache = new Map<string, string | undefined>();
  const sourceFileCache = new Map<string, ts.SourceFile | undefined>();

  const rootNames = [...new Set(parsed.fileNames.map((name) => path.resolve(name)))];
  const rootKeys = new Set(rootNames.map((name) => getCanonicalFileName(name)));

  return {
    parsed,
    baseHost,
    rootNames,
    rootKeys,
    getCanonicalFileName,
    cachedFileExists(key: string, fileName: string) {
      const cached = fileExistsCache.get(key);
      if (cached !== undefined) return cached;
      const exists = originalFileExists(fileName);
      fileExistsCache.set(key, exists);
      return exists;
    },
    cachedDirectoryExists: originalDirectoryExists
      ? (directoryName: string) => {
          const key = canonicalKey(directoryName);
          const cached = directoryExistsCache.get(key);
          if (cached !== undefined) return cached;
          const exists = originalDirectoryExists(directoryName);
          directoryExistsCache.set(key, exists);
          return exists;
        }
      : undefined,
    cachedReadFile(key: string, fileName: string) {
      if (readFileCache.has(key)) return readFileCache.get(key);
      const content = originalReadFile(fileName);
      readFileCache.set(key, content);
      return content;
    },
    cachedGetSourceFile(key, fileName, languageVersion, onError, shouldCreateNew) {
      if (!shouldCreateNew && sourceFileCache.has(key)) return sourceFileCache.get(key);
      const loaded = originalGetSourceFile(fileName, languageVersion, onError, shouldCreateNew);
      sourceFileCache.set(key, loaded);
      return loaded;
    },
  };
}

function createVirtualProgram(
  project: CachedProjectConfig,
  overrides: ReadonlyMap<string, string | undefined>,
  oldProgram?: ts.Program,
): ts.Program | undefined {
  const canonicalKey = (fileName: string) => project.getCanonicalFileName(path.resolve(fileName));
  const normalizedOverrides = new Map<string, string | undefined>();
  const resolvedOverridePaths = new Map<string, string>();
  const virtualDirectories = new Set<string>();
  for (const [file, text] of overrides) {
    const resolved = path.resolve(file);
    const key = project.getCanonicalFileName(resolved);
    normalizedOverrides.set(key, text);
    resolvedOverridePaths.set(key, resolved);
    // Module resolution probes the parent directory before asking whether an import exists.
    if (text !== undefined) {
      for (let parent = path.dirname(key); !virtualDirectories.has(parent); parent = path.dirname(parent))
        virtualDirectories.add(parent);
    }
  }

  const host: ts.CompilerHost = {
    ...project.baseHost,
    fileExists: (fileName: string) => {
      const key = canonicalKey(fileName);
      if (normalizedOverrides.has(key)) return normalizedOverrides.get(key) !== undefined;
      return project.cachedFileExists(key, fileName);
    },
    readFile: (fileName: string) => {
      const key = canonicalKey(fileName);
      if (normalizedOverrides.has(key)) return normalizedOverrides.get(key);
      return project.cachedReadFile(key, fileName);
    },
    getSourceFile: (fileName, languageVersion, onError, shouldCreateNew) => {
      const key = canonicalKey(fileName);
      if (normalizedOverrides.has(key)) {
        const content = normalizedOverrides.get(key);
        return content === undefined ? undefined : ts.createSourceFile(fileName, content, languageVersion, true);
      }
      return project.cachedGetSourceFile(key, fileName, languageVersion, onError, shouldCreateNew);
    },
  };
  const directoryExists = project.cachedDirectoryExists;
  if (directoryExists) {
    host.directoryExists = (name) => virtualDirectories.has(canonicalKey(name)) || directoryExists(name);
  }

  const rootNames = new Set(project.rootNames);
  const rootKeys = new Set(project.rootKeys);
  for (const [key, text] of normalizedOverrides) {
    const file = resolvedOverridePaths.get(key);
    if (text !== undefined && file && TS_FILE_PATTERN.test(file) && !rootKeys.has(key)) {
      rootNames.add(file);
      rootKeys.add(key);
    }
  }
  return ts.createProgram([...rootNames], project.parsed.options, host, oldProgram);
}

function firstNewError(
  beforeProgram: ts.Program,
  afterProgram: ts.Program,
  file: string,
  codes?: ReadonlySet<number>,
): string | undefined {
  const beforeCounts = diagnosticCounts(beforeProgram, file, codes);
  const afterCounts = diagnosticCounts(afterProgram, file, codes);
  for (const [key, count] of afterCounts) {
    if (count > (beforeCounts.get(key) ?? 0)) return key;
  }
  return undefined;
}

function exportNames(program: ts.Program, file: string): Set<string> {
  const sourceFile = program.getSourceFile(file);
  if (!sourceFile) return new Set();
  const checker = program.getTypeChecker();
  const moduleSymbol = checker.getSymbolAtLocation(sourceFile);
  return new Set(moduleSymbol ? checker.getExportsOfModule(moduleSymbol).map((symbol) => symbol.getName()) : []);
}

function lostAnExport(beforeProgram: ts.Program, afterProgram: ts.Program, file: string): boolean {
  const afterNames = exportNames(afterProgram, file);
  return [...exportNames(beforeProgram, file)].some((name) => !afterNames.has(name));
}

interface ImporterIndex {
  importersByTarget: Map<string, { fileName: string; key: string }[]>;
  // The program has more source files than the scan visits.
  truncated: boolean;
}

// Built once per program, since every edited file that lost an export asks for its importers.
const importerIndexes = new WeakMap<ts.Program, ImporterIndex>();

// Reuse the program's own resolution, including its import mode and package exports.
function importerIndexOf(project: CachedProjectConfig, program: ts.Program): ImporterIndex {
  const existing = importerIndexes.get(program);
  if (existing) return existing;
  const keyOf = (fileName: string) => project.getCanonicalFileName(path.resolve(fileName));
  const index: ImporterIndex = { importersByTarget: new Map(), truncated: false };
  let scanned = 0;
  for (const sourceFile of program.getSourceFiles()) {
    if (sourceFile.isDeclarationFile || program.isSourceFileFromExternalLibrary(sourceFile)) continue;
    if (++scanned > MAX_SCANNED_FILES) {
      index.truncated = true;
      break;
    }
    const importer = { fileName: sourceFile.fileName, key: keyOf(sourceFile.fileName) };
    const targets = new Set<string>();
    for (const specifier of sourceFile.imports ?? []) {
      const mode = program.getModeForUsageLocation(sourceFile, specifier);
      const resolved = program.getResolvedModule(sourceFile, specifier.text, mode)?.resolvedModule;
      if (!resolved) continue;
      const target = program.getSourceFile(resolved.resolvedFileName);
      if (target && !program.isSourceFileFromExternalLibrary(target)) targets.add(keyOf(target.fileName));
    }
    for (const target of targets) {
      const importers = index.importersByTarget.get(target) ?? [];
      importers.push(importer);
      index.importersByTarget.set(target, importers);
    }
  }
  importerIndexes.set(program, index);
  return index;
}

// Other files of the program whose imports resolve to `editedFile`. Says in `unchecked` when the
// program was too large to find them all.
function importersOf(
  project: CachedProjectConfig,
  program: ts.Program,
  editedFile: string,
  skipped: ReadonlySet<string>,
  unchecked?: Map<string, string>,
): string[] {
  const editedKey = project.getCanonicalFileName(path.resolve(editedFile));
  const index = importerIndexOf(project, program);
  const importers = (index.importersByTarget.get(editedKey) ?? []).filter(
    ({ key }) => key !== editedKey && !skipped.has(key),
  );
  if (index.truncated || importers.length > MAX_CHECKED_IMPORTERS) {
    unchecked?.set(
      editedFile,
      `not every file importing ${editedFile} was checked, since the project is too large to scan fully`,
    );
  }
  return importers.slice(0, MAX_CHECKED_IMPORTERS).map(({ fileName }) => fileName);
}

// A removed export breaks the files that import it, not the edited file itself.
function firstNewImporterError(
  { project, program: beforeProgram }: TrialBaseline,
  afterProgram: ts.Program,
  file: string,
  editedKeys: ReadonlySet<string>,
  unchecked?: Map<string, string>,
): string | undefined {
  if (!lostAnExport(beforeProgram, afterProgram, file)) return undefined;
  // The owning program does not include downstream projects that may reference this composite project.
  if (project.parsed.options.composite) {
    unchecked?.set(file, `imports of ${file} in referencing projects were not checked`);
  }
  // The before-program outlives each trial, so its index is reused; edited files are skipped and the others import
  // the same files in both programs.
  for (const importer of importersOf(project, beforeProgram, file, editedKeys, unchecked)) {
    const diagnostic = firstNewError(beforeProgram, afterProgram, importer, IMPORT_RESOLUTION_CODES);
    if (diagnostic) return `${diagnostic}, reported in importing file ${importer}`;
  }
  return undefined;
}

function trialBaseline(
  config: string,
  originals: ReadonlyMap<string, string | undefined>,
  cache?: Map<string, TrialBaseline>,
): TrialBaseline | undefined {
  const previous = cache?.get(config);
  if (
    previous?.originals.size === originals.size &&
    [...originals].every(([file, text]) => previous.originals.has(file) && previous.originals.get(file) === text)
  )
    return previous;
  // Files on disk do not change during a fix run, so the parsed config and its file caches stay valid for other
  // preimages, and the previous program lets TypeScript reuse every unchanged source file.
  const project = previous?.project ?? loadProjectConfig(config);
  if (!project) return;
  const program = createVirtualProgram(project, originals, previous?.program);
  if (!program) return;
  const baseline = { originals, project, program };
  cache?.set(config, baseline);
  return baseline;
}

/**
 * Layer-2 semantic type-check gate for TypeScript projects. Compares gated semantic diagnostics
 * (`TS2304`, `TS2322`, `TS2339`, `TS2345`, `TS2554`, `TS1308`, and the import resolution codes
 * in IMPORT_RESOLUTION_CODES) on modified files before vs. after candidate fixes, and
 * the import resolution codes in the files that import a modified file that lost an export. Returns
 * refusal messages for any file with newly introduced errors. A file the check could not run for is
 * added to `unchecked` with the reason.
 */
export function introducedTypeErrors(
  directory: string,
  originals: ReadonlyMap<string, string | undefined>,
  updates: ReadonlyMap<string, string>,
  describeRefusal?: (file: string, diagnostic: string) => string | undefined,
  { baselinePrograms, unchecked }: TypeCheckRun = {},
): Map<string, string> {
  const refusals = new Map<string, string>();
  const tsFiles = [...updates.keys()].filter((file) => TS_FILE_PATTERN.test(file));
  if (!tsFiles.length) return refusals;

  const byTsConfig = new Map<string, string[]>();
  const lookups = runConfigLookups(baselinePrograms);
  for (const file of tsFiles) {
    const fileConfig = findTsConfig(path.dirname(file));
    const foundConfig = fileConfig.path ?? (fileConfig.hitGitRoot ? undefined : findTsConfig(directory).path);
    if (!foundConfig) {
      unchecked?.set(file, `no tsconfig.json found for ${file}`);
      continue;
    }
    const tsconfigPath = gateConfig(foundConfig, file, lookups);
    if (!tsconfigPath) {
      unchecked?.set(file, `no project referenced by ${foundConfig} includes ${file}`);
      continue;
    }
    const list = byTsConfig.get(tsconfigPath) ?? [];
    list.push(file);
    byTsConfig.set(tsconfigPath, list);
  }

  for (const [tsconfigPath, groupFiles] of byTsConfig) {
    const baseline = trialBaseline(tsconfigPath, originals, baselinePrograms);
    const afterProgram = baseline && createVirtualProgram(baseline.project, updates, baseline.program);
    if (!baseline || !afterProgram) {
      for (const file of groupFiles) unchecked?.set(file, `could not create a TypeScript program from ${tsconfigPath}`);
      continue;
    }
    const { project, program: beforeProgram } = baseline;
    const updatedKeys = new Set([...updates.keys()].map((file) => project.getCanonicalFileName(path.resolve(file))));
    for (const file of groupFiles) {
      const diagnostic =
        firstNewError(beforeProgram, afterProgram, file) ??
        (updates.get(file) === originals.get(file)
          ? undefined
          : firstNewImporterError(baseline, afterProgram, file, updatedKeys, unchecked));
      if (diagnostic) {
        refusals.set(
          file,
          describeRefusal?.(file, diagnostic) ??
            `${file}: the fix would introduce a type error (${diagnostic}), so the file was not changed`,
        );
      }
    }
  }
  return refusals;
}

interface TypeCheckRun {
  // Scoped to one fix run, whose files on disk do not change: the latest baseline program of each tsconfig.
  baselinePrograms?: Map<string, TrialBaseline>;
  // Collects, by edited file, why the type check could not fully run for it.
  unchecked?: Map<string, string>;
}

// What the run already knows about files beyond the batch being checked.
export interface StagedHistory extends TypeCheckRun {
  virtualFiles: ReadonlyMap<string, string>;
  // Unchanged files to check even when nothing in the batch edits them.
  watchedFiles: ReadonlyMap<string, string>;
}

export function checkStagedTypes(
  directory: string,
  { updates, refusals }: { updates: readonly FileUpdate[]; refusals: Map<string, string> },
  { virtualFiles, watchedFiles, baselinePrograms, unchecked }: StagedHistory,
  ownFiles?: ReadonlySet<string>,
): string | undefined {
  // Compare with what earlier passes accepted, so an error they removed cannot return unnoticed.
  const originals = new Map<string, string | undefined>(virtualFiles);
  const candidates = new Map(virtualFiles);
  const currentFiles = new Set<string>();
  for (const [file, text] of watchedFiles) {
    if (!candidates.has(file)) candidates.set(file, text);
    if (!originals.has(file)) originals.set(file, text);
  }
  for (const { file, before, after } of updates) {
    if (!originals.has(file)) originals.set(file, before);
    candidates.set(file, after);
    currentFiles.add(file);
  }
  const errors = introducedTypeErrors(
    directory,
    originals,
    candidates,
    (file, diagnostic) =>
      (ownFiles ?? currentFiles).has(file) || watchedFiles.has(file)
        ? undefined
        : `${file}: these fixes would introduce a type error in an earlier staged edit (${diagnostic})`,
    { baselinePrograms, unchecked },
  );
  let earlierError: string | undefined;
  let sharedError: string | undefined;
  for (const [file, reason] of errors) {
    if (currentFiles.has(file)) refusals.set(file, reason);
    if (!currentFiles.has(file)) earlierError ??= reason;
    // An earlier pass also edited this file, so refusing every finding that touches it could blame the wrong one.
    else if (virtualFiles.has(file)) sharedError ??= reason;
  }
  return earlierError ?? sharedError;
}
