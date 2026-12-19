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
import { loadSourceSettings } from '../../shared/config.js';
import { CliUsageError } from '../../shared/system/sentry.js';
import { isRecord } from '../../shared/system/is-record.js';
import { relativeToWorkingDirectory } from '../../shared/system/posix-path.js';
import * as components from '../../shared/analysis/component-scripts.js';
import { flowSkipCount, recordUnparsedFile, unparsedFileNote } from '../../shared/reporting/flow-skips.js';
import { compareFindings } from '../analysis/source-inputs.js';
import { canonicalFileName } from '../probe-caches.js';
import { attachPlans, detachPlans, type PortablePlans } from '../parallel/finding-plans.js';
import type { Finding, SkippedFile } from '../../shared/types.js';
import type { PillarName } from '../../shared/types/pillar-name.js';
import type { ProgramJob, ProgramOutcome } from '../parallel/program-job.js';
import type { JobResult } from '../parallel/program-pool.js';
import type { ProgramWorkerSettings } from '../parallel/program-messages.js';
import type { PortablePolicy } from '../parallel/worker-policy.js';
import type { RuleSettingsLayer } from '../../shared/types/settings.js';

/** Changes with the request or reply shape; engine/internal/protocol/protocol.go holds the same number. */
const protocolVersion = 2;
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

/** A file that does not parse: every syntax failure as flow-skips.ts classifies it, and the reason reported for each. */
interface Unparsed {
  failures: Array<{ code: number; line: number }>;
  reasons: string[];
  /** How many of the reply's stderr lines precede the notes of this file. */
  noteAt: number;
}

interface EngineSkippedFile extends SkippedFile {
  unparsed?: Unparsed;
}

/** An outcome as the engine sends it; see Outcome in engine/internal/protocol/protocol.go. */
interface EngineOutcome extends Omit<ProgramOutcome, 'findings' | 'skippedFiles'> {
  groups: FindingGroup[];
  skippedFiles: EngineSkippedFile[];
}

/** What a program's outcome depended on, with the digests of lib/shared/analysis/scan-cache-job-inputs.ts. */
interface EngineInputs {
  files: Array<[file: string, digest: string]>;
  listings: Array<[folder: string, digest: string]>;
  realpaths: Array<[file: string, resolved: string]>;
}

type EnginePlans = Array<{ finding: number; plans: PortablePlans }>;

/** What the engine found in one file of the standalone sweep; StandaloneFile in protocol.go. */
interface EngineStandaloneFile {
  file: string;
  deferred?: boolean;
  findings?: Finding[];
  plans?: EnginePlans;
  unparsed?: Omit<Unparsed, 'noteAt'>;
  stderr?: string[];
  error?: string;
}

/** One file of the standalone sweep as lib/reliability/standalone-sources.ts records it. */
interface StandaloneCheck {
  /** The engine did not check the file; the JS check reads it and reports a failure to read. */
  deferred: boolean;
  findings: Finding[];
  unparsed?: Omit<Unparsed, 'noteAt'>;
}

interface EngineReply {
  kind: 'hello' | 'outcome' | 'error' | 'done' | 'standalone';
  version?: number;
  rules?: string[];
  outcome?: EngineOutcome;
  plans?: EnginePlans;
  inputs?: EngineInputs;
  stderr?: string[];
  index?: number;
  message?: string;
  standalone?: EngineStandaloneFile[];
}

/** `--engine go` reaches every checker process of the run through the environment. */
function selectGoEngine(): void {
  process.env[engineVariable] = goEngineName;
}

function goEngineSelected(environment: NodeJS.ProcessEnv = process.env): boolean {
  return environment[engineVariable] === goEngineName;
}

