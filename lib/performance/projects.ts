import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { withPrismaPackageInventory } from './schema/prisma-owners.js';
import { analyzeFile } from './analyze.js';
import { analyzeFile as analyzeReliabilityFile } from '../reliability/analyze.js';
import { withManifestInventory } from '../reliability/manifest-snapshot.js';
import { withNextEnvInventory } from '../shared/analysis/next-env-config.js';
import { standaloneFindings, sweptFolders } from '../reliability/standalone-sources.js';
import { analyzeFile as analyzeAccessibilityFile } from '../accessibility/analyze.js';
import { sourcePillarOf } from '../shared/rule-registry.js';
import { withoutEmitOptions } from './cli/emit-options.js';
import { cacheFileText, cachePathTest, canonicalFileName, maximumCachedCharacters } from './probe-caches.js';
import { batchRoots, packageDirectoryFinder, planConfigBatches } from './program-batches.js';
import { analyzesSchemaTooling, schemaToolingTracker } from './analysis/schema-tooling.js';
import {
  collectUninstalledDependencies,
  collectUnresolvedPackages,
  formatMissingPackagesNote,
  formatUninstalledDependencyNote,
} from './analysis/missing-packages.js';
import {
  compareFindings,
  isInScope,
  isSourceInput,
  scopedProjectRoots,
  mergeFinding,
  scanEntries,
  resolveConfig,
} from './analysis/source-inputs.js';
import type { ScanEntry, WorkspaceSourceOwnership } from './analysis/source-inputs.js';
import { fileKey } from '../shared/system/file-key.js';
import { relativeToWorkingDirectory } from '../shared/system/posix-path.js';
import { recordSkippedFile } from '../shared/reporting/coverage-notes.js';
import { noteFlowSkips, recordUnparsedFile } from '../shared/reporting/flow-skips.js';
import { withCallNameInventory } from '../shared/analysis/caller-name-inventory.js';
import {
  ComponentScripts,
  componentExtensions,
  componentOfScript,
  isComponentFile,
  toComponentFinding,
} from '../shared/analysis/component-scripts.js';
import { missingPackageBase, workspacePackagesAround, workspaceSourceEntry } from '../shared/workspaces.js';
import { existingRootFiles } from '../shared/config-root-files.js';
import { locateDiagnostic, remainingSyntaxFailures } from '../shared/analysis/valid-javascript.js';
import { packageNameOf } from '../shared/system/text-helpers.js';
import { createSharedLibs } from './shared-libs.js';
import type { SharedLibs } from './shared-libs.js';
import type { CompilerHost, CompilerOptions, Diagnostic, ParsedCommandLine, Program, SourceFile } from 'typescript';
import type { BatchedConfig, Finding, ProgramAdapter, ScanResult, SkippedFile } from '../shared/types.js';
import type { PerformancePolicy } from './types/performance-policy.js';
import type { ProgramScanOptions } from './types/program-scan.js';
import type { SourceAnalyzer } from './types/source-analyzer.js';
import { unscannedJavaScript, type LeftOutScope } from './analysis/unscanned-javascript.js';

// The file-system probes a scan caches; they replace the compiler host's own.
interface HostProbes {
  fileExists(filename: string): boolean;
  directoryExists(directory: string): boolean;
  readFile(filename: string): string | undefined;
}

// The parsed lib.*.d.ts files that several programs of one run share.
type WorkspaceEntryFinder = (directory: string, subpath: string) => string | undefined;

