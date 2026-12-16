import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import {
  compareFindings,
  isInScope,
  isSourceInput,
  sourceFileInputError,
  scopedProjectRoots,
  mergeFinding,
  scanEntries,
  resolveConfig,
} from '../analysis/source-inputs.js';
import type { ScanEntry, WorkspaceSourceOwnership } from '../analysis/source-inputs.js';
import { fileKey } from '../../shared/system/file-key.js';
import { CliUsageError } from '../../shared/system/sentry.js';
import { withoutEmitOptions } from '../cli/emit-options.js';
import { withSyntax } from '../../shared/analysis/compiler.js';
import { optionsWithFallbackJsx } from '../analysis/missing-packages.js';
import { batchRoots, packageDirectoryFinder, planConfigBatches } from '../program-batches.js';
import type { AnalyzerSkips } from '../types/program-scan.js';
import { requireNative, executable, nativeStartupError } from './native-runtime.js';
import { withWorkspaceSources } from './native-workspaces.js';
import { recordSkippedFile } from '../../shared/reporting/coverage-notes.js';
import { noteFlowSkips, recordUnparsedFile } from '../../shared/reporting/flow-skips.js';
import { existingRootFiles } from '../../shared/config-root-files.js';
import { nativeSyntaxFailureMessage, remainingSyntaxFailures } from '../../shared/analysis/valid-javascript.js';
import { withCallNameInventory } from '../../shared/analysis/caller-name-inventory.js';
import {
  ComponentScripts,
  componentExtensions,
  componentOfScript,
  isComponentFile,
  recordSkippedComponent,
  toComponentFinding,
  usesComponentFramework,
} from '../../shared/analysis/component-scripts.js';
import { withSourceScanInventories } from '../scan-inventories.js';
import { terminalSafe } from '../../shared/system/terminal-safe.js';
import { noteSourcesRead } from '../../shared/analysis/scan-cache-sources.js';
import type { CompilerOptions, SourceFile } from 'typescript';
import type { BatchedConfig, Finding, RulePolicy, ScanResult, SkippedFile } from '../../shared/types.js';
import type { NativeApi, NativeBinding, NativeDiagnostic, NativeProgram } from '../types/native-typescript.js';
import type { SourceAnalyzer } from '../types/source-analyzer.js';
import type { ProgramAdapter } from '../../shared/types.js';
import { sourceSweepFiles, unscannedJavaScript, type LeftOutScope } from '../analysis/unscanned-javascript.js';
import nativeSyntax from './native-syntax.js';
import * as nativeChecker from './native-checker.js';
import * as performanceAnalyze from '../analyze.js';
import { sourcePillarOf } from '../../shared/rule-registry.js';
import { countsWithStandalone, standaloneFindings, sweptFolders } from '../../reliability/standalone-sources.js';
import * as schemaTooling from '../analysis/schema-tooling.js';
import { emailPrograms } from '../analysis/email-programs.js';
import { normalizeSlashes, relativeToWorkingDirectory } from '../../shared/system/posix-path.js';

// What a caller passes: one config or several, or explicit files; `onlyFiles` keeps just the
// changed ones.
const noInputsCode = 18003;
const emptyFilesListCode = 18002;

interface NativeAnalysisOptions {
  project?: string | string[];
  ownership?: WorkspaceSourceOwnership;
  files?: string[];
  /** Sources of workspace packages without a config, checked with the standalone defaults beside the configs. */
  standaloneFiles?: readonly string[];
  standaloneScope?: readonly string[];
  standaloneExcluded?: readonly string[];
  policy?: RulePolicy;
  fallback?: boolean;
  allowNoSourceFiles?: boolean;
  onlyFiles?: (filename: string) => boolean;
  analyzers?: SourceAnalyzer[];
  analyzerSkips?: AnalyzerSkips;
}

// With fallback, an unavailable compiler or a rejected config asks the caller to run the JS engine
// instead.
interface NativeFallback {
  fallback: true;
  reason?: string;
}

type NativeOutcome = (ScanResult & { fallback?: undefined }) | NativeFallback;

// The native config parser takes no extra extensions, so the bundled one lists the config's Vue and Svelte
// components; an unreadable config already failed the native parse.
function componentFilesOf(config: string): string[] {
  const parsed = bundled.getParsedCommandLineOfConfigFile(
    config,
    {},
    { ...bundled.sys, onUnRecoverableConfigFileDiagnostic() {} },
    undefined,
    undefined,
    componentExtensions,
  );
  return parsed?.fileNames.filter(isComponentFile) ?? [];
}

