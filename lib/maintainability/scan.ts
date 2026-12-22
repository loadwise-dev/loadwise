import os from 'node:os';
import path from 'node:path';
import ts from 'typescript';
import { Worker } from 'node:worker_threads';
import { goEngineSelected } from '../performance/engine/go-engine.js';
import { scanInGo } from './engine-scan.js';
import { createMissingBaseReporter, createResolver } from './cli/inputs.js';
import { listFiles } from '../shared/system/project-files.js';
import { createDuplicateIndex } from './quality/duplicates.js';
import { archivedCopies, createSourceGroups, sourceContext } from './analysis/snapshot-context.js';
import { exerciseSnapshot } from './analysis/exercise-snapshot.js';
import { checkGraph } from './architecture/architecture.js';
import { createEntryPoints } from './entry-points/entry-points.js';
import { checkUnusedModules } from './unused/unused-modules.js';
import { checkUnusedDependencies } from './unused/unused-dependencies.js';
import { collectModuleUsage } from './unused/module-usage.js';
import { checkPlacement } from './architecture/layout.js';
import { nonJsLanguages, analyzePolyglot } from './polyglot.js';
import { defaultLimits } from './quality/limits.js';
import { readSourceFiles, analyzeSource } from './analysis/analyze-source.js';
import { openFactsCache } from './analysis/file-facts-cache.js';
import { checkTsconfigStrictness } from './quality/tsconfig-strict.js';
import { identifierIndexOf, isPrivateManifest } from './analysis/source-facts.js';
import { noteFlowSkips, recordUnparsedFile } from '../shared/reporting/flow-skips.js';
import { CliUsageError } from '../shared/system/sentry.js';
import type { Finding, SkippedFile } from '../shared/types.js';
import type { ExerciseEvidence } from './analysis/exercise-source-context.js';
import type { ModuleEdge } from './types/module-graph.js';
import type { ModuleUsage } from './types/module-usage.js';
import type { MaintainabilityPolicy } from './types/policy.js';
import type { PolyglotAnalysis } from './types/polyglot-scan.js';
import type { PreviewScan, ScanOptions, SourceCoverage, SourceCoverageInput, SourceScan } from './types/scan-report.js';
import type { BatchReply, BatchRequest, ScanWorkerData } from './types/scan-worker.js';
import type { AnalysisOptions, CachedFileFacts, SourceAnalysis, UnparsedError } from './types/source-analysis.js';
import type { SourceFacts } from './types/source-facts.js';

// Starting a thread and loading TypeScript in it costs more than analysing a small project.
const PARALLEL_FROM_FILES = 600;
const MAXIMUM_WORKERS = 8;
const WORKER_LIMIT_VARIABLE = 'LOADWISE_MAINT_WORKERS';
const BATCH_SIZE = 16;

type ScanAnalysisOptions = AnalysisOptions &
  Pick<MaintainabilityPolicy, 'limitsFor'> & {
    cachedFactsFor?: (file: string) => CachedFileFacts | undefined;
    reportMissingBase: ReturnType<typeof createMissingBaseReporter>;
  };

// Resolve per-file settings on the main thread; only data crosses the worker boundary.

async function analyzeInParallel(
  root: string,
  jsFiles: readonly string[],
  workerCount: number,
  analysisOptions: ScanAnalysisOptions,
): Promise<SourceAnalysis[]> {
  const { limitsFor, cachedFactsFor, reportMissingBase, ...workerOptions } = analysisOptions;
  const results = Array.from<SourceAnalysis>({ length: jsFiles.length });
  let next = 0;
  const workers: Worker[] = [];
  function drive(worker: Worker): Promise<void> {
    return new Promise<void>((resolve, reject) => {
      function dispatch(): void {
        if (next >= jsFiles.length) return resolve();
        const first = next;
        const end = Math.min(jsFiles.length, first + BATCH_SIZE);
        try {
          const files = jsFiles.slice(first, end);
          const request: BatchRequest = {
            batch: first,
            files,
            limits: limitsFor && files.map(limitsFor),
            cachedFacts: cachedFactsFor && files.map(cachedFactsFor),
          };
          worker.postMessage(request);
          next = end;
        } catch (error) {
          reject(error);
        }
      }
      worker.on('message', ({ batch, results: batchResults, missingBases }: BatchReply) => {
        missingBases?.forEach(reportMissingBase);
        batchResults.forEach((result, offset) => (results[batch + offset] = result));
        dispatch();
      });
      worker.on('error', reject);
      worker.on('exit', (code: number) => reject(new Error('Analysis worker stopped with exit code ' + code)));
      dispatch();
    });
  }
  try {
    // Each resolver needs the project inventory, so avoid copying it into idle workers.
    const activeWorkers = Math.min(workerCount, Math.ceil(jsFiles.length / BATCH_SIZE));
    for (let index = 0; index < activeWorkers; index += 1) {
      const workerData: ScanWorkerData = { root, jsFiles, analysisOptions: workerOptions };
      // The CLI's unbundled scanner and the editor's checker bundle are both one directory below lib/.
      workers.push(new Worker(new URL('../maintainability/scan-worker.js', import.meta.url), { workerData }));
    }
    await Promise.all(workers.map(drive));
  } finally {
    await Promise.all(workers.map((worker) => worker.terminate()));
  }
  return results;
}

