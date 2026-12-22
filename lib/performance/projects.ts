import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { withSourceScanInventories } from './scan-inventories.js';
import {
  countsWithStandalone,
  standaloneFindings,
  sweptFolders,
  type StandaloneOptions,
} from '../reliability/standalone-sources.js';
import { sourcePillarOf } from '../shared/rule-registry.js';
import { CliUsageError } from '../shared/system/sentry.js';
import { withoutEmitOptions } from './cli/emit-options.js';
import { cacheFileStats, cacheFileText, cachePathTest, canonicalFileName, preReadSourceTexts } from './probe-caches.js';
import { batchRoots, batchSourceBytes, packageDirectoryFinder, planConfigBatches } from './program-batches.js';
import { analyzesSchemaTooling, schemaToolingTracker } from './analysis/schema-tooling.js';
import { emailPrograms } from './analysis/email-programs.js';
import { missingPackageNotes, optionsWithFallbackJsx } from './analysis/missing-packages.js';
import {
  analysisOptions,
  blockingConfigErrors,
  createHost,
  diagnosticText,
  docMode,
  noteMissingBases,
  parseProjectConfig,
  preReadSources,
  uninstalledBaseConfigs,
} from './project-host.js';
import {
  accessibilityAnalyzer,
  analyzeProgram,
  performanceAnalyzers,
  reliabilityAnalyzer,
  reliabilityAnalyzers,
  scanProgram,
} from './program-scan.js';
import {
  compareFindings,
  isInScope,
  scopedProjectRoots,
  mergeFinding,
  scanEntries,
  resolveConfig,
  sourceFileInputError,
} from './analysis/source-inputs.js';
import { isSourceInput } from '../shared/system/source-input.js';
import type { ScanEntry, WorkspaceSourceOwnership } from './analysis/source-inputs.js';
import { fileKey } from '../shared/system/file-key.js';
import { recordJavaScriptBoundary, unpreparedFolderSources } from './analysis/config-folder-scope.js';
import { relativeToWorkingDirectory } from '../shared/system/posix-path.js';
import { noteFlowSkips } from '../shared/reporting/flow-skips.js';
import { withCallNameInventory } from '../shared/analysis/caller-name-inventory.js';
import * as components from '../shared/analysis/component-scripts.js';
import { workspacePackagesAround } from '../shared/workspaces.js';
import { planReferences, unpreparedReferencesNote } from './analysis/unprepared-references.js';
import { existingRootFiles } from '../shared/config-root-files.js';
import { cacheWorkspaceEntries } from './workspace-sources.js';
import { createSharedLibs } from './shared-libs.js';
import { entryRootOwners } from './analysis/root-owners.js';
import {
  configuredConcurrency,
  goWorkerCount,
  workerCount,
  type ConcurrencySetting,
} from '../shared/system/concurrency.js';
import { runInWorkers } from './parallel/program-pool.js';
import { goEngineSelected, runInGoEngine, traceOutcome } from './engine/go-engine.js';
import { runGoPrograms } from './engine/go-programs.js';
import { createThreadCaches, runProgramJob } from './parallel/program-job.js';
import { mergeOutcome, settleProgram, type MergeTargets, type PendingProgram } from './parallel/program-merge.js';
import { policyRecipeOf, portablePolicy } from './parallel/worker-policy.js';
import { isLoaded as sqlParserLoaded } from './sql/pg-parser.js';
import { currentSnapshot } from './schema/context.js';
import { reviewFixesRequested } from '../shared/fix/review-fix-mode.js';
import { watchesSourceReads } from '../shared/analysis/scan-cache-sources.js';
import type { JobEnvironment, ProgramJob, ThreadCaches } from './parallel/program-job.js';
import type { ProgramWorkerSettings } from './parallel/program-messages.js';
import type { PillarName } from '../shared/types/pillar-name.js';
import type { SharedLibs } from './shared-libs.js';
import type { CompilerOptions, ParsedCommandLine } from 'typescript';
import type { BatchedConfig, Finding, ScanResult, SkippedFile } from '../shared/types.js';
import type { PerformancePolicy } from './types/performance-policy.js';
import type { AnalyzerSkips } from './types/program-scan.js';
import type { SourceAnalyzer } from './types/source-analyzer.js';
import { sourceSweepFiles, unscannedJavaScript, type LeftOutScope } from './analysis/unscanned-javascript.js';
import type { HostProbes } from './project-host.js';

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
  /** Keep analyzer-specific skips out of other checkers' reports. */
  analyzerSkips?: AnalyzerSkips;
  policy?: PerformancePolicy;
  onlyFiles?: (filename: string) => boolean;
  analyzers?: SourceAnalyzer[];
  preRead?: ReadonlyMap<string, string | undefined>;
  allowNoSourceFiles?: boolean;
  /** Leaves out the files no program holds, which a watch does not report. */
  programsOnly?: boolean;
}