// What a caller passes: one config or several, or explicit files; `onlyFiles` keeps just the
// changed ones.
interface SourceScanOptions {
  project?: string | string[];
  ownership?: WorkspaceSourceOwnership;
  files: string[];
  /** Sources of workspace packages without a config, checked with the standalone defaults beside the configs. */
  standaloneFiles?: readonly string[];
  standaloneScope?: readonly string[];
  standaloneExcluded?: readonly string[];
  /** Collect standalone reliability skips separately when reporting more than one checker. */
  standaloneReliabilitySkips?: SkippedFile[];
  policy?: PerformancePolicy;
  onlyFiles?: (filename: string) => boolean;
  analyzers?: SourceAnalyzer[];
  preRead?: ReadonlyMap<string, string | undefined>;
  allowNoSourceFiles?: boolean;
}
import { fileURLToPath } from 'node:url';
const compilerLibDirectory = path.dirname(fileURLToPath(import.meta.resolve('typescript')));
const bundledLibPattern = /^lib(?:\.[\w.-]+)?\.d\.ts$/;
const docMode = ts.JSDocParsingMode.ParseForTypeErrors;
const noInputsCode = 18003;
const emptyFilesListCode = 18002;

const preReadConcurrency = 32;

// Reads the project's source files concurrently before synchronous TypeScript program creation so
// disk IO does not serialize across thousands of files.
async function preReadSources({
  project,
  files = [],
  onlyFiles,
}: {
  project?: string | string[];
  files?: readonly string[];
  onlyFiles?: SourceScanOptions['onlyFiles'];
}): Promise<Map<string, string | undefined>> {
  const candidates = new Map<string, string>();
  const addCandidate = (filename: string) => {
    const resolved = path.resolve(filename);
    // A filtered file can still supply types through the compiler host's on-demand reads.
    if (onlyFiles && !onlyFiles(resolved)) return;
    const canonical = canonicalFileName(resolved);
    if (!candidates.has(canonical)) candidates.set(canonical, resolved);
  };
  if (files.length) {
    for (const file of files) if (isSourceInput(file)) addCandidate(file);
  } else {
    try {
      for (const { config } of scanEntries(project)) {
        const parsed = ts.getParsedCommandLineOfConfigFile(
          config,
          {},
          { ...ts.sys, onUnRecoverableConfigFileDiagnostic() {} },
        );
        for (const file of parsed?.fileNames ?? []) if (isSourceInput(file)) addCandidate(file);
      }
    } catch {
      // Invalid or missing configs are surfaced by analyzeSources with its full error context.
    }
  }
  const entries = [...candidates.entries()];
  const result = new Map<string, string | undefined>();
  let totalCharacters = 0;
  let index = 0;
  const worker = async () => {
    while (index < entries.length) {
      const [canonical, resolved] = entries[index++];
      if (totalCharacters >= maximumCachedCharacters) break;
      try {
        const text = await fs.promises.readFile(resolved, 'utf8');
        if (totalCharacters + text.length <= maximumCachedCharacters) {
          totalCharacters += text.length;
          result.set(canonical, text);
        }
      } catch {
        // Unreadable files fall back to synchronous ts.sys.readFile.
      }
    }
  };
  await Promise.all(Array.from({ length: Math.min(preReadConcurrency, entries.length) }, worker));
  return result;
}

// A workspace entry is looked up for every unresolved import of the package, and each lookup probes
// many candidate files.
function cacheWorkspaceEntries(): WorkspaceEntryFinder {
  const entries = new Map<string, string | undefined>();
  return (directory: string, subpath: string) => {
    const key = `${directory}\0${subpath}`;
    if (!entries.has(key)) entries.set(key, workspaceSourceEntry(directory, subpath));
    return entries.get(key);
  };
}

// Imports of a sibling workspace package whose built entry is missing (or that is not linked into
// node_modules) fall back to its source, so rules still see the types it exports. Packages outside
// the repository are never guessed.
function resolveWorkspaceSources(
  host: CompilerHost,
  settings: CompilerOptions,
  workspacePackages: ReadonlyMap<string, string>,
  findWorkspaceEntry: WorkspaceEntryFinder,
) {
  const cache = ts.createModuleResolutionCache(host.getCurrentDirectory(), host.getCanonicalFileName, settings);
  host.resolveModuleNameLiterals = (literals, containingFile, redirectedReference, options, containingSource) =>
    literals.map((literal) => {
      const mode = ts.getModeForUsageLocation(containingSource, literal, options);
      const resolution = ts.resolveModuleName(
        literal.text,
        containingFile,
        options,
        host,
        cache,
        redirectedReference,
        mode,
      );
      if (resolution.resolvedModule || /^[./]/.test(literal.text) || path.isAbsolute(literal.text)) return resolution;
      const name = packageNameOf(literal.text);
      const directory = workspacePackages.get(name);
      const resolvedFileName = directory && findWorkspaceEntry(directory, literal.text.slice(name.length + 1));
      if (!resolvedFileName) return resolution;
      return {
        resolvedModule: {
          resolvedFileName,
          extension: ts.extensionFromPath(resolvedFileName),
          isExternalLibraryImport: false,
        },
      };
    });
}