/** The engine a report names for a scan the JS planner runs: the Go engine when it scans the planned programs. */
function plannedScanEngine(): 'go' | 'js' {
  return goEngineSelected() ? goEngineName : 'js';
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

/** The rule levels and options of a policy, as the engine receives them; RuleSettings in protocol.go. */
interface EngineRuleSettings {
  directory?: string;
  layers: RuleSettingsLayer[];
}

const ruleSettingsByPolicy = new WeakMap<PortablePolicy, EngineRuleSettings>();

/**
 * What the policy's functions answer from. A worker thread loads the settings again from the recipe (rebuildPolicy);
 * the engine gets the layers of those same settings as data. Loading them can print notes the scan already printed.
 */
function ruleSettingsOf(policy: PortablePolicy): EngineRuleSettings | undefined {
  if (!policy.functions.length) return undefined;
  const known = ruleSettingsByPolicy.get(policy);
  if (known) return known;
  const { recipe } = policy;
  const { result: settings } = withCapturedNotes(() =>
    loadSourceSettings({ ignore: [], 'loadwise-config': recipe.explicitConfig }, recipe.settingsDirectory),
  );
  const ruleSettings: EngineRuleSettings = {
    ...(settings.directory !== undefined && { directory: path.resolve(settings.directory) }),
    layers: settings.ruleLayers.map((layer) => ({ ...layer, directory: path.resolve(layer.directory) })),
  };
  ruleSettingsByPolicy.set(policy, ruleSettings);
  return ruleSettings;
}

/** The porting units and rules the parity harness limits the engine to, as the request names them. */
function onlyFilter(): { only?: { units: string[]; rules: string[] } } {
  const units = listed(onlyUnitsVariable);
  const rules = listed(onlyRulesVariable);
  return units.length > 0 || rules.length > 0 ? { only: { units, rules } } : {};
}

function engineRequest(jobs: readonly ProgramJob[], settings: ProgramWorkerSettings): string {
  return JSON.stringify({
    version: protocolVersion,
    currentDirectory: process.cwd(),
    pillars: settings.pillars,
    policy: settings.policy && { ...settings.policy, ruleSettings: ruleSettingsOf(settings.policy) },
    reviewFixes: settings.reviewFixes,
    separatesAnalyzerSkips: settings.separatesAnalyzerSkips,
    snapshot: settings.snapshot,
    sqlParser: settings.sqlParser,
    ...onlyFilter(),
    jobs: jobs.map((job) => ({ ...job, workspacePackages: [...(job.workspacePackages ?? [])] })),
  });
}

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

/** Runs `run` and returns what it printed as notes, kept from the terminal as a worker thread keeps its own. */
function withCapturedNotes<Result>(run: () => Result): { result: Result; notes: string[] } {
  const notes: string[] = [];
  const print = console.error;
  console.error = (...parts: unknown[]) => notes.push(parts.map(String).join(' '));
  try {
    return { result: run(), notes };
  } finally {
    console.error = print;
  }
}

/**
 * The program's skipped files and stderr lines as scanProgram leaves them. The engine lists a file that does not parse
 * with its syntax failures; whether it is listed, counted as Flow-typed or only noted is decided here, by the function
 * the JS engine calls, and its note goes where the JS engine would have printed it.
 */
function recordSkippedFiles(
  entries: readonly EngineSkippedFile[],
  stderr: readonly string[],
): { skippedFiles: SkippedFile[]; flowSkips: number; stderr: string[] } {
  const skippedFiles: SkippedFile[] = [];
  const notesAt = new Map<number, string[]>();
  for (const { unparsed, file: filename, reason } of entries) {
    const file = relativeToWorkingDirectory(filename);
    if (!unparsed) {
      skippedFiles.push({ file, reason });
      continue;
    }
    const { notes } = withCapturedNotes(() =>
      recordUnparsedFile(skippedFiles, filename, unparsed.failures, (index) =>
        unparsedFileNote(file, unparsed.reasons[index]),
      ),
    );
    notesAt.set(unparsed.noteAt, [...(notesAt.get(unparsed.noteAt) ?? []), ...notes]);
  }
  const lines: string[] = [];
  for (let index = 0; index <= stderr.length; index++) {
    lines.push(...(notesAt.get(index) ?? []));
    if (index < stderr.length) lines.push(stderr[index]);
  }
  return { skippedFiles, flowSkips: flowSkipCount(skippedFiles), stderr: lines };
}

/**
 * Applies what runAnalyzers and scanProgram apply to a file's findings after the analyzers return them, in the same
 * order and with the same functions.
 */
function finishOutcome(
  reply: EngineReply & { outcome: EngineOutcome },
  pillars: readonly PillarName[],
): { outcome: ProgramOutcome; stderr: string[] } {
  const { groups, skippedFiles: skippedEntries, ...outcome } = reply.outcome;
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
  const { skippedFiles, flowSkips, stderr } = recordSkippedFiles(skippedEntries, reply.stderr ?? []);
  return {
    outcome: {
      ...outcome,
      findings: finished.sort(compareFindings),
      scanned: outcome.scanned.map((file) => canonicalFileName(path.resolve(file))),
      skippedFiles,
      flowSkips,
      analyzerSkips: Object.fromEntries(
        Object.entries(outcome.analyzerSkips).map(([pillar, skipped]) => [pillar, (skipped ?? []).map(relative)]),
      ),
    },
    stderr,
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
      const { outcome, stderr } = finishOutcome({ ...reply, outcome: reply.outcome }, settings.pillars);
      results.set(outcome.index, {
        kind: 'outcome',
        outcome,
        plans: [],
        stderr,
        reads: settings.watchesReads ? (reply.inputs?.files ?? []).map(([file]) => file) : [],
        listings: settings.watchesReads ? (reply.inputs?.listings ?? []).map(([folder]) => folder) : [],
      });
    }
  }
  return results;
}