// Reliability rules that need no types also run on source files outside every analyzed program.
function standaloneReliabilityFindings(
  analyzers: SourceScanOptions['analyzers'],
  options: StandaloneOptions,
): Finding[] {
  if (!analyzers?.includes(reliabilityAnalyzer)) return [];
  const findings = standaloneFindings(options);
  for (const finding of findings) {
    finding.file = relativeToWorkingDirectory(finding.file ?? '');
    if (analyzers.length > 1) finding.pillar = sourcePillarOf(finding.ruleId, reliabilityAnalyzer.pillar);
  }
  return findings;
}

/** What scanning programs on worker threads needs; a scan without it keeps every program on the main thread. */
interface ParallelScan {
  concurrency: ConcurrencySetting;
  workerSettings: ProgramWorkerSettings;
  environment: JobEnvironment;
}

function knownPillar(analyzer: SourceAnalyzer): PillarName | undefined {
  if (analyzer === performanceAnalyzers[0] || analyzer === reliabilityAnalyzer || analyzer === accessibilityAnalyzer)
    return analyzer.pillar;
  // `loadwise sec` and the shared pass each wrap the one security analyzer.
  return analyzer.pillar === 'security' ? analyzer.pillar : undefined;
}

// Programs move to worker threads only when a worker can rebuild everything the analyzers read: a known analyzer
// per pillar and a policy whose functions the recipe recreates.
function parallelScan({
  policy,
  analyzers = performanceAnalyzers,
  analyzerSkips,
}: SourceScanOptions): ParallelScan | undefined {
  const concurrency = configuredConcurrency();
  const policyRecipe = policyRecipeOf(policy);
  // Go still needs the program plan when it runs the source checkers one at a time.
  if (!policyRecipe || (concurrency === 'off' && !goEngineSelected())) return undefined;
  const pillars = analyzers.map(knownPillar);
  const portable = portablePolicy(policy, policyRecipe);
  if (!portable || pillars.some((pillar) => pillar === undefined)) return undefined;
  const reviewFixes = reviewFixesRequested();
  const separatesAnalyzerSkips = analyzerSkips !== undefined;
  return {
    concurrency,
    workerSettings: {
      pillars: pillars.filter((pillar) => pillar !== undefined),
      ...(policy && { policy: portable }),
      reviewFixes,
      separatesAnalyzerSkips,
      snapshot: currentSnapshot(),
      sqlParser: sqlParserLoaded(),
      watchesReads: watchesSourceReads(),
    },
    environment: { analyzers, policy, reviewFixes, separatesAnalyzerSkips },
  };
}

function supportsGoProgramPlanning(pillar: PillarName): boolean {
  return pillar === 'performance' || pillar === 'reliability' || pillar === 'accessibility';
}