// One config's roots, its options, and which of the roots to report on.
type ScanProject = [
  roots: string[],
  options: CompilerOptions,
  analyzes: (filename: string) => boolean,
  config?: string,
];

function openCompiler(): { api: NativeApi; binding: NativeBinding } {
  const tsserverPath = executable();
  const binding = requireNative('typescript/sync');
  return { api: new binding.API({ tsserverPath }), binding };
}

// Raised only in fallback mode, while the process can still switch to the JS compiler.
class IncompatibleProject extends Error {}

// TypeScript's "Cannot find type definition file for '{0}'." diagnostic.
const missingTypeLibraryCode = 2688;
// TypeScript's "File '{0}' not found." diagnostic.
const missingFileCode = 6053;

// The package a missing `extends` names; relative and absolute paths are the project's own
// mistakes.
function missingPackageBase(diagnostic: NativeDiagnostic): string | undefined {
  if (diagnostic.code !== missingFileCode) return undefined;
  const missing = /'([^']+)'/.exec(diagnostic.text)?.[1];
  return missing !== undefined && !/^(?:\.|\/|[a-z]:)/i.test(missing) ? missing : undefined;
}

const isExistingFile = (filename: string) => fs.statSync(filename, { throwIfNoEntry: false })?.isFile() === true;

// TypeScript 7 removed `baseUrl`, so its mapping moves into `paths`, as in the TypeScript 7
// migration. The parser has already resolved `baseUrl` against the config that declared it, even
// through `extends`, and earlier compilers resolve every `paths` target against it; absolute
// targets keep that meaning wherever `paths` was declared. Bare imports that match no pattern still
// looked in `baseUrl`, which a catch-all pattern keeps, since the longest matching pattern wins.
// The config on disk is left untouched.
function withoutBaseUrl(options: CompilerOptions): CompilerOptions {
  if (options.baseUrl === undefined) return options;
  const { baseUrl, ...rest } = options;
  const fromBaseUrl = (target: string) => normalizeSlashes(path.resolve(String(baseUrl), target));
  const paths: Record<string, string[]> = { '*': [fromBaseUrl('*')] };
  for (const [pattern, targets] of Object.entries(options.paths ?? {})) paths[pattern] = targets.map(fromBaseUrl);
  return { ...rest, paths };
}

// TypeScript 7 rejects these options only to force their removal; dropping a value that is off, or
// that only shaped emit, leaves the types the rules read unchanged. `esModuleInterop` and
// `allowSyntheticDefaultImports` off only turn default imports of CommonJS modules from errors into
// the module type, which TypeScript 7 always does.
const removedWhenOff: (keyof CompilerOptions)[] = ['esModuleInterop', 'allowSyntheticDefaultImports', 'alwaysStrict'];
const removedWhenSet: (keyof CompilerOptions)[] = ['downlevelIteration', 'outFile'];
// Rejected as unknown options. `keyofStringsOnly` is absent because it changes the type of `keyof`.
const unknownOptionsWithoutEffect = new Set([
  'importsNotUsedAsValues',
  'preserveValueImports',
  'suppressImplicitAnyIndexErrors',
  'suppressExcessPropertyErrors',
  'noStrictGenericChecks',
  'noImplicitUseStrict',
  'charset',
  'out',
]);
const unknownOptionCode = 5023;
// TypeScript's ES5 target, which the TypeScript 7 enum no longer lists.
const es5Target = 1;
const es2015Target = 2;

function isIgnorableUnknownOption(diagnostic: NativeDiagnostic): boolean {
  if (diagnostic.code !== unknownOptionCode) return false;
  const option = /'([^']+)'/.exec(diagnostic.text)?.[1];
  return option !== undefined && unknownOptionsWithoutEffect.has(option);
}