// An unreadable file stops the scan immediately; an unparsable one comes back with parseErrors for
// the caller to skip.
async function analyzeSequentially(
  root: string,
  jsFiles: readonly string[],
  analysisOptions: ScanAnalysisOptions,
): Promise<SourceAnalysis[]> {
  const resolve = createResolver(root, jsFiles, [], analysisOptions.reportMissingBase);
  const entries = await readSourceFiles(root, jsFiles);
  return jsFiles.map((file, index) =>
    analyzeSource(root, file, entries[index].text, resolve, {
      ...analysisOptions,
      limits: analysisOptions.limitsFor?.(file) ?? analysisOptions.limits,
      disk: entries[index],
      cachedFacts: analysisOptions.cachedFactsFor?.(file),
    }),
  );
}

function readWorkerLimit(): number {
  const configuredLimit = process.env[WORKER_LIMIT_VARIABLE];
  const workerLimit = configuredLimit ? Number(configuredLimit) : MAXIMUM_WORKERS;
  if (!Number.isSafeInteger(workerLimit) || workerLimit < 1) {
    throw new CliUsageError(`${WORKER_LIMIT_VARIABLE} must be a positive integer.`);
  }
  return Math.max(1, Math.min(workerLimit, MAXIMUM_WORKERS, os.availableParallelism() - 1));
}

async function analyzeFiles(
  root: string,
  jsFiles: readonly string[],
  parallelFrom: number,
  analysisOptions: ScanAnalysisOptions,
): Promise<SourceAnalysis[]> {
  const workerCount = readWorkerLimit();
  return jsFiles.length >= parallelFrom && workerCount > 1
    ? analyzeInParallel(root, jsFiles, workerCount, analysisOptions)
    : analyzeSequentially(root, jsFiles, analysisOptions);
}

// parseError reads "file:line:column message"; the skipped file is listed once so the run can no
// longer look like a pass.
function reportUnparsable(root: string, skippedFiles: SkippedFile[], file: string, errors: UnparsedError[]): void {
  recordUnparsedFile(skippedFiles, path.join(root, file), errors, (index) => {
    const { parseError } = errors[index];
    const reason = parseError.slice(file.length + 1);
    return { skipped: { file, reason }, note: `${parseError} Skipped that file, which does not parse.` };
  });
}

function isAnalyzableSource(file: string): boolean {
  return /\.[cm]?[jt]sx?$/i.test(file) && !/\.d\.[cm]?ts$/i.test(file);
}

function isOtherSource(file: string): boolean {
  return Object.hasOwn(nonJsLanguages, path.extname(file).toLowerCase());
}

function sourceCoverage({
  inventory,
  jsFiles,
  otherSources,
  edges,
  placementRuleCount,
  inScope,
}: SourceCoverageInput): SourceCoverage {
  const discoveredFiles = inScope ? inventory.filter(inScope).length : inventory.length;
  const scripts = inScope ? jsFiles.filter(inScope) : jsFiles;
  const other = inScope ? otherSources.filter(inScope) : otherSources;
  const languageCounts: Record<string, number> = {};
  for (const file of scripts) {
    const language = /\.[cm]?tsx?$/i.test(file) ? 'TypeScript' : 'JavaScript';
    languageCounts[language] = (languageCounts[language] ?? 0) + 1;
  }
  for (const file of other) {
    const language = nonJsLanguages[path.extname(file).toLowerCase()];
    languageCounts[language] = (languageCounts[language] ?? 0) + 1;
  }
  return {
    discoveredFiles,
    scannedFiles: scripts.length + other.length,
    dependencyFiles: scripts.length,
    placementFiles: placementRuleCount ? discoveredFiles : 0,
    resolvedInternalEdges: inScope ? edges.filter((edge) => inScope(edge.from)).length : edges.length,
    languageCounts,
  };
}