/**
 * Checks source files no program holds with the engine's reliability entries that read syntax only: the engine's side
 * of checkStandaloneFile. Returns one result per file, in order. As for a program, a failure of the engine stops the
 * scan instead of falling back to the JS check.
 */
function checkStandaloneInGoEngine(files: readonly string[]): StandaloneCheck[] {
  const run = spawnSync(engineBinary(), ['scan'], {
    input: JSON.stringify({
      version: protocolVersion,
      currentDirectory: process.cwd(),
      pillars: [],
      ...onlyFilter(),
      jobs: [],
      standalone: files,
    }),
    encoding: 'utf8',
    maxBuffer: maxReplyBytes,
    windowsHide: true,
  });
  if (run.error) throw new Error(`The Go engine did not start (${run.error.message}).`);
  const checked = parseReplies(run.stdout).find((reply) => reply.kind === 'standalone')?.standalone;
  if (run.status !== 0 || checked?.length !== files.length) {
    throw new Error(`The Go engine stopped early (exit ${run.status}): ${run.stderr.trim()}`);
  }
  return checked.map(({ file, deferred = false, findings = [], plans = [], unparsed, stderr = [], error }) => {
    for (const line of stderr) console.error(line);
    if (error !== undefined) throw new Error(`The Go engine failed on ${file}: ${error}`);
    for (const finding of findings) restoreUndefinedKeys(finding);
    attachPlans(
      findings,
      plans.map(({ finding, plans: findingPlans }): [number, PortablePlans] => [finding, findingPlans]),
    );
    return { deferred, findings, unparsed };
  });
}

/** Writes a program's finished outcome where the parity harness reads it; a no-op unless the trace folder is set. */
function traceOutcome(outcome: ProgramOutcome, job: ProgramJob): void {
  const folder = process.env[traceVariable];
  if (!folder) return;
  fs.mkdirSync(folder, { recursive: true });
  const engine = plannedScanEngine();
  const name = `${engine}-${process.pid}-${String(job.index).padStart(4, '0')}.json`;
  // Fix plans sit under symbol keys, which JSON leaves out.
  const plans = detachPlans(outcome.findings);
  fs.writeFileSync(
    path.join(folder, name),
    JSON.stringify({ engine, config: job.config, inputs: job.inputs.length, outcome, plans }),
  );
}

export { checkStandaloneInGoEngine, goEngineSelected, plannedScanEngine, runInGoEngine, selectGoEngine, traceOutcome };
export type { StandaloneCheck };