function createHost(
  settings: CompilerOptions,
  sharedLibs: SharedLibs | undefined,
  probes: HostProbes,
  workspacePackages: ReadonlyMap<string, string> | undefined,
  findWorkspaceEntry: WorkspaceEntryFinder,
) {
  const host = ts.createCompilerHost(settings);
  Object.assign(host, probes);
  host.jsDocParsingMode = docMode;
  if (workspacePackages?.size) resolveWorkspaceSources(host, settings, workspacePackages, findWorkspaceEntry);
  if (!sharedLibs) return host;
  const loadSource = host.getSourceFile;
  host.getSourceFile = (filename, languageOptions, onError, forceNew) => {
    const isBundledLib =
      bundledLibPattern.test(path.basename(filename)) && path.dirname(path.resolve(filename)) === compilerLibDirectory;
    const isPackageDeclaration =
      filename.endsWith('.d.ts') && (filename.includes('/node_modules/') || filename.includes('\\node_modules\\'));
    if (!forceNew && (isBundledLib || isPackageDeclaration)) {
      let snapshot = sharedLibs.snapshots.get(filename);
      if (!snapshot) {
        const contents = host.readFile(filename);
        if (contents !== undefined) {
          snapshot = ts.ScriptSnapshot.fromString(contents);
          sharedLibs.snapshots.set(filename, snapshot);
        }
      }
      if (snapshot) {
        // The registry separates ASTs by compiler settings and module format, bounded to the most
        // recent settings keys so large monorepos do not retain every bucket.
        return sharedLibs.acquire(filename, settings, snapshot, languageOptions);
      }
    }
    return loadSource(filename, languageOptions, onError, forceNew);
  };
  return host;
}

function diagnosticText(diagnostic: Diagnostic): string {
  const message = ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n');
  if (!diagnostic.file || diagnostic.start === undefined) return message;
  const { line, character } = diagnostic.file.getLineAndCharacterOfPosition(diagnostic.start);
  return diagnostic.file.fileName + '(' + (line + 1) + ',' + (character + 1) + ') ' + message;
}

// Projects written for TypeScript 5 keep options the bundled compiler deprecates; analysis is
// unaffected.
const analysisOptions: CompilerOptions = { noEmit: true, ignoreDeprecations: '6.0' };

// A `types` entry that is not installed leaves only those globals unresolved; any other option
// error is fatal.
const missingTypeLibraryCode = 2688;

function reportMissingTypeLibraries(diagnostics: readonly Diagnostic[]) {
  const names = diagnostics.map((diagnostic) => /'([^']+)'/.exec(diagnosticText(diagnostic))?.[1]);
  console.error(
    `Note: type libraries not installed (${names.filter(Boolean).join(', ')}); analysis continued without them.`,
  );
}

function uninstalledBaseConfigs(parsed: ParsedCommandLine): Diagnostic[] {
  return parsed.errors.filter((diagnostic) => missingPackageBase(diagnostic) !== undefined);
}