// `node10` ignores package `exports`, as do the other choices TypeScript 7 offers except `bundler`,
// which keeps node10's extensionless and directory-index imports and accepts `module` commonjs,
// preserve and es2015+, so a commonjs project keeps its `module`. `nodenext` would also demand
// `module: nodenext` and import extensions.
// AMD, UMD and System are swapped for ESNext only beside an explicit node10, whose resolution they do not change;
// without it they implied `classic`, which stays rejected. ES5 only moves to ES2015 when `lib` is
// explicit, because the target otherwise picks the default libraries that the rules' types come
// from.
function withoutRemovedOptions(
  options: CompilerOptions,
  { ModuleKind, ModuleResolutionKind }: Pick<NativeBinding, 'ModuleKind' | 'ModuleResolutionKind'>,
): CompilerOptions {
  const result = { ...options };
  for (const name of removedWhenOff) if (result[name] === false) delete result[name];
  for (const name of removedWhenSet) delete result[name];
  if (result.moduleResolution === ModuleResolutionKind.Node10) {
    result.moduleResolution = ModuleResolutionKind.Bundler;
    const needsModernModule =
      result.module !== undefined && [ModuleKind.AMD, ModuleKind.UMD, ModuleKind.System].includes(result.module);
    if (needsModernModule) result.module = ModuleKind.ESNext;
  }
  if (result.target === es5Target && result.lib !== undefined) result.target = es2015Target;
  return result;
}

// With fallback, an unavailable compiler or a rejected config returns { fallback: true, reason }
// with the caller's syntax restored, so the JS engine can run in this process.
// `project` is one config or an array of them. `onlyFiles` limits reportable roots while retaining configured declarations;
// imports still resolve through the config. `analyzers` defaults to the performance rules; each
// one's
// `analyzeFile` must load its rules lazily, after the native syntax is selected.
function analyzeNative(options: NativeAnalysisOptions): NativeOutcome {
  return withSourceScanInventories(() =>
    withCallNameInventory(() => withSyntax(nativeSyntax, () => scanNative(options))),
  );
}

function scanNative(options: NativeAnalysisOptions): NativeOutcome {
  let compiler: ReturnType<typeof openCompiler>;
  try {
    compiler = openCompiler();
  } catch (error) {
    if (options.fallback) return { fallback: true };
    throw nativeStartupError(error);
  }
  try {
    return scanWithCompiler(compiler, options);
  } finally {
    compiler.api.close();
  }
}