// Declaration files are not analysed or reported, but what they import is still used.
async function declarationUsages(
  root: string,
  inventory: readonly string[],
  jsFiles: readonly string[],
  identifierIndex: Map<string, string> | undefined,
  reportMissingBase: ScanAnalysisOptions['reportMissingBase'],
): Promise<ModuleUsage[]> {
  const declarations = inventory.filter((file) => /\.d\.[cm]?ts$/i.test(file));
  if (!declarations.length) return [];
  const resolve = createResolver(root, new Set(jsFiles), declarations, reportMissingBase);
  const entries = await readSourceFiles(root, declarations);
  return declarations.flatMap((file, index) => {
    const { text, utf16 } = entries[index];
    if (text === undefined) return [];
    if (identifierIndex && !utf16) identifierIndex.set(file, identifierIndexOf(text));
    const source = ts.createSourceFile(path.join(root, file), text, ts.ScriptTarget.Latest, true);
    return [collectModuleUsage(source, file, resolve)];
  });
}

function attachContextualReasons(
  root: string,
  findings: Finding[],
  snapshots: ReadonlySet<string>,
  generated: ReadonlySet<string>,
  bundles: ReadonlySet<string>,
): void {
  for (const finding of findings) {
    const reason = finding.contextualReason || sourceContext(finding, snapshots, generated, root, bundles);
    if (reason) finding.contextualReason = reason;
  }
}

// The index serves private-method fixes, which only look outside a file when the package is
// private.
function createIdentifierIndex(root: string, wanted: boolean | undefined): Map<string, string> | undefined {
  return wanted && isPrivateManifest(path.join(root, 'package.json')) ? new Map<string, string>() : undefined;
}

function reportUnparsablePolyglot(
  root: string,
  skippedFiles: SkippedFile[],
  polyglot: Pick<PolyglotAnalysis, 'unparsable'>,
): void {
  for (const { file, parseError } of polyglot.unparsable) reportUnparsable(root, skippedFiles, file, [{ parseError }]);
}

async function analyzeWithPolyglot(
  root: string,
  jsFiles: readonly string[],
  otherSources: readonly string[],
  parallelFrom: number,
  options: ScanAnalysisOptions,
): Promise<{ analyses: SourceAnalysis[]; polyglot: PolyglotAnalysis }> {
  const polyglotPromise = analyzePolyglot({
    root,
    files: otherSources,
    parameterLimit: (file) => (options.limitsFor?.(file) ?? options.limits ?? defaultLimits).longParameterCount,
  });
  // Observe both rejections immediately, but let worker cleanup finish before propagating either error.
  const [analyses, polyglot] = await Promise.allSettled([
    analyzeFiles(root, jsFiles, parallelFrom, options),
    polyglotPromise,
  ]);
  if (analyses.status === 'rejected') throw analyses.reason;
  if (polyglot.status === 'rejected') throw polyglot.reason;
  return { analyses: analyses.value, polyglot: polyglot.value };
}

function detectIgnoredAllSources(
  root: string,
  policy: MaintainabilityPolicy,
  jsFiles: readonly string[],
  otherSources: readonly string[],
): boolean {
  if (jsFiles.length || otherSources.length || policy.placement.length) return false;
  const ignoredAllSources =
    Boolean(policy.isIgnored) &&
    listFiles(root, policy.exclude).some((file) => isAnalyzableSource(file) || isOtherSource(file));
  if (ignoredAllSources) return true;
  throw new Error(
    'No supported source files or placement rules in this directory. Use --graph for a dependency graph from another language.',
  );
}

function completeRootScope(
  skippedLink: boolean,
  inScope: ScanOptions['inScope'],
  policy: MaintainabilityPolicy,
): boolean {
  return !skippedLink && !inScope && !policy.isIgnored && !policy.exclude.length;
}

async function applyExerciseContext(
  findings: Finding[],
  evidence: ExerciseEvidence,
  snapshotIsCurrent?: () => boolean,
): Promise<void> {
  if (!snapshotIsCurrent) return;
  if (!findings.some(({ ruleId, contextualReason }) => ruleId === 'duplicate-implementation' && !contextualReason))
    return;
  const { contextualizeExerciseDuplicates } = await import('./analysis/exercise-source-context.js');
  contextualizeExerciseDuplicates(findings, evidence, snapshotIsCurrent);
}

function scan(root: string, policy: MaintainabilityPolicy, options: ScanOptions = {}): Promise<SourceScan> {
  return scanSources(root, policy, options, false);
}