function runPlannedPrograms(jobs: ProgramJob[], parallel: ParallelScan) {
  const { concurrency, workerSettings } = parallel;
  const useGo = goEngineSelected();
  if (useGo && workerSettings.pillars.every(supportsGoProgramPlanning))
    return runGoPrograms(jobs, concurrency, workerSettings);
  const sourceBytes = jobs.map((job) => job.sourceBytes);
  if (useGo) return runInGoEngine(jobs, goWorkerCount(concurrency, sourceBytes), workerSettings);
  const workers = workerCount(concurrency, sourceBytes);
  return workers ? runInWorkers(jobs, workers, workerSettings) : new Map();
}

function sourceBytes(filename: string, preRead: SourceScanOptions['preRead']): number {
  const text = preRead?.get(canonicalFileName(path.resolve(filename)));
  return text?.length ?? fs.statSync(filename, { throwIfNoEntry: false })?.size ?? 0;
}

function prepareSourceScan(options: SourceScanOptions) {
  const { files, project, ownership, preRead } = options;
  const parallel = parallelScan(options);
  const skippedFiles: SkippedFile[] = [];
  const componentScripts = new components.ComponentScripts(skippedFiles, canonicalFileName);
  const goFileStats = goEngineSelected() ? cacheFileStats() : undefined;
  // Filled before planning when a config is large enough for batch planning to read its inputs.
  const plannedTexts = goFileStats && !preRead ? new Map<string, string | undefined>() : undefined;
  const probes: HostProbes = {
    fileExists: goFileStats?.fileExists ?? cachePathTest(ts.sys.fileExists),
    directoryExists: cachePathTest(ts.sys.directoryExists),
    readFile: componentScripts.reader(cacheFileText(ts.sys.readFile, preRead ?? plannedTexts)),
  };
  const entries = files.length ? [] : scanEntries(project, ownership);
  // Each config parses once: root ownership reads every entry's roots before the visits do.
  const parsedConfigs = new Map<string, ParsedCommandLine | undefined>();
  function parseConfig(filename: string): ParsedCommandLine | undefined {
    if (parsedConfigs.has(filename)) return parsedConfigs.get(filename);
    const parsed = parseProjectConfig(filename, probes);
    parsedConfigs.set(filename, parsed);
    return parsed;
  }
  const analyzesRoot = entryRootOwners(
    entries,
    parseConfig,
    (file) => canonicalFileName(path.resolve(file)),
    probes.readFile,
  );
  return {
    parallel,
    skippedFiles,
    componentScripts,
    goFileStats,
    plannedTexts,
    probes,
    entries,
    parsedConfigs,
    parseConfig,
    analyzesRoot,
  };
}

const minimumRootsToPrewarm = 1024;

// Reuse only complete ownership plans. Single configs, references and parse failures keep their
// normal lazy visits, including the original diagnostic order.
async function analyzeCliSources(options: SourceScanOptions): Promise<ScanResult> {
  const plan = prepareSourceScan(options);
  const { goFileStats, plannedTexts, entries, parsedConfigs, parallel } = plan;
  if (goFileStats && !watchesSourceReads() && parallel?.workerSettings.pillars.every(supportsGoProgramPlanning)) {
    const roots = new Set<string>();
    for (const { config } of entries) {
      const parsed = parsedConfigs.get(config);
      if (!parsed || parsed.projectReferences?.length || parsed.errors.length) return runSourceScan(options, plan);
      for (const file of parsed.fileNames) roots.add(file);
    }
    if (roots.size >= minimumRootsToPrewarm) {
      await goFileStats.prewarm(roots);
      if (plannedTexts) await preReadSourceTexts(batchPlanningReads(entries, parsedConfigs, goFileStats), plannedTexts);
    }
  }
  return runSourceScan(options, plan);
}

// Batch planning reads the inputs of a config whose roots exceed the batch budget to find project-wide facts.
// Its roots are a superset of those inputs, and a text read here is the one the planner would read.
function* batchPlanningReads(
  entries: readonly ScanEntry[],
  parsedConfigs: ReadonlyMap<string, ParsedCommandLine | undefined>,
  stats: { sizeOf(filename: string): number },
): Generator<string> {
  const limit = batchSourceBytes();
  for (const { config } of entries) {
    const files = parsedConfigs.get(config)?.fileNames ?? [];
    let bytes = 0;
    for (const file of files) bytes += stats.sizeOf(file);
    if (bytes > limit) yield* files.filter(isSourceInput);
  }
}