function scanWithCompiler(
  compiler: ReturnType<typeof openCompiler>,
  {
    project,
    ownership,
    files = [],
    standaloneFiles = [],
    standaloneScope,
    standaloneExcluded,
    policy,
    fallback = false,
    allowNoSourceFiles = false,
    onlyFiles,
    analyzers,
    analyzerSkips,
  }: NativeAnalysisOptions,
): NativeOutcome {
  const { api, binding } = compiler;
  const { adaptProgram } = nativeChecker;
  const { enableSchemaTooling, recordProgramFiles } = schemaTooling;
  const selectedAnalyzers: SourceAnalyzer[] = analyzers ?? [
    { pillar: 'performance', analyzeFile: performanceAnalyze.analyzeFile },
  ];
  const visitedConfigs = new Set<string>();
  const programsForFile = new Map<string, Map<string, number>>();
  const emails = emailPrograms();
  let usesReferences = false;
  const multipleProjects = [project].flat().length > 1;
  const notedRootFiles = new Set<string>();
  // Folders scanned with a config that leaves JavaScript out.
  const scopesWithoutJs = new Map<string, LeftOutScope>();
  // Folders whose files no program may have analyzed, listed once the programs are done.
  const standaloneRoots = new Set(
    analyzers?.some(({ pillar }) => pillar === 'reliability') ? standaloneScope : undefined,
  );
  const scanned = new Set<string>();
  const incomplete = new Set<string>();
  const batchedConfigs: BatchedConfig[] = [];
  const packageOf = packageDirectoryFinder(bundled.sys.fileExists);
  const findings = new Map<string, Finding>();
  const skippedFiles: SkippedFile[] = [];
  const canonical = (filename: string) => api.getCanonicalFileName(path.resolve(filename));
  const componentScripts = new ComponentScripts(skippedFiles, canonical);
  // Which folders' manifests name a component framework, shared by every config of the scan.
  const frameworkFolders = new Map<string, boolean>();

  // Virtual component scripts reach the native process as a layer of files over the disk.
  function createProgram(
    roots: string[],
    compilerOptions: CompilerOptions,
  ): { program: NativeProgram; dispose(): void } {
    const layer = roots.flatMap((filename) => {
      const text = componentScripts.read(filename);
      return text === undefined ? [] : [[filename, text]];
    });
    if (!layer.length) {
      const program = api.createProgram(roots, compilerOptions);
      return { program, dispose: () => program.dispose() };
    }
    const { createFileSystemLayer } = requireNative('typescript/fs');
    const snapshot = api.createSnapshot({
      fileSystem: createFileSystemLayer(layer),
      createPrograms: [{ rootFiles: roots, compilerOptions }],
    });
    const [program] = snapshot.operation.createdPrograms;
    if (!program) {
      snapshot.dispose();
      throw new Error('Unable to create a program for the component scripts.');
    }
    return {
      program,
      dispose() {
        try {
          program.dispose();
        } finally {
          snapshot.dispose();
        }
      },
    };
  }

  // A `types` entry that is not installed leaves only those globals unresolved, as in the
  // TypeScript engine.
  const reportedTypeLibraries = new Set<string>();
  function withoutMissingTypeLibraries(diagnostics: NativeDiagnostic[] = []): NativeDiagnostic[] {
    const missing = diagnostics.filter((diagnostic) => diagnostic.code === missingTypeLibraryCode);
    const names = missing
      .map((diagnostic) => /'([^']+)'/.exec(diagnostic.text)?.[1])
      .filter((name): name is string => !!name && !reportedTypeLibraries.has(name));
    if (names.length) {
      names.forEach((name) => reportedTypeLibraries.add(name));
      console.error(
        terminalSafe(`Note: type libraries not installed (${names.join(', ')}); analysis continued without them.`),
      );
    }
    return diagnostics.filter((diagnostic) => diagnostic.code !== missingTypeLibraryCode);
  }

  function checkErrors(diagnostics: NativeDiagnostic[]): void {
    diagnostics = withoutMissingTypeLibraries(diagnostics);
    if (diagnostics.length) {
      throw new Error(binding.formatDiagnostics(diagnostics, api).trim());
    }
  }

  // An `extends` naming a package that is not installed leaves the config's own settings, as in the
  // TypeScript engine.
  const notedBases = new Set<string>();
  function withoutMissingPackageBases(diagnostics: NativeDiagnostic[] = []): NativeDiagnostic[] {
    const isMissingBase = (diagnostic: NativeDiagnostic) => missingPackageBase(diagnostic) !== undefined;
    for (const diagnostic of diagnostics.filter(isMissingBase)) {
      // Referenced projects usually share their bases, so each missing base is noted once.
      const base = missingPackageBase(diagnostic);
      if (base === undefined || notedBases.has(base)) continue;
      notedBases.add(base);
      const { line, character } = diagnostic.startPosition;
      const location = `${path.resolve(diagnostic.fileName)}(${line + 1},${character + 1})`;
      console.error(
        terminalSafe(
          `Note: ${location} ${diagnostic.text} Checked with this config's own settings until it is installed.`,
        ),
      );
    }
    return diagnostics.filter((diagnostic) => !isMissingBase(diagnostic));
  }

  function checkConfig(diagnostics: NativeDiagnostic[] | undefined): void {
    diagnostics = withoutMissingTypeLibraries(withoutMissingPackageBases(diagnostics));
    if (fallback && diagnostics?.length) {
      throw new IncompatibleProject([...new Set(diagnostics.map((diagnostic) => diagnostic.text))].join(' '));
    }
    checkErrors(diagnostics);
  }

  // `analyzes` picks the roots to report on; the others still load for types.
  function scan(
    configRoots: string[],
    options: CompilerOptions,
    analyzes: (filename: string) => boolean,
    config?: string,
  ): void {
    const { roots, inputs } = componentScripts.select(configRoots, analyzes, isSourceInput);
    if (!inputs.length) return;
    if (!config) return scanBatch(roots, inputs, options, false);
    const configName = relativeToWorkingDirectory(config);
    const allInputs = new Set(inputs);
    const { batches, retainedFacts, notes } = planConfigBatches({
      roots,
      inputs,
      allInputs,
      configName,
      packageOf,
      readFile: bundled.sys.readFile,
    });
    for (const note of notes) console.error(terminalSafe(note));
    const batched = batches.length > 1;
    if (batched) batchedConfigs.push({ config: configName, batches: batches.length });
    for (const batch of batches) {
      const selected = batched ? batchRoots(roots, allInputs, new Set(batch), retainedFacts) : roots;
      scanBatch(selected, batch, options, batched);
    }
  }

  function scanBatch(roots: string[], inputs: string[], options: CompilerOptions, batched: boolean): void {
    const created = createProgram(roots, { ...withoutRemovedOptions(options, binding), noEmit: true });
    const { program } = created;
    try {
      // The native compiler reads the disk itself, out of reach of the scan cache's read watch.
      noteSourcesRead(program.getSourceFileNames().filter((filename) => componentOfScript(filename) === undefined));
      checkErrors(program.getProgramDiagnostics());
      // The native service accepts an array, saving a round-trip per input.
      const syntaxErrorsByFile = Map.groupBy(program.getSyntacticDiagnostics(inputs), (diagnostic) =>
        canonical(diagnostic.fileName),
      );
      const adapter = adaptProgram(program, options);
      if (!onlyFiles && !files.length && schemaTooling.analyzesSchemaTooling(selectedAnalyzers)) emails.record(adapter);
      // Every config is visited before the first scan, so a run that never enables schema tooling skips the
      // per-program inventory that only that check reads.
      if (
        !files.length &&
        !onlyFiles &&
        visitedConfigs.size > 0 &&
        !usesReferences &&
        !multipleProjects &&
        schemaTooling.analyzesSchemaTooling(selectedAnalyzers)
      ) {
        recordProgramFiles(adapter, programsForFile, (file) => canonical(path.resolve(file)));
        if (!batched) enableSchemaTooling(adapter);
      }
      const localFiles = new Set<SourceFile>();
      for (const filename of inputs) {
        const source = program.getSourceFile(filename);
        if (!source) throw new Error('Unable to load source: ' + filename);
        if (localFiles.has(source)) continue;
        localFiles.add(source);
        const key = canonical(source.fileName);
        const component = componentOfScript(source.fileName);
        if (component !== undefined) {
          analyzeComponentScript(adapter, source, component, syntaxErrorsByFile.get(key));
          continue;
        }
        const file = relativeToWorkingDirectory(source.fileName);
        const syntaxErrors = remainingSyntaxFailures(
          source.fileName,
          syntaxErrorsByFile.get(key) ?? [],
          ({ code, startPosition }) => ({ code, position: startPosition }),
        );
        if (syntaxErrors.length) {
          const failures = syntaxErrors.map(({ code, startPosition }) => ({ code, line: startPosition.line }));
          recordUnparsedFile(skippedFiles, source.fileName, failures, (index) => {
            const diagnostic = syntaxErrors[index];
            const reason = nativeSyntaxFailureMessage(
              source,
              diagnostic,
              binding.formatDiagnostics([diagnostic], api).trim(),
            );
            return { skipped: { file, reason }, note: `${reason} Skipped that file, which does not parse.` };
          });
          continue;
        }
        const priorSkips = skippedFiles.length;
        const fileFindings = analyzeWithEach(adapter, source, file);
        if (!fileFindings) continue;
        if (skippedFiles.length > priorSkips) incomplete.add(key);
        scanned.add(key);
        for (const finding of fileFindings) {
          toComponentFinding(finding, source.fileName);
          // A rule can report in another file than the scanned one, so that file is part of the key.
          const findingKey = finding.file === undefined ? key : canonical(finding.file);
          if (finding.file !== undefined) finding.file = relativeToWorkingDirectory(finding.file);
          mergeFinding(
            findings,
            `${findingKey}\0${finding.line}\0${finding.column}\0${finding.ruleId}\0${finding.message}`,
            finding,
          );
        }
      }
    } finally {
      created.dispose();
    }
  }

  // A component's scripts do not count as scanned files: the markup pass counts the component, and a script that does
  // not parse skips only the component's script blocks.
  function analyzeComponentScript(
    adapter: ProgramAdapter,
    source: SourceFile,
    component: string,
    syntaxErrors: NativeDiagnostic[] | undefined,
  ): void {
    const file = relativeToWorkingDirectory(component);
    if (syntaxErrors?.length) {
      const [diagnostic] = syntaxErrors;
      const { line, character } = diagnostic.startPosition;
      const message = nativeSyntaxFailureMessage(source, diagnostic, `${diagnostic.text} (TS${diagnostic.code})`);
      recordSkippedComponent(skippedFiles, component, `${file}(${line + 1},${character + 1}): ${message}`);
      return;
    }
    for (const finding of analyzeWithEach(adapter, source, file) ?? []) {
      toComponentFinding(finding, source.fileName);
      const findingKey = canonical(finding.file ?? component);
      finding.file = relativeToWorkingDirectory(finding.file ?? component);
      mergeFinding(
        findings,
        `${findingKey}\0${finding.line}\0${finding.column}\0${finding.ruleId}\0${finding.message}`,
        finding,
      );
    }
  }

  // Keep successful findings even if the file is incomplete for another analyzer.
  function analyzeWithEach(adapter: ProgramAdapter, source: SourceFile, file: string): Finding[] | undefined {
    let fileFindings: Finding[] | undefined = analyzerSkips ? [] : undefined;
    for (const analyzer of selectedAnalyzers) {
      try {
        const analyzerFindings = analyzer.analyzeFile(adapter, source, policy);
        if (selectedAnalyzers.length > 1)
          for (const finding of analyzerFindings) finding.pillar = sourcePillarOf(finding.ruleId, analyzer.pillar);
        fileFindings = [...(fileFindings ?? []), ...analyzerFindings];
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        recordSkippedFile(
          analyzerSkips ? (analyzerSkips[analyzer.pillar] ??= []) : skippedFiles,
          { file, reason: message },
          `The ${analyzer.pillar} analysis of ${file} failed (${message}). Skipped that file.`,
        );
      }
    }
    return fileFindings;
  }

  // Collects every config with source inputs, in scan order, after validating its options.
  function visitConfig(
    { config: filename, scope, companion, explicit, excludedRoots }: ScanEntry,
    projects: ScanProject[],
  ): void {
    // realpath resolves the reference even before the native API initializes.
    const key = fs.realpathSync.native(filename);
    // A companion already visited as a reference still sets its folder's JavaScript boundary.
    if (visitedConfigs.has(key)) {
      if (companion) scopesWithoutJs.delete(scope ?? path.dirname(filename));
      return;
    }
    visitedConfigs.add(key);
    const parsed = api.parseConfigFile(filename);
    const components = usesComponentFramework(path.dirname(filename), frameworkFolders)
      ? componentFilesOf(filename)
      : [];
    // `checkJs` turns JavaScript on when `allowJs` is unset. A discovered config that lists no inputs because it
    // leaves the JavaScript out still has that JavaScript checked, so TS18003 waits for the final source count.
    const allowsJs = parsed.options.allowJs ?? parsed.options.checkJs;
    checkConfig(
      parsed.errors?.filter(
        (diagnostic) =>
          !isIgnorableUnknownOption(diagnostic) &&
          !(
            diagnostic.code === noInputsCode &&
            (components.length || allowNoSourceFiles || (!allowsJs && !explicit))
          ) &&
          !(diagnostic.code === emptyFilesListCode && allowNoSourceFiles),
      ),
    );
    const missingBase = parsed.errors?.some((diagnostic) => missingPackageBase(diagnostic) !== undefined) ?? false;
    const compilerOptions = optionsWithFallbackJsx(parsed, missingBase);
    const options = withWorkspaceSources(withoutBaseUrl(withoutEmitOptions(compilerOptions)), path.dirname(filename));
    if (parsed.projectReferences?.length) usesReferences = true;
    for (const reference of parsed.projectReferences ?? []) {
      visitConfig({ config: resolveConfig(reference.path), scope, explicit }, projects);
    }
    // The companion jsconfig names the JavaScript the project checks, so its folder needs no fallback.
    if (companion) scopesWithoutJs.delete(scope ?? path.dirname(filename));
    else if (!allowsJs) {
      const jsScope = scope ?? path.dirname(filename);
      const leftOut = scopesWithoutJs.get(jsScope) ?? { configs: [], checksLeftOut: !explicit };
      leftOut.configs.push(filename);
      scopesWithoutJs.set(jsScope, leftOut);
    }
    const existing = existingRootFiles(filename, parsed.fileNames, isExistingFile, notedRootFiles);
    if (!standaloneScope && analyzers?.some(({ pillar }) => pillar === 'reliability')) {
      for (const folder of sweptFolders({ config: filename, scope, explicit, fileNames: existing })) {
        standaloneRoots.add(folder);
      }
    }
    const rootFiles = scopedProjectRoots([...existing, ...components], onlyFiles);
    const isReported = (filename: string) =>
      (isSourceInput(filename) || isComponentFile(filename)) && isInScope(scope, filename);
    if (!rootFiles.some(isReported)) return;
    // Option diagnostics do not depend on root files, so an empty program reports them cheaply.
    const optionsProgram = api.createProgram([], { ...withoutRemovedOptions(options, binding), noEmit: true });
    try {
      checkConfig(optionsProgram.getProgramDiagnostics());
    } finally {
      optionsProgram.dispose();
    }
    // The companion jsconfig only adds what the tsconfig left out; scans run in visit order.
    const isNew = (filename: string) => !companion || !scanned.has(canonical(filename));
    projects.push([
      rootFiles,
      options,
      (filename: string) => isInScope(scope, filename) && isNew(filename) && !excludedRoots?.has(fileKey(filename)),
      filename,
    ]);
  }

  try {
    const projects: ScanProject[] = [];
    // Explicit files, and JavaScript a config without `allowJs` leaves out, have no config of their own.
    const { ScriptTarget } = requireNative('typescript/ast');
    const standaloneOptions: CompilerOptions = {
      target: ScriptTarget.ES2022,
      module: binding.ModuleKind.NodeNext,
      allowJs: true,
      checkJs: false,
      skipLibCheck: true,
      jsx: binding.JsxEmit.Preserve,
      ...(policy && { strictNullChecks: true }),
    };
    if (files.length) {
      const roots = files.map((filename) => {
        if (!isSourceInput(filename) || !fs.statSync(filename, { throwIfNoEntry: false })?.isFile()) {
          throw sourceFileInputError(filename);
        }
        return path.resolve(filename);
      });
      projects.push([roots, standaloneOptions, () => true]);
    } else {
      for (const entry of scanEntries(project, ownership)) visitConfig(entry, projects);
    }
    for (const args of projects) scan(...args);
    // The native API starts with the first program, so a scan of only configless sources has nothing to look up.
    const isScanned = (filename: string) => scanned.size > 0 && scanned.has(canonical(filename));
    const filesIn = sourceSweepFiles(scopesWithoutJs, standaloneRoots);
    const leftOut = unscannedJavaScript(scopesWithoutJs, isScanned, onlyFiles, filesIn);
    const configless = standaloneFiles.filter(
      (filename) => !isScanned(filename) && (!onlyFiles || onlyFiles(filename)),
    );
    scan([...leftOut.files, ...configless], standaloneOptions, () => true);
    leftOut.note();
    const standaloneCoverage = { checked: 0, skipped: 0, excluded: 0 };
    const firstStandaloneSkip = skippedFiles.length;
    if (!files.length && selectedAnalyzers.some((analyzer) => analyzer.pillar === 'reliability')) {
      const standaloneKey = (file: string) => (scanned.size ? canonical(file) : fileKey(file));
      for (const finding of standaloneFindings({
        roots: standaloneRoots,
        filesIn,
        isScanned,
        skippedFiles,
        excludedFiles: standaloneExcluded,
        coverage: standaloneCoverage,
        onlyFiles,
      })) {
        const file = finding.file ?? '';
        finding.file = relativeToWorkingDirectory(file);
        if (selectedAnalyzers.length > 1) finding.pillar = sourcePillarOf(finding.ruleId, 'reliability');
        mergeFinding(
          findings,
          `${standaloneKey(file)}\0${finding.line}\0${finding.column}\0${finding.ruleId}\0${finding.message}`,
          finding,
        );
      }
    }
    noteFlowSkips(skippedFiles);
    emails.clear(findings.values());
    schemaTooling.clearMultiProgramSchemaToolingReason(findings.values(), programsForFile, (file) =>
      canonical(path.resolve(file)),
    );
    if (
      !scanned.size &&
      !componentScripts.size &&
      !standaloneCoverage.checked &&
      !onlyFiles &&
      !skippedFiles.length &&
      !allowNoSourceFiles
    )
      throw new CliUsageError('No JavaScript or TypeScript source files to check.');
    if (analyzerSkips && skippedFiles.length > firstStandaloneSkip)
      (analyzerSkips.standaloneReliability ??= []).push(...skippedFiles.splice(firstStandaloneSkip));
    return {
      ...countsWithStandalone(scanned.size - incomplete.size, standaloneCoverage),
      ...(batchedConfigs.length && { batchedConfigs }),
      findings: [...findings.values()].sort(compareFindings),
      ...(skippedFiles.length && { skippedFiles }),
    };
  } catch (error) {
    if (error instanceof IncompatibleProject) return { fallback: true, reason: error.message };
    throw error;
  }
}

export { analyzeNative };
