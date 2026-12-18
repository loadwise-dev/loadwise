// The Go scan engine: an in-process typescript-go build (engine/) that takes the planned programs of a scan and
// returns each program's outcome. It stands where the worker pool stands, so everything after it (merging, fixes,
// reporting, the scan cache) is the code the JS engine uses.
//
// The engine leaves to this module what depends on Node's path and collation functions: file names relative to the
// working directory, the pillar stamp, the compareFindings sort and canonical scanned names. `finishOutcome` does them
// with the functions scanProgram uses, so the two engines cannot drift apart there.
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { sourcePillarOf } from '../../shared/rule-registry.js';
import { packagePath } from '../../shared/package-root.js';
import { CliUsageError } from '../../shared/system/sentry.js';
import { isRecord } from '../../shared/system/is-record.js';
import { relativeToWorkingDirectory } from '../../shared/system/posix-path.js';
import * as components from '../../shared/analysis/component-scripts.js';
import { compareFindings } from '../analysis/source-inputs.js';
import { canonicalFileName } from '../probe-caches.js';
import { attachPlans, detachPlans, type PortablePlans } from '../parallel/finding-plans.js';
import type { Finding, SkippedFile } from '../../shared/types.js';
import type { PillarName } from '../../shared/types/pillar-name.js';
import type { ProgramJob, ProgramOutcome } from '../parallel/program-job.js';
import type { JobResult } from '../parallel/program-pool.js';
import type { ProgramWorkerSettings } from '../parallel/program-messages.js';

/** Changes with the request or reply shape; engine/internal/protocol/protocol.go holds the same number. */
const protocolVersion = 1;
const engineVariable = 'LOADWISE_ENGINE';
const binaryVariable = 'LOADWISE_ENGINE_BINARY';
/** A folder that receives every program's finished outcome, from either engine, for the parity harness. */
const traceVariable = 'LOADWISE_ENGINE_TRACE';
/** Porting units or rule ids the engine is limited to, comma separated, for the parity harness. */
const onlyUnitsVariable = 'LOADWISE_ENGINE_UNITS';
const onlyRulesVariable = 'LOADWISE_ENGINE_RULES';
const goEngineName = 'go';
/** The only key of the object the engine sends for an undefined value; undefinedMarker in engine/internal/rule/object.go. */
const undefinedMarkerKey = '$undefined';
// A report for a large monorepo holds every finding of every program.
const maxReplyBytes = 4 * 1024 * 1024 * 1024;

interface FindingGroup {
  file: string;
  analyzer: PillarName;
  findings: Finding[];
}

/** An outcome as the engine sends it; see Outcome in engine/internal/protocol/protocol.go. */
interface EngineOutcome extends Omit<ProgramOutcome, 'findings'> {
  groups: FindingGroup[];
}

/** What a program's outcome depended on, with the digests of lib/shared/analysis/scan-cache-job-inputs.ts. */
interface EngineInputs {
  files: Array<[file: string, digest: string]>;
  listings: Array<[folder: string, digest: string]>;
  realpaths: Array<[file: string, resolved: string]>;
}

interface EngineReply {
  kind: 'hello' | 'outcome' | 'error' | 'done';
  version?: number;
  rules?: string[];
  outcome?: EngineOutcome;
  plans?: Array<{ finding: number; plans: PortablePlans }>;
  inputs?: EngineInputs;
  stderr?: string[];
  index?: number;
  message?: string;
}

/** `--engine go` reaches every checker process of the run through the environment. */
function selectGoEngine(): void {
  process.env[engineVariable] = goEngineName;
}

function goEngineSelected(environment: NodeJS.ProcessEnv = process.env): boolean {
  return environment[engineVariable] === goEngineName;
}

function engineBinary(): string {
  const configured = process.env[binaryVariable];
  const binary =
    configured ??
    packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
  if (!fs.existsSync(binary)) {
    throw new CliUsageError(
      `--engine go needs the Go engine binary at ${binary}. Build it with node scripts/go-engine/build.mjs, or set ${binaryVariable}.`,
    );
  }
  return binary;
}

function listed(variable: string): string[] {
  return (process.env[variable] ?? '')
    .split(',')
    .map((name) => name.trim())
    .filter(Boolean);
}

function engineRequest(jobs: readonly ProgramJob[], settings: ProgramWorkerSettings): string {
  const units = listed(onlyUnitsVariable);
  const rules = listed(onlyRulesVariable);
  return JSON.stringify({
    version: protocolVersion,
    currentDirectory: process.cwd(),
    pillars: settings.pillars,
    policy: settings.policy,
    reviewFixes: settings.reviewFixes,
    separatesAnalyzerSkips: settings.separatesAnalyzerSkips,
    snapshot: settings.snapshot,
    sqlParser: settings.sqlParser,
    ...((units.length > 0 || rules.length > 0) && { only: { units, rules } }),
    jobs: jobs.map((job) => ({ ...job, workspacePackages: [...(job.workspacePackages ?? [])] })),
  });
}

/**
 * Applies what runAnalyzers and scanProgram apply to a file's findings after the analyzers return them, in the same
 * order and with the same functions.
 */
/**
 * A rule can declare a key with the value undefined (`contextualReason: reason`), which fixes the key's position for
 * a later assignment. JSON cannot carry undefined, so the engine sends a marker; this puts undefined back in place.
 */