// `project` is one config or an array of them. `onlyFiles` limits reportable roots while retaining configured declarations;
// imports still resolve through the config.
function analyzeSources(options: SourceScanOptions): ScanResult {
  return runSourceScan(options, prepareSourceScan(options));
}

type SourceScanPlan = ReturnType<typeof prepareSourceScan>;

function runSourceScan(options: SourceScanOptions, plan: SourceScanPlan): ScanResult {
  return withSourceScanInventories(() => withCallNameInventory(() => scanSources(options, plan)));
}

function scanSources(options: SourceScanOptions, plan: SourceScanPlan): ScanResult {
  const {
    project,
    files,
    standaloneFiles = [],
    standaloneScope,
    standaloneExcluded,
    analyzerSkips,
    policy,
    onlyFiles,
    analyzers,
    preRead,
    allowNoSourceFiles,
    programsOnly,
  } = options;
  const { parallel, skippedFiles, componentScripts, goFileStats, probes, entries, parseConfig, analyzesRoot } = plan;
  const findings: Finding[] = [];
  const scanned = new Set<string>();
  const configs = new Set<string>();
  const notedBases = new Set<string>();
  const notedRootFiles = new Set<string>();
  // Sources of folders whose config only references configs that are not generated yet.
  const unpreparedSources: string[] = [];
  // Folders scanned with a config that leaves JavaScript out.
  const scopesWithoutJs = new Map<string, LeftOutScope>();
  // Folders whose files no program may have analyzed, listed once the programs are done.
  const standaloneRoots = new Set(analyzers?.includes(reliabilityAnalyzer) ? standaloneScope : undefined);
  const referenceFindings = new Map<string, Finding>();
  const unresolvedPackages = new Set<string>();
  const findWorkspaceEntry = cacheWorkspaceEntries();
  let sharedLibs: SharedLibs | undefined;
  // Findings merge and schema tooling follow project references, not mere lib sharing.
  let usesReferences = false;
  const packagesByRoot = new Map<string, Map<string, string>>();
  const packagesByDirectory = new Map<string, Map<string, string>>();
  function workspaceFor(directory: string): Map<string, string> {
    const known = packagesByDirectory.get(directory);
    if (known) return known;
    const packages = workspacePackagesAround(directory, packagesByRoot);
    packagesByDirectory.set(directory, packages);
    return packages;
  }
  function commonWorkspace() {
    if (!entries.length) return;
    const first = workspaceFor(path.dirname(entries[0].config));
    if (entries.every((entry) => workspaceFor(path.dirname(entry.config)) === first)) return first;
  }
  // Several configs can include the same file, which must report once.
  const sharesFilesAcrossConfigs = [project].flat().length > 1;
  const mergesFindings = sharesFilesAcrossConfigs || entries.some(({ companion }) => companion);
  const schemaTooling = schemaToolingTracker(
    !files.length && !onlyFiles && !sharesFilesAcrossConfigs && analyzesSchemaTooling(analyzers),
    (file) => canonicalFileName(path.resolve(file)),
  );
  const batchedConfigs: BatchedConfig[] = [];
  const emails = emailPrograms();
  const findPackageDirectory = packageDirectoryFinder(probes.fileExists);
  const sizeOf = goFileStats?.sizeOf;

  // Every program re-parses the lib.*.d.ts files unless several configs share them.
  if (entries.length > 1 || sharesFilesAcrossConfigs) sharedLibs = createSharedLibs(docMode);

  // `analyzes` picks the roots to report on; the others still load for types.
  function scan(
    configRoots: string[],
    options: CompilerOptions,
    analyzes: (filename: string) => boolean = () => true,
    config?: string,
  ) {
    const { roots, inputs } = componentScripts.select(configRoots, analyzes, isSourceInput);
    if (!inputs.length) return;
    const settings = { ...withoutEmitOptions(options), ...analysisOptions };
    // A standalone sweep can cover multiple configs. Only use a shared package map if
    // every config belongs to that workspace.
    const workspacePackages = config ? workspaceFor(path.dirname(config)) : commonWorkspace();
    const allInputs = new Set(inputs);
    const { batches, retainedFacts } = config
      ? batchedInputs(roots, inputs, allInputs, config)
      : { batches: [inputs], retainedFacts: new Set<string>() };
    // The batches of one config read the same lib and package declarations.
    if (batches.length > 1) sharedLibs ??= createSharedLibs(docMode);
    for (const batch of batches) {
      const programRoots = batches.length > 1 ? batchRoots(roots, allInputs, new Set(batch), retainedFacts) : roots;
      const programInputs = config ? batch.filter((file) => analyzesRoot(config, file)) : batch;
      // Schema tooling needs every use of a function, which one batch cannot prove; its advisories stay normal,
      // but batched programs still record their uses so demotions from other configs are cleared.
      const schemaUsesReferences = usesReferences || batches.length > 1;
      const merges = usesReferences || mergesFindings || batches.length > 1;
      const recordsEmails = !onlyFiles && !files.length && analyzesSchemaTooling(analyzers);
      if (!parallel && goEngineSelected())
        throw new CliUsageError('--engine go requires supported analyzers and a policy loaded from settings.');
      if (parallel) {
        const { recordsFiles, enables } = schemaTooling.plan(schemaUsesReferences);
        pending.push({
          job: {
            index: plannedPrograms++,
            ...(config && { config }),
            roots: programRoots,
            inputs: programInputs,
            settings,
            workspacePackages,
            virtualScripts: virtualScriptsOf(programRoots),
            sharesLibs: sharedLibs !== undefined,
            recordsSchemaToolingFiles: recordsFiles,
            enablesSchemaTooling: enables,
            recordsEmails,
            sourceBytes: programRoots.reduce((total, root) => total + rootBytes(root), 0),
          },
          merges,
          skipOffset: skippedFiles.length,
        });
        // One at a time, each program's notes print where the main-thread scan prints them.
        if (parallel.concurrency === 'off') runPending();
        continue;
      }
      const program = ts.createProgram(
        programRoots,
        settings,
        createHost(settings, sharedLibs, probes, workspacePackages, findWorkspaceEntry),
      );
      schemaTooling.record(program, schemaUsesReferences);
      if (recordsEmails) emails.record(program);
      const { findings: programFindings } = scanProgram({
        program,
        inputs: programInputs,
        scanned,
        policy,
        unresolvedPackages,
        analyzers,
        skippedFiles,
        analyzerSkips,
      });
      for (const finding of programFindings) addFinding(finding, merges);
    }
  }

  function addFinding(finding: Finding, merges: boolean): void {
    if (!merges) {
      findings.push(finding);
      return;
    }
    const key = `${canonicalFileName(finding.file ?? '')}\0${finding.line}\0${finding.column}\0${finding.ruleId}\0${finding.message}`;
    mergeFinding(referenceFindings, key, finding);
  }

  // Programs planned for worker threads wait here until the plan needs their results: a companion config reports only
  // files the others left unscanned, and so does the final sweep.
  const pending: PendingProgram[] = [];
  let plannedPrograms = 0;
  let mainThreadCaches: ThreadCaches | undefined;
  const printedWorkerLines = new Set<string>();
  const mergeTargets: MergeTargets = {
    scanned,
    unresolvedPackages,
    skippedFiles,
    analyzerSkips,
    schemaTooling,
    emails,
    addFinding,
  };
  function rootBytes(root: string): number {
    return componentScripts.read(root)?.length ?? sizeOf?.(root) ?? sourceBytes(root, preRead);
  }
  function virtualScriptsOf(roots: readonly string[]): Array<[string, string]> {
    return roots.flatMap((root): Array<[string, string]> => {
      const script = componentScripts.read(root);
      return script === undefined ? [] : [[canonicalFileName(path.resolve(root)), script]];
    });
  }
  function scanOnMainThread(job: ProgramJob, environment: JobEnvironment) {
    mainThreadCaches ??= { ...createThreadCaches(), ...probes, findWorkspaceEntry };
    mainThreadCaches.sharedLibs ??= sharedLibs;
    return runProgramJob(job, environment, mainThreadCaches);
  }
  function runPending(): void {
    const programs = pending.splice(0);
    if (!parallel || !programs.length) return;
    const jobs = programs.map(({ job }) => job);
    const results = runPlannedPrograms(jobs, parallel);
    let inserted = 0;
    for (const program of programs) {
      const outcome = settleProgram(program.job, results.get(program.job.index), printedWorkerLines, (job) =>
        scanOnMainThread(job, parallel.environment),
      );
      traceOutcome(outcome, program.job);
      inserted += mergeOutcome(outcome, program, mergeTargets, inserted);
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
      sizeOf,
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
    const parsed = parseConfig(filename);
    if (!parsed) throw new Error('Unable to read project: ' + filename);
    const missingBases = uninstalledBaseConfigs(parsed);
    const compilerOptions = optionsWithFallbackJsx(parsed, missingBases.length > 0);
    // `checkJs` turns JavaScript on when `allowJs` is unset. A discovered config that lists no inputs because it
    // leaves the JavaScript out still has that JavaScript checked, so TS18003 waits for the final source count.
    const allowsJs = parsed.options.allowJs ?? parsed.options.checkJs;
    const configErrors = blockingConfigErrors(parsed, missingBases, { allowNoSourceFiles, allowsJs, explicit });
    if (configErrors.length) throw new Error(configErrors.map(diagnosticText).join('\n'));
    noteMissingBases(missingBases, notedBases, parsed, compilerOptions);
    const references = planReferences(
      (parsed.projectReferences ?? []).map((reference) => ts.resolveProjectReferencePath(reference)),
    );
    // With nothing of its own and nothing generated to delegate to, the folder is checked with standalone defaults.
    // Declarations such as an `env.d.ts` and files that do not exist yet leave it with nothing to analyze.
    const hasOwnSources = parsed.fileNames.some(
      (file) => (isSourceInput(file) || components.isComponentFile(file)) && probes.fileExists(file),
    );
    const checksFolder = references.unprepared.length > 0 && !references.followed.length && !hasOwnSources;
    if (references.unprepared.length) {
      console.error(unpreparedReferencesNote(filename, references.unprepared, checksFolder));
    }
    if (references.followed.length) {
      usesReferences = true;
      sharedLibs ??= createSharedLibs(docMode);
    }
    for (const reference of references.followed) {
      visitConfig({ config: resolveConfig(reference), scope, explicit });
    }
    const folder = { config: filename, scope, explicit, excludedRoots };
    if (checksFolder) unpreparedSources.push(...unpreparedFolderSources(folder, components.isComponentFile));
    recordJavaScriptBoundary(scopesWithoutJs, folder, { companion, allowsJs, checksFolder });
    // The companion jsconfig only adds what the tsconfig left out.
    const isNew = (filename: string) => !companion || !scanned.has(canonicalFileName(path.resolve(filename)));
    const rootFiles = existingRootFiles(filename, parsed.fileNames, probes.fileExists, notedRootFiles);
    if (!standaloneScope && analyzers?.includes(reliabilityAnalyzer)) {
      const sources = rootFiles.filter((file) => !components.isComponentFile(file));
      for (const folder of sweptFolders({ config: filename, scope, explicit, fileNames: sources })) {
        standaloneRoots.add(folder);
      }
    }
    // A companion reports only what the configs before it left unscanned.
    if (companion) runPending();
    scan(
      scopedProjectRoots(rootFiles, onlyFiles),
      compilerOptions,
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
  for (const entry of entries) visitConfig(entry);
  runPending();
  // A whole-workspace Go scan can share the Git listing across package fallbacks even without a reliability sweep.
  const goPillars = goEngineSelected() ? parallel?.workerSettings.pillars : undefined;
  const shareFallbackListing =
    standaloneScope?.length === 1 &&
    goPillars?.length === 1 &&
    (goPillars[0] === 'performance' || goPillars[0] === 'accessibility');
  const filesIn = sourceSweepFiles(scopesWithoutJs, shareFallbackListing ? new Set(standaloneScope) : standaloneRoots);
  if (programsOnly) {
    scopesWithoutJs.clear();
    standaloneRoots.clear();
    unpreparedSources.length = 0;
  }
  if (files.length) {
    const paths = files.map((filename: string) => {
      const exists = goFileStats?.fileExists(filename) ?? ts.sys.fileExists(filename);
      if (!exists || !isSourceInput(filename)) {
        throw sourceFileInputError(filename);
      }
      return path.resolve(filename);
    });
    scan(paths, standaloneOptions);
    runPending();
  } else {
    const isScanned = (filename: string) => scanned.has(canonicalFileName(filename));
    const leftOut = unscannedJavaScript(scopesWithoutJs, isScanned, onlyFiles, filesIn);
    const configless = standaloneFiles.filter(
      (filename) => !isScanned(filename) && (!onlyFiles || onlyFiles(filename)),
    );
    const swept = new Set([...leftOut.files, ...configless]);
    const unprepared = unpreparedSources.filter(
      (filename) => !isScanned(filename) && !swept.has(filename) && (!onlyFiles || onlyFiles(filename)),
    );
    scan([...leftOut.files, ...configless, ...unprepared], standaloneOptions);
    runPending();
    leftOut.note();
  }
  for (const note of missingPackageNotes(entries, workspaceFor, unresolvedPackages)) console.error(note);
  for (const finding of referenceFindings.values()) findings.push(finding);
  schemaTooling.clear(findings);
  emails.clear(findings);
  const standaloneCoverage = { checked: 0, skipped: 0, excluded: 0 };
  const firstStandaloneReliabilitySkip = skippedFiles.length;
  if (!files.length)
    findings.push(
      ...standaloneReliabilityFindings(analyzers, {
        roots: standaloneRoots,
        filesIn,
        isScanned: (file) => scanned.has(canonicalFileName(file)),
        skippedFiles,
        excludedFiles: standaloneExcluded,
        coverage: standaloneCoverage,
        onlyFiles,
      }),
    );
  noteFlowSkips(skippedFiles);
  const checkedFiles = scanned.size + componentScripts.size + standaloneCoverage.checked;
  if (!checkedFiles && !onlyFiles && !skippedFiles.length && !allowNoSourceFiles)
    throw new CliUsageError('No JavaScript or TypeScript source files to check.');
  if (analyzerSkips && skippedFiles.length > firstStandaloneReliabilitySkip)
    (analyzerSkips.standaloneReliability ??= []).push(...skippedFiles.splice(firstStandaloneReliabilitySkip));
  return {
    ...countsWithStandalone(scanned.size, standaloneCoverage),
    findings: findings.sort(compareFindings),
    ...(skippedFiles.length > 0 && { skippedFiles }),
    ...(batchedConfigs.length > 0 && { batchedConfigs }),
  };
}

export {
  analysisOptions,
  analyzeProgram,
  analyzeCliSources,
  analyzeSources,
  createHost,
  diagnosticText,
  scanProgram,
  preReadSources,
  resolveConfig,
  sourceFileInputError,
  performanceAnalyzers,
  reliabilityAnalyzer,
  reliabilityAnalyzers,
  accessibilityAnalyzer,
};
export type { HostProbes };
