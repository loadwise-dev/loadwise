import path from 'node:path';
import { compareFindings } from '../analysis/source-inputs.js';
import { canonicalFileName } from '../probe-caches.js';
import { goWorkerCount, machineResources, type ConcurrencySetting } from '../../shared/system/concurrency.js';
import { runInGoEngine } from './go-engine.js';
import type { ProgramJob, ProgramOutcome } from '../parallel/program-job.js';
import type { ProgramWorkerSettings } from '../parallel/program-messages.js';
import type { JobResult } from '../parallel/program-pool.js';

// Each part shares parsed files but creates a separate compiler program and checker. Very small
// slices spend more time rebuilding the program than running the rules.
const minimumPartFiles = 256;
const maximumParts = 4;

function planGoPrograms(
  jobs: readonly ProgramJob[],
  setting: ConcurrencySetting,
  settings: ProgramWorkerSettings,
  resources = machineResources(),
) {
  const budgetByConfig = new Map<string, number>();
  for (const job of jobs) {
    // A small final batch may import most of the same files as the largest batch of its config.
    if (job.config) budgetByConfig.set(job.config, Math.max(budgetByConfig.get(job.config) ?? 0, job.sourceBytes));
  }
  const cost = (job: ProgramJob) => (job.config && budgetByConfig.get(job.config)) || job.sourceBytes;
  const eligible =
    settings.pillars.includes('performance') &&
    settings.pillars.every(
      (pillar) => pillar === 'performance' || pillar === 'reliability' || pillar === 'accessibility',
    );
  const slots = eligible
    ? goWorkerCount(
        setting,
        jobs.length === 1 ? Array<number>(maximumParts).fill(cost(jobs[0])) : jobs.map(cost),
        resources,
      )
    : 1;
  const total = jobs.reduce((count, job) => count + job.inputs.length, 0);
  const target = Math.max(minimumPartFiles, Math.ceil(total / slots));
  const parts = new Map<number, ProgramJob[]>();
  const planned: ProgramJob[] = [];
  let nextIndex = jobs.reduce((next, job) => Math.max(next, job.index + 1), 0);
  for (const job of jobs) {
    const count = Math.min(
      maximumParts,
      Math.floor(job.inputs.length / minimumPartFiles),
      Math.round(job.inputs.length / target),
    );
    // A standalone program's sibling lookup can depend on the first file it encounters. A virtual
    // script can also share one reporting location with another block of the same component.
    if (
      count < 2 ||
      !job.config ||
      job.virtualScripts.length ||
      new Set(job.inputs.map((file) => canonicalFileName(path.resolve(file)))).size !== job.inputs.length
    ) {
      planned.push(job);
      continue;
    }
    const pieces: ProgramJob[] = [];
    for (let part = 0; part < count; part++) {
      const start = Math.floor((part * job.inputs.length) / count);
      const end = Math.floor(((part + 1) * job.inputs.length) / count);
      pieces.push({
        ...job,
        index: nextIndex++,
        inputs: job.inputs.slice(start, end),
        recordsEmails: part === 0 && job.recordsEmails,
        recordsSchemaToolingFiles: part === 0 && job.recordsSchemaToolingFiles,
      });
    }
    planned.push(...pieces);
    parts.set(job.index, pieces);
  }
  const workers = goWorkerCount(setting, planned.map(cost), resources);
  if (workers === 1 && parts.size) {
    // Two copies of the largest program might exceed the budget even if a smaller sibling fits.
    return { jobs, parts: new Map<number, ProgramJob[]>(), workers: goWorkerCount(setting, jobs.map(cost), resources) };
  }
  return { jobs: planned, parts, workers };
}

function joinParts(index: number, parts: readonly ProgramJob[], results: ReadonlyMap<number, JobResult>): JobResult {
  const outcomes: ProgramOutcome[] = [];
  const stderr: string[] = [];
  const analyzerSkips: ProgramOutcome['analyzerSkips'] = {};
  for (const part of parts) {
    const result = results.get(part.index);
    if (!result || result.kind === 'lost')
      return {
        kind: 'error',
        index,
        message: 'The Go engine returned no result for this program.',
        stderr,
        retryOnMainThread: false,
      };
    stderr.push(...result.stderr);
    if (result.kind === 'error') return { ...result, index, stderr };
    outcomes.push(result.outcome);
    for (const key of ['performance', 'reliability', 'accessibility'] as const) {
      const skipped = result.outcome.analyzerSkips[key];
      if (skipped) (analyzerSkips[key] ??= []).push(...skipped);
    }
  }
  // Go's adapter has already attached the plans and processed each file's notes before the next
  // part. Reads are observed once for the whole request. A stable sort keeps ties in input order.
  return {
    kind: 'outcome',
    stderr,
    reads: [],
    listings: [],
    plans: [],
    outcome: {
      index,
      findings: outcomes.flatMap((outcome) => outcome.findings).sort(compareFindings),
      scanned: outcomes.flatMap((outcome) => outcome.scanned),
      unresolvedPackages: [...new Set(outcomes.flatMap((outcome) => outcome.unresolvedPackages))],
      skippedFiles: outcomes.flatMap((outcome) => outcome.skippedFiles),
      flowSkips: outcomes.reduce((count, outcome) => count + outcome.flowSkips, 0),
      analyzerSkips,
      schemaUses: outcomes.flatMap((outcome) => outcome.schemaUses),
      emailRoutes: outcomes.flatMap((outcome) => outcome.emailRoutes),
      toolingFunctions: outcomes.flatMap((outcome) => outcome.toolingFunctions),
      modelUsage: outcomes.flatMap((outcome) => outcome.modelUsage),
    },
  };
}

function runGoPrograms(
  jobs: readonly ProgramJob[],
  setting: ConcurrencySetting,
  settings: ProgramWorkerSettings,
  resources = machineResources(),
): Map<number, JobResult> {
  const plan = planGoPrograms(jobs, setting, settings, resources);
  const results = runInGoEngine(plan.jobs, plan.workers, settings);
  if (!plan.parts.size) return results;
  for (const [index, pieces] of plan.parts) {
    results.set(index, joinParts(index, pieces, results));
    for (const part of pieces) results.delete(part.index);
  }
  return results;
}

export { planGoPrograms, runGoPrograms };
