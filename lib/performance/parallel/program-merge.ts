import { schemaInventory } from '../schema/context.js';
import { addTaintLimitTotals } from '../../security/taint/limits.js';
import { addModelUsage } from '../../security/project-model-warnings.js';
import { addFlowSkips } from '../../shared/reporting/flow-skips.js';
import { isSkippedFileRecorded } from '../../shared/reporting/coverage-notes.js';
import { noteFoldersListed, noteSourcesRead } from '../../shared/analysis/scan-cache-sources.js';
import type { Finding, SkippedFile } from '../../shared/types.js';
import type { AnalyzerSkips } from '../types/program-scan.js';
import type { ProgramJob, ProgramOutcome } from './program-job.js';
import type { JobResult } from './program-pool.js';
import type { ProgramReply } from './program-messages.js';
import { attachPlans } from './finding-plans.js';

/** A planned program waiting for a thread, with what the serial scan would have known when it reached it. */
interface PendingProgram {
  job: ProgramJob;
  /** Whether its findings merge by location with other programs' findings. */
  merges: boolean;
  /** How many files the scan had skipped when it planned the program; its own skips go after those. */
  skipOffset: number;
}

/** The scan state a program's outcome lands in. */
interface MergeTargets {
  scanned: Set<string>;
  unresolvedPackages: Set<string>;
  skippedFiles: SkippedFile[];
  analyzerSkips?: AnalyzerSkips;
  schemaTooling: { addUses(uses: ProgramOutcome['schemaUses']): void };
  emails: { addRoutes(routes: ProgramOutcome['emailRoutes']): void };
  addFinding(finding: Finding, merges: boolean): void;
}

const analyzerSkipLists = new Set<string>([
  'performance',
  'reliability',
  'maintainability',
  'security',
  'accessibility',
  'standaloneReliability',
]);

function isAnalyzerSkipList(key: string): key is keyof AnalyzerSkips {
  return analyzerSkipLists.has(key);
}

function unrecorded(list: SkippedFile[], entries: readonly SkippedFile[]): SkippedFile[] {
  return entries.filter((entry) => !isSkippedFileRecorded(list, entry));
}

/**
 * Applies one program's outcome as the serial scan would have, and returns how many skipped files it added before the
 * main thread's own, which later programs' offsets move by.
 */
function mergeOutcome(
  outcome: ProgramOutcome,
  { merges, skipOffset }: PendingProgram,
  targets: MergeTargets,
  insertedBefore: number,
): number {
  for (const file of outcome.scanned) targets.scanned.add(file);
  for (const name of outcome.unresolvedPackages) targets.unresolvedPackages.add(name);
  const skipped = unrecorded(targets.skippedFiles, outcome.skippedFiles);
  targets.skippedFiles.splice(skipOffset + insertedBefore, 0, ...skipped);
  addFlowSkips(targets.skippedFiles, outcome.flowSkips);
  for (const [pillar, entries] of Object.entries(outcome.analyzerSkips)) {
    if (!targets.analyzerSkips || !isAnalyzerSkipList(pillar) || !entries) continue;
    const list = (targets.analyzerSkips[pillar] ??= []);
    list.push(...unrecorded(list, entries));
  }
  targets.schemaTooling.addUses(outcome.schemaUses);
  targets.emails.addRoutes(outcome.emailRoutes);
  const toolingFunctions = schemaInventory()?.toolingFunctions;
  for (const [file, names] of toolingFunctions ? outcome.toolingFunctions : []) {
    const known = toolingFunctions?.get(file) ?? new Set<string>();
    for (const name of names) known.add(name);
    toolingFunctions?.set(file, known);
  }
  if (outcome.taintTotals) addTaintLimitTotals(outcome.taintTotals);
  addModelUsage(outcome.modelUsage);
  for (const finding of outcome.findings) targets.addFinding(finding, merges);
  return skipped.length;
}

/** Prints a worker's notes once each and lets the scan cache see the files it read. */
function replayThreadOutput(reply: ProgramReply, printed: Set<string>): void {
  for (const line of reply.stderr) {
    if (printed.has(line)) continue;
    printed.add(line);
    console.error(line);
  }
  if (reply.kind !== 'outcome') return;
  noteSourcesRead(reply.reads);
  noteFoldersListed(reply.listings);
}

/**
 * The outcome of a planned program: the worker's, the worker's error rethrown as the serial scan would have thrown
 * it, or the main thread's own scan when no worker finished it.
 */
function settleProgram(
  job: ProgramJob,
  result: JobResult | undefined,
  printed: Set<string>,
  scanHere: (job: ProgramJob) => ProgramOutcome,
): ProgramOutcome {
  if (result?.kind === 'outcome') {
    replayThreadOutput(result, printed);
    attachPlans(result.outcome.findings, result.plans);
    return result.outcome;
  }
  // A retried program prints its notes again on this thread.
  if (result?.kind === 'error' && !result.retryOnMainThread) {
    replayThreadOutput(result, printed);
    throw new Error(result.message);
  }
  if (result?.kind === 'lost') console.error(`Note: scanned a program on the main thread because ${result.reason}.`);
  return scanHere(job);
}

export { mergeOutcome, settleProgram };
export type { MergeTargets, PendingProgram };