// Each analyzer is { pillar, analyzeFile(program, sourceFile, policy, forEachSourceCandidate) }.
// With more than one, every finding is stamped with its pillar (see sourcePillarOf) so the caller can
// split the report. A lone analyzer leaves the split to each finding's rule id.
const performanceAnalyzers: SourceAnalyzer[] = [{ pillar: 'performance', analyzeFile }];
const reliabilityAnalyzer: SourceAnalyzer = { pillar: 'reliability', analyzeFile: analyzeReliabilityFile };
// Reliability needs the performance analyzer too, for the reliability rules it still finds.
const reliabilityAnalyzers: SourceAnalyzer[] = [...performanceAnalyzers, reliabilityAnalyzer];
// Nothing of accessibility lives in the performance analyzer, so `loadwise a11y` runs this one alone.
const accessibilityAnalyzer: SourceAnalyzer = { pillar: 'accessibility', analyzeFile: analyzeAccessibilityFile };

interface AnalyzerRun {
  readonly program: Program;
  readonly source: SourceFile;
  readonly file: string;
  readonly policy?: PerformancePolicy;
  readonly forEachSourceCandidate?: ProgramAdapter['forEachSourceCandidate'];
  readonly skippedFiles?: SkippedFile[];
  readonly analyzers: SourceAnalyzer[];
}

function runAnalyzers({
  program,
  source,
  file,
  policy,
  forEachSourceCandidate,
  skippedFiles,
  analyzers,
}: AnalyzerRun): Finding[] {
  const findings: Finding[] = [];
  for (const analyzer of analyzers) {
    // One failing analyzer must not hide the findings of the other files or analyzers.
    let analyzerFindings: Finding[];
    try {
      analyzerFindings = analyzer.analyzeFile(program, source, policy, forEachSourceCandidate);
    } catch (error) {
      if (!skippedFiles) throw error;
      const failure = error instanceof Error ? error.message : String(error);
      recordSkippedFile(
        skippedFiles,
        { file, reason: failure },
        `The ${analyzer.pillar} analysis of ${file} failed (${failure}). Skipped that file for that analyzer.`,
      );
      continue;
    }
    for (const finding of analyzerFindings) {
      toComponentFinding(finding, source.fileName);
      finding.file = relativeToWorkingDirectory(finding.file ?? source.fileName);
      if (analyzers.length > 1) finding.pillar = sourcePillarOf(finding.ruleId, analyzer.pillar);
      findings.push(finding);
    }
  }
  return findings;
}

// A component's scripts count toward neither the scanned files nor the unresolved packages: the markup pass counts the
// component, and a script that does not parse skips only the component's script blocks.
function componentScriptFindings({
  program,
  source,
  component,
  policy,
  skippedFiles,
  analyzers,
}: Omit<AnalyzerRun, 'file'> & { component: string }): Finding[] {
  const file = relativeToWorkingDirectory(component);
  const [syntaxError] = program.getSyntacticDiagnostics(source);
  if (syntaxError) {
    const { line, character } = source.getLineAndCharacterOfPosition(syntaxError.start ?? 0);
    const message = ts.flattenDiagnosticMessageText(syntaxError.messageText, '\n');
    const reason = `${file}(${line + 1},${character + 1}): ${message}`;
    if (skippedFiles)
      recordSkippedFile(skippedFiles, { file, reason }, `${reason} Skipped the script blocks of that component.`);
    return [];
  }
  return runAnalyzers({ program, source, file, policy, skippedFiles, analyzers });
}

function analyzeProgram(options: ProgramScanOptions): ScanResult {
  return withManifestInventory(() =>
    withNextEnvInventory(() => withPrismaPackageInventory(() => scanProgram(options))),
  );
}

