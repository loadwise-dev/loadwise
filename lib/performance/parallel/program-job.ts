import path from 'node:path';
import ts from 'typescript';
import { createHost, scanProgram, type HostProbes } from '../projects.js';
import { cacheFileText, cachePathTest, canonicalFileName } from '../probe-caches.js';
import { cacheWorkspaceEntries, type WorkspaceEntryFinder } from '../workspace-sources.js';
import { createSharedLibs, type SharedLibs } from '../shared-libs.js';
import { withSourceScanInventories } from '../scan-inventories.js';
import { enableSchemaTooling, recordProgramFiles } from '../analysis/schema-tooling.js';
import { recordEmailUses } from '../frontend/static-email-render.js';
import { schemaInventory } from '../schema/context.js';
import { withCallNameInventory } from '../../shared/analysis/caller-name-inventory.js';
import { flowSkipCount } from '../../shared/reporting/flow-skips.js';
import { withReviewFixes } from '../../shared/fix/review-fix-mode.js';
import { takeTaintLimitNote, withTaintLimits, type TaintLimitKind } from '../../security/taint/limits.js';
import { takeModelUsage, type ModelUsage } from '../../security/project-model-warnings.js';
import type { CompilerOptions } from 'typescript';
import type { Finding, SkippedFile } from '../../shared/types.js';
import type { PerformancePolicy } from '../types/performance-policy.js';
import type { AnalyzerSkips } from '../types/program-scan.js';
import type { SourceAnalyzer } from '../types/source-analyzer.js';

const docMode = ts.JSDocParsingMode.ParseForTypeErrors;

/** One program of a checker's scan, planned on the main thread in serial order and built wherever it runs. */
interface ProgramJob {
  /** The program's place in the serial scan, which is the order its effects merge in. */
  index: number;
  /** The config the settings were read from, which the Go engine parses itself; absent for the config-less sweep. */
  config?: string;
  roots: string[];
  /** The roots the scan reports on. */
  inputs: string[];
  /** Compiler settings as the serial scan spreads them, which leaves out the config's syntax tree. */
  settings: CompilerOptions;
  workspacePackages?: ReadonlyMap<string, string>;
  /** Vue and Svelte script blocks among the roots, by canonical virtual path. */
  virtualScripts: ReadonlyArray<readonly [string, string]>;
  sharesLibs: boolean;
  recordsSchemaToolingFiles: boolean;
  enablesSchemaTooling: boolean;
  recordsEmails: boolean;
  /** Root source text, for largest-first scheduling. */
  sourceBytes: number;
}

/** Everything a program's scan changes outside its findings, so the main thread can apply it in serial order. */
interface ProgramOutcome {
  index: number;
  findings: Finding[];
  scanned: string[];
  unresolvedPackages: string[];
  skippedFiles: SkippedFile[];
  flowSkips: number;
  analyzerSkips: AnalyzerSkips;
  schemaUses: Array<[string, Array<[string, number]>]>;
  emailRoutes: Array<[string, string | undefined]>;
  toolingFunctions: Array<[string, string[]]>;
  taintTotals?: Record<TaintLimitKind, number>;
  /** What the program showed about each declared security model, for the one set of warnings at exit. */
  modelUsage: ModelUsage;
}

/** What stays the same for every program a thread scans. */
interface JobEnvironment {
  analyzers: SourceAnalyzer[];
  policy?: PerformancePolicy;
  reviewFixes: boolean;
  separatesAnalyzerSkips: boolean;
}

/** One thread's caches, shared by the programs it scans as the main thread shares them. */
interface ThreadCaches {
  fileExists: (filename: string) => boolean;
  directoryExists: (directory: string) => boolean;
  readFile: (filename: string) => string | undefined;
  findWorkspaceEntry: WorkspaceEntryFinder;
  sharedLibs?: SharedLibs;
}

function createThreadCaches(): ThreadCaches {
  return {
    fileExists: cachePathTest(ts.sys.fileExists),
    directoryExists: cachePathTest(ts.sys.directoryExists),
    readFile: cacheFileText(ts.sys.readFile, undefined),
    findWorkspaceEntry: cacheWorkspaceEntries(),
  };
}

const resolveKey = (file: string) => canonicalFileName(path.resolve(file));

function jobProbes(job: ProgramJob, caches: ThreadCaches): HostProbes {
  const virtualScripts = new Map(job.virtualScripts);
  return {
    fileExists: caches.fileExists,
    directoryExists: caches.directoryExists,
    readFile: (filename) => virtualScripts.get(resolveKey(filename)) ?? caches.readFile(filename),
  };
}

function scanJob(job: ProgramJob, environment: JobEnvironment, caches: ThreadCaches): ProgramOutcome {
  const probes = jobProbes(job, caches);
  const { settings } = job;
  if (job.sharesLibs) caches.sharedLibs ??= createSharedLibs(docMode);
  const program = ts.createProgram(
    job.roots,
    settings,
    createHost(
      settings,
      job.sharesLibs ? caches.sharedLibs : undefined,
      probes,
      job.workspacePackages,
      caches.findWorkspaceEntry,
    ),
  );
  const schemaUses = new Map<string, Map<string, number>>();
  if (job.recordsSchemaToolingFiles) recordProgramFiles(program, schemaUses, resolveKey);
  if (job.enablesSchemaTooling) enableSchemaTooling(program);
  const emailRoutes: Array<[string, string | undefined]> = [];
  if (job.recordsEmails) recordEmailUses(program, (file, route) => emailRoutes.push([file, route]));
  const scanned = new Set<string>();
  const unresolvedPackages = new Set<string>();
  const skippedFiles: SkippedFile[] = [];
  const analyzerSkips: AnalyzerSkips = {};
  const { findings } = scanProgram({
    program,
    inputs: job.inputs,
    scanned,
    policy: environment.policy,
    unresolvedPackages,
    analyzers: environment.analyzers,
    skippedFiles,
    analyzerSkips: environment.separatesAnalyzerSkips ? analyzerSkips : undefined,
  });
  const toolingFunctions = [...(schemaInventory()?.toolingFunctions ?? [])].map(([file, names]): [string, string[]] => [
    file,
    [...names],
  ]);
  const taintTotals = takeTaintLimitNote()?.coverage;
  return {
    index: job.index,
    findings,
    scanned: [...scanned],
    unresolvedPackages: [...unresolvedPackages],
    skippedFiles,
    flowSkips: flowSkipCount(skippedFiles),
    analyzerSkips,
    schemaUses: [...schemaUses].map(([file, counts]) => [file, [...counts]]),
    emailRoutes,
    toolingFunctions,
    modelUsage: takeModelUsage(),
    ...(taintTotals && {
      taintTotals: {
        callDepth: taintTotals.callDepth,
        helperSize: taintTotals.helperSize,
        callSiteCap: taintTotals.callSiteCap,
      },
    }),
  };
}

/**
 * Scans one program in isolation: fresh scan inventories and taint limits, and fresh lists for everything the scan
 * records, all returned so the main thread can merge them in serial order.
 */
function runProgramJob(job: ProgramJob, environment: JobEnvironment, caches: ThreadCaches): ProgramOutcome {
  return withReviewFixes(environment.reviewFixes, () =>
    withTaintLimits(() =>
      withSourceScanInventories(() => withCallNameInventory(() => scanJob(job, environment, caches))),
    ),
  );
}

export { createThreadCaches, runProgramJob };
export type { JobEnvironment, ProgramJob, ProgramOutcome, ThreadCaches };