function restoreUndefinedKeys(finding: Finding): void {
  const record: Record<string, unknown> = finding;
  for (const key of Object.keys(record)) {
    const value = record[key];
    if (isRecord(value) && value[undefinedMarkerKey] === true) record[key] = undefined;
  }
}

function finishOutcome(
  reply: EngineReply & { outcome: EngineOutcome },
  pillars: readonly PillarName[],
): ProgramOutcome {
  const { groups, ...outcome } = reply.outcome;
  const findings: Finding[] = [];
  const finished: Finding[] = [];
  for (const group of groups) {
    for (const finding of group.findings) {
      restoreUndefinedKeys(finding);
      finding.file = relativeToWorkingDirectory(finding.file ?? group.file);
      if (Array.isArray(finding.related)) {
        finding.related = finding.related.map((location: unknown) =>
          isRecord(location) && typeof location.file === 'string' && path.isAbsolute(location.file)
            ? { ...location, file: relativeToWorkingDirectory(location.file) }
            : location,
        );
      }
      if (pillars.length > 1) finding.pillar = sourcePillarOf(finding.ruleId, group.analyzer);
      findings.push(finding);
      finished.push(components.toComponentFinding(finding, group.file));
    }
  }
  // Plans are numbered in the order the engine produced the findings, before the sort.
  attachPlans(
    findings,
    (reply.plans ?? []).map(({ finding, plans }): [number, PortablePlans] => [finding, plans]),
  );
  const relative = (skipped: SkippedFile): SkippedFile => ({
    ...skipped,
    file: relativeToWorkingDirectory(skipped.file),
  });
  return {
    ...outcome,
    findings: finished.sort(compareFindings),
    scanned: outcome.scanned.map((file) => canonicalFileName(path.resolve(file))),
    skippedFiles: outcome.skippedFiles.map(relative),
    analyzerSkips: Object.fromEntries(
      Object.entries(outcome.analyzerSkips).map(([pillar, skipped]) => [pillar, (skipped ?? []).map(relative)]),
    ),
  };
}

function parseReplies(output: string): EngineReply[] {
  return output
    .split('\n')
    .filter(Boolean)
    .map((line): EngineReply => JSON.parse(line));
}

function failed(jobs: readonly ProgramJob[], message: string): Map<number, JobResult> {
  return new Map(
    jobs.map((job): [number, JobResult] => [
      job.index,
      { kind: 'error', index: job.index, message, stderr: [], retryOnMainThread: false },
    ]),
  );
}

/**
 * Scans `jobs` in the Go engine and returns each job's result by index, in the shape the worker pool returns. A job the
 * engine could not scan is an error: falling back to the JS engine would hide the difference `--engine go` exists to
 * show.
 */
function runInGoEngine(jobs: readonly ProgramJob[], settings: ProgramWorkerSettings): Map<number, JobResult> {
  const run = spawnSync(engineBinary(), ['scan'], {
    input: engineRequest(jobs, settings),
    encoding: 'utf8',
    maxBuffer: maxReplyBytes,
    windowsHide: true,
  });
  if (run.error) return failed(jobs, `The Go engine did not start (${run.error.message}).`);
  const replies = parseReplies(run.stdout);
  if (run.status !== 0 || !replies.some((reply) => reply.kind === 'done')) {
    return failed(jobs, `The Go engine stopped early (exit ${run.status}): ${run.stderr.trim()}`);
  }
  const results = failed(jobs, 'The Go engine returned no result for this program.');
  for (const reply of replies) {
    if (reply.kind === 'error' && reply.index !== undefined) {
      results.set(reply.index, {
        kind: 'error',
        index: reply.index,
        message: reply.message ?? 'The Go engine failed.',
        stderr: reply.stderr ?? [],
        retryOnMainThread: false,
      });
    } else if (reply.kind === 'outcome' && reply.outcome) {
      results.set(reply.outcome.index, {
        kind: 'outcome',
        outcome: finishOutcome({ ...reply, outcome: reply.outcome }, settings.pillars),
        plans: [],
        stderr: reply.stderr ?? [],
        reads: settings.watchesReads ? (reply.inputs?.files ?? []).map(([file]) => file) : [],
        listings: settings.watchesReads ? (reply.inputs?.listings ?? []).map(([folder]) => folder) : [],
      });
    }
  }
  return results;
}

/** Writes a program's finished outcome where the parity harness reads it; a no-op unless the trace folder is set. */
function traceOutcome(outcome: ProgramOutcome, job: ProgramJob): void {
  const folder = process.env[traceVariable];
  if (!folder) return;
  fs.mkdirSync(folder, { recursive: true });
  const engine = goEngineSelected() ? goEngineName : 'js';
  const name = `${engine}-${process.pid}-${String(job.index).padStart(4, '0')}.json`;
  // Fix plans sit under symbol keys, which JSON leaves out.
  const plans = detachPlans(outcome.findings);
  fs.writeFileSync(
    path.join(folder, name),
    JSON.stringify({ engine, config: job.config, inputs: job.inputs.length, outcome, plans }),
  );
}

export { goEngineSelected, runInGoEngine, selectGoEngine, traceOutcome };