function scanProgram({
  program,
  inputs = program.getRootFileNames(),
  scanned = new Set<string>(),
  policy,
  forEachSourceCandidate,
  unresolvedPackages = new Set<string>(),
  analyzers = performanceAnalyzers,
  skippedFiles,
}: ProgramScanOptions): ScanResult {
  const optionErrors = program.getOptionsDiagnostics();
  const missingLibraries = optionErrors.filter((diagnostic) => diagnostic.code === missingTypeLibraryCode);
  const fatalErrors = optionErrors.filter((diagnostic) => diagnostic.code !== missingTypeLibraryCode);
  if (fatalErrors.length) throw new Error(fatalErrors.map(diagnosticText).join('\n'));
  if (missingLibraries.length) reportMissingTypeLibraries(missingLibraries);
  const findings: Finding[] = [];
  const localFiles = new Set<SourceFile>();
  const directory = program.getCurrentDirectory();
  for (const filename of inputs.filter(isSourceInput)) {
    const source = program.getSourceFile(filename);
    if (!source) throw new Error('Unable to load source: ' + filename);
    if (localFiles.has(source)) continue;
    const component = componentOfScript(source.fileName);
    if (component !== undefined) {
      localFiles.add(source);
      findings.push(...componentScriptFindings({ program, source, component, policy, skippedFiles, analyzers }));
      continue;
    }
    const syntaxErrors = remainingSyntaxFailures(
      source.fileName,
      program.getSyntacticDiagnostics(source),
      locateDiagnostic,
      source.text,
    );
    const file = relativeToWorkingDirectory(source.fileName);
    // Without a list to record skips in (watch mode), invalid input still surfaces as an error.
    if (syntaxErrors.length) {
      if (!skippedFiles) throw new Error(syntaxErrors.map(diagnosticText).join('\n'));
      const failures = syntaxErrors.map(({ code, start }) => ({
        code,
        line: source.getLineAndCharacterOfPosition(start).line,
      }));
      recordUnparsedFile(skippedFiles, source.fileName, failures, (index) => {
        const reason = diagnosticText(syntaxErrors[index]);
        return { skipped: { file, reason }, note: `${reason} Skipped that file, which does not parse.` };
      });
      continue;
    }
    collectUnresolvedPackages(program, source, unresolvedPackages);
    findings.push(...runAnalyzers({ program, source, file, policy, forEachSourceCandidate, skippedFiles, analyzers }));
    // Symlinked entry paths can resolve their relative imports differently.
    scanned.add(canonicalFileName(path.resolve(directory, source.fileName)));
    localFiles.add(source);
  }
  return { scannedFiles: scanned.size, findings: findings.sort(compareFindings) };
}

interface StandaloneReliabilitySweep {
  roots: ReadonlySet<string>;
  scanned: ReadonlySet<string>;
  analyzers: SourceScanOptions['analyzers'];
  skippedFiles: SkippedFile[];
  excludedFiles: readonly string[] | undefined;
  /** Collects the files the sweep read. */
  checkedFiles: Set<string>;
}

// Reliability rules that need no types also run on source files outside every analyzed program.
function standaloneReliabilityFindings({
  roots,
  scanned,
  analyzers,
  skippedFiles,
  excludedFiles,
  checkedFiles,
}: StandaloneReliabilitySweep): Finding[] {
  if (!analyzers?.includes(reliabilityAnalyzer)) return [];
  const findings = standaloneFindings(
    roots,
    (file) => scanned.has(canonicalFileName(file)),
    skippedFiles,
    excludedFiles,
    checkedFiles,
  );
  for (const finding of findings) {
    finding.file = relativeToWorkingDirectory(finding.file ?? '');
    if (analyzers.length > 1) finding.pillar = sourcePillarOf(finding.ruleId, reliabilityAnalyzer.pillar);
  }
  return findings;
}

// `project` is one config or an array of them. `onlyFiles` limits reportable roots while retaining configured declarations;
// imports still resolve through the config.
function analyzeSources(options: SourceScanOptions): ScanResult {
  return withManifestInventory(() =>
    withNextEnvInventory(() => withPrismaPackageInventory(() => withCallNameInventory(() => scanSources(options)))),
  );
}