async function scanSources(
  root: string,
  policy: MaintainabilityPolicy,
  { parallelFrom = PARALLEL_FROM_FILES, inScope, indexIdentifiers }: ScanOptions,
  previewIdentifiers: boolean,
): Promise<PreviewScan> {
  if (goEngineSelected()) {
    const options = { inScope, indexIdentifiers, previewIdentifiers, parallelFrom, workerLimit: readWorkerLimit() };
    return scanInGo(root, policy, options, isAnalyzableSource, isOtherSource);
  }
  const skippedFiles: SkippedFile[] = [];
  const coverage = { skippedLink: false, skippedFiles };
  const inventory = listFiles(root, policy.exclude, policy.isIgnored, undefined, coverage);
  const completeScope = !skippedFiles.length && completeRootScope(coverage.skippedLink, inScope, policy);
  const snapshotIsCurrent = exerciseSnapshot(root, inventory, completeScope);
  const jsFiles = inventory.filter(isAnalyzableSource);
  const otherSources = inventory.filter(isOtherSource);
  const ignoredAllSources = detectIgnoredAllSources(root, policy, jsFiles, otherSources);
  const duplicates = createDuplicateIndex();
  const edges: ModuleEdge[] = [];
  const constEnums = new Map<string, string[]>();
  const usages: ModuleUsage[] = [];
  const findings: Finding[] = checkPlacement(inventory, policy.placement);
  const groups = createSourceGroups();
  const identifierIndex = createIdentifierIndex(root, indexIdentifiers);
  const fileFacts = new Map<string, SourceFacts>();
  const factsCache = openFactsCache(root, jsFiles);
  const freshFacts = new Map<string, CachedFileFacts>();
  const reportMissingBase = createMissingBaseReporter();
  const { analyses, polyglot } = await analyzeWithPolyglot(root, jsFiles, otherSources, parallelFrom, {
    reportMissingBase,
    dataAccess: policy.dataAccess,
    declarativeRules: policy.declarativeRules,
    limits: policy.limits,
    limitsFor: policy.limitsFor,
    indexIdentifiers: identifierIndex !== undefined,
    cacheEnvironment: factsCache?.environment,
    cachedFactsFor: factsCache && ((file) => factsCache.lookup(file)),
  });
  for (const [index, file] of jsFiles.entries()) {
    const analysis = analyses[index];
    if (analysis.failure !== undefined) throw new Error(analysis.failure);
    fileFacts.set(file, analysis.facts);
    if (identifierIndex && analysis.facts.identifierIndex !== undefined)
      identifierIndex.set(file, analysis.facts.identifierIndex);
    if (analysis.parseErrors !== undefined) {
      reportUnparsable(root, skippedFiles, file, analysis.parseErrors);
      constEnums.set(file, []);
      usages.push(analysis.usage);
      continue;
    }
    if (analysis.freshFacts) freshFacts.set(file, analysis.freshFacts);
    groups.record(file, analysis);
    duplicates.addExtracted(file, analysis.duplicates);
    for (const finding of analysis.findings) findings.push(finding);
    for (const edge of analysis.edges) edges.push(edge);
    constEnums.set(file, analysis.constEnums);
    usages.push(analysis.usage);
  }
  factsCache?.save(jsFiles, freshFacts);
  for (const finding of polyglot.findings) findings.push(finding);
  for (const finding of checkTsconfigStrictness(root, inventory)) findings.push(finding);
  reportUnparsablePolyglot(root, skippedFiles, polyglot);
  noteFlowSkips(skippedFiles);
  for (const finding of duplicates.findings()) findings.push(finding);
  for (const finding of checkGraph({ files: jsFiles, edges, boundaries: policy.boundaries, constEnums }))
    findings.push(finding);
  const entryPoints = createEntryPoints(root, inventory, jsFiles, fileFacts);
  const declarations = await declarationUsages(root, inventory, jsFiles, identifierIndex, reportMissingBase);
  await applyExerciseContext(
    findings,
    {
      root,
      inventory,
      sourceFiles: jsFiles,
      facts: fileFacts,
      usages,
      declarations,
      entryPoints,
      skipped: skippedFiles,
    },
    snapshotIsCurrent,
  );
  if (completeScope && jsFiles.length && !skippedFiles.length)
    findings.push(...checkUnusedDependencies(root, { inventory, usages, declarations }));
  for (const finding of checkUnusedModules({
    files: jsFiles,
    usages,
    declarations,
    ...entryPoints,
  }))
    findings.push(finding);
  const snapshots = archivedCopies([...jsFiles, ...otherSources]);
  attachContextualReasons(root, findings, snapshots, groups.generated, groups.bundles);
  return {
    mode: 'source',
    ...sourceCoverage({
      inventory,
      jsFiles,
      otherSources,
      edges,
      placementRuleCount: policy.placement.length,
      inScope,
    }),
    findings,
    ...(skippedFiles.length && { skippedFiles }),
    ...(ignoredAllSources && { ignoredAllSources }),
    ...(identifierIndex && { identifierIndex }),
  };
}

export {
  scan,
  scanSources,
  isAnalyzableSource,
  isOtherSource,
  reportUnparsable,
  reportUnparsablePolyglot,
  sourceCoverage,
  PARALLEL_FROM_FILES,
};