function scanSources({
  project,
  ownership,
  files,
  standaloneFiles = [],
  standaloneScope,
  standaloneExcluded,
  standaloneReliabilitySkips,
  policy,
  onlyFiles,
  analyzers,
  preRead,
  allowNoSourceFiles,
}: SourceScanOptions): ScanResult {
  const findings: Finding[] = [];
  const scanned = new Set<string>();
  const configs = new Set<string>();
  const notedBases = new Set<string>();
  const notedRootFiles = new Set<string>();
  // Folders scanned with a config that leaves JavaScript out.
  const scopesWithoutJs = new Map<string, LeftOutScope>();
  // Folders whose files no program may have analyzed, listed once the programs are done.
  const standaloneRoots = new Set(standaloneScope);
  const referenceFindings = new Map<string, Finding>();
  const unresolvedPackages = new Set<string>();
  const skippedFiles: SkippedFile[] = [];
  const componentScripts = new ComponentScripts((component, reason) => {
    const file = relativeToWorkingDirectory(component);
    recordSkippedFile(
      skippedFiles,
      { file, reason },
      `${file}: ${reason} Skipped the script blocks of that component.`,
    );
  });
  // Each component is analyzed once, by the first config that reports it.
  const analyzedComponents = new Set<string>();
  const readSource = cacheFileText(ts.sys.readFile, preRead);
  const probes: HostProbes = {
    fileExists: cachePathTest(ts.sys.fileExists),
    directoryExists: cachePathTest(ts.sys.directoryExists),
    readFile: (filename) => componentScripts.read(filename) ?? readSource(filename),
  };
  const findWorkspaceEntry = cacheWorkspaceEntries();
  let sharedLibs: SharedLibs | undefined;
  // Findings merge and schema tooling follow project references, not mere lib sharing.
  let usesReferences = false;
  const entries = files.length ? [] : scanEntries(project, ownership);
  const workspacePackages = entries.length ? workspacePackagesAround(path.dirname(entries[0].config)) : undefined;
  // Several configs can include the same file, which must report once.
  const sharesFilesAcrossConfigs = [project].flat().length > 1;
  const mergesFindings = sharesFilesAcrossConfigs || entries.some(({ companion }) => companion);
  const schemaTooling = schemaToolingTracker(
    !files.length && !onlyFiles && !sharesFilesAcrossConfigs && analyzesSchemaTooling(analyzers),
    (file) => canonicalFileName(path.resolve(file)),
  );
  const batchedConfigs: BatchedConfig[] = [];
  const findPackageDirectory = packageDirectoryFinder(probes.fileExists);

  // Every program re-parses the lib.*.d.ts files unless several configs share them.
  if (entries.length > 1 || sharesFilesAcrossConfigs) sharedLibs = createSharedLibs(docMode);

  // A component is reported through its virtual script; one the scan does not report adds no types, since no
  // import resolves to it.
  function withComponentScripts(roots: readonly string[], analyzes: (filename: string) => boolean): string[] {
    return roots.flatMap((filename) => {
      if (!isComponentFile(filename)) return [filename];
      const key = canonicalFileName(path.resolve(filename));
      if (analyzedComponents.has(key) || !analyzes(filename)) return [];
      analyzedComponents.add(key);
      const script = componentScripts.add(filename);
      return script === undefined ? [] : [script];
    });
  }

  // `analyzes` picks the roots to report on; the others still load for types.
  function scan(
    configRoots: string[],
    options: CompilerOptions,
    analyzes: (filename: string) => boolean = () => true,
    config?: string,
  ) {
    const roots = withComponentScripts(configRoots, analyzes);
    const inputs = roots.filter(
      (filename: string) =>
        isSourceInput(filename) && (componentOfScript(filename) !== undefined || analyzes(filename)),
    );
    if (!inputs.length) return;
    const settings = { ...withoutEmitOptions(options), ...analysisOptions };
    const allInputs = new Set(inputs);
    const { batches, retainedFacts } = config
      ? batchedInputs(roots, inputs, allInputs, config)
      : { batches: [inputs], retainedFacts: new Set<string>() };
    for (const batch of batches) {
      const program = ts.createProgram(
        batches.length > 1 ? batchRoots(roots, allInputs, new Set(batch), retainedFacts) : roots,
        settings,
        createHost(settings, sharedLibs, probes, workspacePackages, findWorkspaceEntry),
      );
      // Schema tooling needs every use of a function, which one batch cannot prove; its advisories stay normal,
      // but batched programs still record their uses so demotions from other configs are cleared.
      schemaTooling.record(program, usesReferences || batches.length > 1);
      const { findings: programFindings } = analyzeProgram({
        program,
        inputs: batch,
        scanned,
        policy,
        unresolvedPackages,
        analyzers,
        skippedFiles,
      });
      for (const finding of programFindings) {
        if (usesReferences || mergesFindings || batches.length > 1) {
          const key = `${canonicalFileName(finding.file ?? '')}\0${finding.line}\0${finding.column}\0${finding.ruleId}\0${finding.message}`;
          mergeFinding(referenceFindings, key, finding);
        } else findings.push(finding);
      }
    }
  }

  // Only a config too large for one program is split; everything smaller stays a single program.
  function batchedInputs(
    roots: readonly string[],
    inputs: string[],
    allInputs: ReadonlySet<string>,
    config: string,
  ): { batches: string[][]; retainedFacts: Set<string> } {
    const configName = relativeToWorkingDirectory(config);
    const { batches, retainedFacts, notes } = planConfigBatches({
      roots,
      inputs,
      allInputs,
      configName,
      packageOf: findPackageDirectory,
      readFile: probes.readFile ?? ts.sys.readFile,
    });
    if (batches.length > 1) batchedConfigs.push({ config: configName, batches: batches.length });
    for (const note of notes) console.error(note);
    return { batches, retainedFacts };
  }

  function visitConfig({ config: filename, scope, companion, explicit, excludedRoots }: ScanEntry): void {
    const canonical = fs.realpathSync(filename);
    // A companion already visited as a reference still sets its folder's JavaScript boundary.
    if (configs.has(canonical)) {
      if (companion) scopesWithoutJs.delete(scope ?? path.dirname(filename));
      return;
    }
    configs.add(canonical);
    const parsed = ts.getParsedCommandLineOfConfigFile(
      filename,
      {},
      {
        ...ts.sys,
        ...probes,
        onUnRecoverableConfigFileDiagnostic(diagnostic) {
          throw new Error(diagnosticText(diagnostic));
        },
      },
      undefined,
      undefined,
      componentExtensions,
    );
    if (!parsed) throw new Error('Unable to read project: ' + filename);
    const missingBases = uninstalledBaseConfigs(parsed);
    // `checkJs` turns JavaScript on when `allowJs` is unset. A discovered config that lists no inputs because it
    // leaves the JavaScript out still has that JavaScript checked, so TS18003 waits for the final source count.
    const allowsJs = parsed.options.allowJs ?? parsed.options.checkJs;
    const configErrors = parsed.errors.filter(
      (diagnostic) =>
        !missingBases.includes(diagnostic) &&
        !(diagnostic.code === noInputsCode && (allowNoSourceFiles || (!allowsJs && !explicit))) &&
        !(diagnostic.code === emptyFilesListCode && allowNoSourceFiles),
    );
    if (configErrors.length) throw new Error(configErrors.map(diagnosticText).join('\n'));
    for (const diagnostic of missingBases) {
      // Referenced projects usually share their bases, so each missing base is noted once.
      const base = missingPackageBase(diagnostic);
      if (base === undefined || notedBases.has(base)) continue;
      notedBases.add(base);
      console.error(
        `Note: ${diagnosticText(diagnostic)} Checked with this config's own settings until it is installed.`,
      );
    }
    if (parsed.projectReferences?.length) {
      usesReferences = true;
      sharedLibs ??= createSharedLibs(docMode);
    }
    for (const reference of parsed.projectReferences ?? []) {
      visitConfig({ config: resolveConfig(ts.resolveProjectReferencePath(reference)), scope, explicit });
    }
    // The companion jsconfig names the JavaScript the project checks, so its folder needs no fallback.
    if (companion) scopesWithoutJs.delete(scope ?? path.dirname(filename));
    else if (!allowsJs) {
      const jsScope = scope ?? path.dirname(filename);
      const leftOut = scopesWithoutJs.get(jsScope) ?? { configs: [], checksLeftOut: !explicit };
      leftOut.configs.push(filename);
      scopesWithoutJs.set(jsScope, leftOut);
    }
    // The companion jsconfig only adds what the tsconfig left out.
    const isNew = (filename: string) => !companion || !scanned.has(canonicalFileName(path.resolve(filename)));
    const rootFiles = existingRootFiles(filename, parsed.fileNames, probes.fileExists, notedRootFiles);
    if (!standaloneScope && !onlyFiles && analyzers?.includes(reliabilityAnalyzer)) {
      const sources = rootFiles.filter((file) => !isComponentFile(file));
      for (const folder of sweptFolders({ config: filename, scope, explicit, fileNames: sources })) {
        standaloneRoots.add(folder);
      }
    }
    scan(
      scopedProjectRoots(rootFiles, onlyFiles),
      parsed.options,
      (filename: string) => isInScope(scope, filename) && isNew(filename) && !excludedRoots?.has(fileKey(filename)),
      filename,
    );
  }

  // Explicit files, and JavaScript a config without `allowJs` leaves out, have no config of their own.
  const standaloneOptions: CompilerOptions = {
    target: ts.ScriptTarget.ES2022,
    module: ts.ModuleKind.NodeNext,
    allowJs: true,
    checkJs: false,
    skipLibCheck: true,
    jsx: ts.JsxEmit.Preserve,
    ...(policy && { strictNullChecks: true }),
  };
  if (files.length) {
    const paths = files.map((filename: string) => {
      if (!ts.sys.fileExists(filename) || !isSourceInput(filename)) {
        throw new Error('Expected an existing JS or TS source file: ' + filename);
      }
      return path.resolve(filename);
    });
    scan(paths, standaloneOptions);
  } else {
    for (const entry of entries) visitConfig(entry);
    const isScanned = (filename: string) => scanned.has(canonicalFileName(filename));
    const leftOut = unscannedJavaScript(scopesWithoutJs, isScanned, onlyFiles);
    const configless = standaloneFiles.filter(
      (filename) => !isScanned(filename) && (!onlyFiles || onlyFiles(filename)),
    );
    scan([...leftOut.files, ...configless], standaloneOptions);
    leftOut.note();
  }
  for (const packageName of unresolvedPackages) console.error(formatMissingPackagesNote(packageName));
  const uninstalled = new Set<string>();
  for (const scope of new Set(entries.map(({ config, scope }) => scope ?? path.dirname(config)))) {
    collectUninstalledDependencies(scope, workspacePackages, uninstalled);
  }
  for (const packageName of uninstalled) {
    if (!unresolvedPackages.has(packageName)) console.error(formatUninstalledDependencyNote(packageName));
  }
  for (const finding of referenceFindings.values()) findings.push(finding);
  schemaTooling.clear(findings);
  const standaloneChecked = new Set<string>();
  const firstStandaloneReliabilitySkip = skippedFiles.length;
  if (!files.length && !onlyFiles)
    findings.push(
      ...standaloneReliabilityFindings({
        roots: standaloneRoots,
        scanned,
        analyzers,
        skippedFiles,
        excludedFiles: standaloneExcluded,
        checkedFiles: standaloneChecked,
      }),
    );
  noteFlowSkips(skippedFiles);
  if (
    !scanned.size &&
    !componentScripts.size &&
    !standaloneChecked.size &&
    !onlyFiles &&
    !skippedFiles.length &&
    !allowNoSourceFiles
  )
    throw new Error('No JavaScript or TypeScript source files to check.');
  if (standaloneReliabilitySkips)
    standaloneReliabilitySkips.push(...skippedFiles.splice(firstStandaloneReliabilitySkip));
  return {
    scannedFiles: scanned.size,
    findings: findings.sort(compareFindings),
    ...(skippedFiles.length > 0 && { skippedFiles }),
    ...(batchedConfigs.length > 0 && { batchedConfigs }),
  };
}

export {
  analysisOptions,
  analyzeProgram,
  analyzeSources,
  diagnosticText,
  preReadSources,
  resolveConfig,
  performanceAnalyzers,
  reliabilityAnalyzer,
  reliabilityAnalyzers,
  accessibilityAnalyzer,
};
