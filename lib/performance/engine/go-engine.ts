// The Go scan engine: an in-process typescript-go build (engine/) that takes the planned programs of a scan and
// returns each program's outcome. It stands where the worker pool stands, so everything after it (merging, fixes,
// reporting, the scan cache) is the code the JS engine uses.
//
// The engine leaves to this module what depends on Node's path and collation functions: file names relative to the
// working directory, the pillar stamp, the compareFindings sort and canonical scanned names. `finishOutcome` does them
// with the functions scanProgram uses, so the two engines cannot drift apart there.
import fs from 'node:fs';
import path from 'node:path';
import { sourcePillarOf } from '../../shared/rule-registry.js';
import { packageRoot } from '../../shared/package-root.js';
import { loadSourceSettings } from '../../shared/config.js';
import { engineBinary, goEngineSelected, plannedScanEngine, selectGoEngine } from '../../shared/system/go-binary.js';
import { startEngineRun } from '../../shared/system/engine-session.js';
import { runOverlappedWork } from './engine-overlap.js';
import { isRecord } from '../../shared/system/is-record.js';
import { compareText } from '../../shared/system/compare-text.js';
import {
  noteFoldersListed,
  noteSourcesRead,
  reportOutsideSource,
  watchesSourceReads,
} from '../../shared/analysis/scan-cache-sources.js';
import { normalizeSlashes, relativeToWorkingDirectory } from '../../shared/system/posix-path.js';
import * as components from '../../shared/analysis/component-scripts.js';
import { flowSkipCount, recordUnparsedFile, unparsedFileNote } from '../../shared/reporting/flow-skips.js';
import { noteOnce } from '../../shared/reporting/coverage-notes.js';
import { skippedRules } from '../../shared/reporting/skipped-rules.js';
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
const protocolVersion = 4;
/** A folder that receives every program's finished outcome, from either engine, for the parity harness. */
const traceVariable = 'LOADWISE_ENGINE_TRACE';
/** Porting units or rule ids the engine is limited to, comma separated, for the parity harness. */
const onlyUnitsVariable = 'LOADWISE_ENGINE_UNITS';
const onlyRulesVariable = 'LOADWISE_ENGINE_RULES';
/** The only key of the object the engine sends for an undefined value; undefinedMarker in engine/internal/rule/object.go. */
const undefinedMarkerKey = '$undefined';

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

/** A line for stderr; a keyed one is printed once per key in the whole run, wherever it was made (noteOnce). */
type EngineNote = [key: string, line: string];

interface EngineReply<Result = unknown> {
  kind: 'hello' | 'outcome' | 'error' | 'done' | 'standalone' | 'scan';
  version?: number;
  rules?: string[];
  scanKinds?: string[];
  outcome?: EngineOutcome;
  plans?: EnginePlans;
  inputs?: EngineInputs;
  observedInputs?: { files: string[]; listings: string[]; probes: string[] };
  stderr?: string[];
  notes?: EngineNote[];
  index?: number;
  message?: string;
  standalone?: EngineStandaloneFile[];
  /** The kind of the scan a `scan` reply answers, or an `error` reply names. */
  scan?: string;
  result?: Result;
}

/** A document Node parsed for a file the engine has no parser for: Astro's `{ast, diagnostics}`, or null when it threw. */
interface ParsedDocument {
  kind: 'astro';
  file: string;
  document: unknown;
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

/** The rules a default report leaves unrun, as the request names them; absent, the engine runs every rule. */
function skipFilter(): { skipRules?: string[] } {
  const rules = skippedRules();
  return rules.size ? { skipRules: [...rules].sort(compareText) } : {};
}

function engineRequest(
  jobs: readonly ProgramJob[],
  workers: number,
  settings: ProgramWorkerSettings,
  watchInputs: boolean,
): string {
  return JSON.stringify({
    version: protocolVersion,
    // The planner uses zero for serial execution, but the Go protocol uses zero for automatic concurrency.
    concurrency: Math.max(1, workers),
    omitInputs: !settings.watchesReads || watchInputs,
    ...(watchInputs && { watchInputs }),
    currentDirectory: process.cwd(),
    pillars: settings.pillars,
    policy: settings.policy && { ...settings.policy, ruleSettings: ruleSettingsOf(settings.policy) },
    reviewFixes: settings.reviewFixes,
    separatesAnalyzerSkips: settings.separatesAnalyzerSkips,
    snapshot: settings.snapshot,
    sqlParser: settings.sqlParser,
    packageRoot,
    ...onlyFilter(),
    ...skipFilter(),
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
 * The lines a list of engine notes prints, each keyed note once per key across the run as noteOnce prints it, with the
 * notes of the same position in `inserted` placed before the note at that position (and those at the end after the
 * last).
 */
function noteLines(notes: readonly EngineNote[], inserted: ReadonlyMap<number, string[]> = new Map()): string[] {
  const lines: string[] = [];
  for (let index = 0; index <= notes.length; index++) {
    lines.push(...(inserted.get(index) ?? []));
    if (index === notes.length) break;
    const [key, line] = notes[index];
    if (key === '') lines.push(line);
    else lines.push(...withCapturedNotes(() => noteOnce(key, line)).notes);
  }
  return lines;
}

/**
 * The program's skipped files and stderr lines as scanProgram leaves them. The engine lists a file that does not parse
 * with its syntax failures; whether it is listed, counted as Flow-typed or only noted is decided here, by the function
 * the JS engine calls, and its note goes where the JS engine would have printed it.
 */
function recordSkippedFiles(
  entries: readonly EngineSkippedFile[],
  notes: readonly EngineNote[],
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
  return { skippedFiles, flowSkips: flowSkipCount(skippedFiles), stderr: noteLines(notes, notesAt) };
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
  const { skippedFiles, flowSkips, stderr } = recordSkippedFiles(skippedEntries, reply.notes ?? []);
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

function parseReplies<Result = unknown>(output: string): EngineReply<Result>[] {
  return output
    .split('\n')
    .filter(Boolean)
    .map((line): EngineReply<Result> => JSON.parse(line));
}

// Each process sends its protocol version with the scan. A newer engine can
// accept this CLI's request while replying with a different wire format.
function protocolError(replies: readonly EngineReply[]): string | undefined {
  const hello = replies[0];
  if (
    hello?.kind !== 'hello' ||
    !Number.isInteger(hello.version) ||
    replies.some((reply, index) => index > 0 && reply.kind === 'hello')
  )
    return 'The Go engine returned an invalid protocol greeting. Rebuild the engine.';
  if (hello.version !== protocolVersion)
    return `The Go engine speaks protocol ${hello.version}, but this CLI requires protocol ${protocolVersion}. Rebuild the engine.`;
}

// Report caching needs the request's paths once, including shared config probes and reads
// outside any program. An older engine can still scan, but cannot certify those dependencies.
function observeInputs(replies: readonly EngineReply[]): void {
  const done = replies.at(-1);
  // Only the final reply can certify every read in the request.
  const premature = replies.some(
    (reply, index) => index < replies.length - 1 && (reply.kind === 'done' || reply.observedInputs !== undefined),
  );
  const observed = done?.observedInputs;
  const paths = (names: unknown): names is string[] =>
    Array.isArray(names) && names.every((name) => typeof name === 'string' && name.length > 0);
  if (
    premature ||
    done?.kind !== 'done' ||
    !observed ||
    !paths(observed.files) ||
    !paths(observed.listings) ||
    !paths(observed.probes)
  ) {
    reportOutsideSource();
    return;
  }
  // The listing hook observes every path regardless of extension, including unsuccessful file lookups.
  noteFoldersListed(observed.files);
  noteFoldersListed(observed.listings);
  noteSourcesRead(observed.probes);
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
function runInGoEngine(
  jobs: readonly ProgramJob[],
  workers: number,
  settings: ProgramWorkerSettings,
): Map<number, JobResult> {
  const watchInputs =
    settings.watchesReads &&
    settings.pillars.every(
      (pillar) => pillar === 'performance' || pillar === 'reliability' || pillar === 'accessibility',
    );
  const pending = startEngineRun(engineBinary(), engineRequest(jobs, workers, settings, watchInputs));
  runOverlappedWork();
  const run = pending.wait();
  if (run.error) return failed(jobs, `The Go engine did not start (${run.error.message}).`);
  // A stopped engine can leave half a reply line, so its output is parsed only after a clean exit.
  const replies = run.status === 0 ? parseReplies(run.stdout) : [];
  if (!replies.some((reply) => reply.kind === 'done')) {
    return failed(jobs, `The Go engine stopped early (exit ${run.status}): ${run.stderr.trim()}`);
  }
  const mismatch = protocolError(replies);
  if (mismatch) return failed(jobs, mismatch);
  if (watchInputs) observeInputs(replies);
  const results = failed(jobs, 'The Go engine returned no result for this program.');
  // Go replies in completion order. Consume shared noteOnce keys in the order the CLI settles the jobs.
  const byJob = new Map(replies.map((reply) => [reply.outcome?.index ?? reply.index, reply]));
  for (const { index } of jobs) {
    const reply = byJob.get(index);
    if (!reply) continue;
    if (reply.kind === 'error') {
      results.set(index, {
        kind: 'error',
        index,
        message: reply.message ?? 'The Go engine failed.',
        stderr: [...noteLines(reply.notes ?? []), ...(reply.stderr ?? [])],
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

// Node restores the requested file name by position. Check the entire batch before attaching any fixes or findings.
function validStandaloneFile(check: EngineStandaloneFile, expected: string): boolean {
  if (!isRecord(check) || typeof check.file !== 'string') return false;
  if (canonicalFileName(normalizeSlashes(check.file)) !== canonicalFileName(normalizeSlashes(expected))) return false;
  const { deferred = false, findings = [], plans = [], unparsed, stderr = [], error } = check;
  if (typeof deferred !== 'boolean' || (error !== undefined && typeof error !== 'string')) return false;
  if (!Array.isArray(stderr) || !stderr.every((line) => typeof line === 'string')) return false;
  if (
    !Array.isArray(findings) ||
    !findings.every(
      (finding) => isRecord(finding) && typeof finding.ruleId === 'string' && typeof finding.message === 'string',
    )
  )
    return false;
  if (
    !Array.isArray(plans) ||
    !plans.every(
      (plan) => isRecord(plan) && Number.isInteger(plan.finding) && findings[plan.finding] && isRecord(plan.plans),
    )
  )
    return false;
  if (deferred) return !findings.length && unparsed === undefined;
  if (unparsed === undefined) return true;
  if (findings.length || !isRecord(unparsed)) return false;
  const { failures, reasons } = unparsed;
  return (
    Array.isArray(failures) &&
    failures.length > 0 &&
    failures.every(
      (failure) => isRecord(failure) && Number.isInteger(failure.code) && Number.isInteger(failure.line),
    ) &&
    Array.isArray(reasons) &&
    reasons.length === failures.length &&
    reasons.every((reason) => typeof reason === 'string')
  );
}

/**
 * Checks source files no program holds with the engine's reliability entries that read syntax only: the engine's side
 * of checkStandaloneFile. Returns one result per file, in order. As for a program, a failure of the engine stops the
 * scan instead of falling back to the JS check.
 */
function checkStandaloneInGoEngine(files: readonly string[]): StandaloneCheck[] {
  if (!files.length) return [];
  const watchInputs = watchesSourceReads();
  const run = startEngineRun(
    engineBinary(),
    JSON.stringify({
      version: protocolVersion,
      currentDirectory: process.cwd(),
      pillars: [],
      omitInputs: true,
      ...(watchInputs && { watchInputs }),
      packageRoot,
      ...onlyFilter(),
      ...skipFilter(),
      jobs: [],
      standalone: files,
    }),
  ).wait();
  if (run.error) throw new Error(`The Go engine did not start (${run.error.message}).`);
  if (run.status !== 0) {
    throw new Error(`The Go engine stopped early (exit ${run.status}): ${run.stderr.trim()}`);
  }
  const replies = parseReplies(run.stdout);
  const mismatch = protocolError(replies);
  if (mismatch) throw new Error(mismatch);
  if (watchInputs) observeInputs(replies);
  const [, reply, done, unexpected] = replies;
  const checked = reply?.standalone;
  if (
    done?.kind !== 'done' ||
    unexpected !== undefined ||
    reply?.kind !== 'standalone' ||
    !Array.isArray(checked) ||
    checked.length !== files.length ||
    !checked.every((check, index) => validStandaloneFile(check, files[index]))
  )
    throw new Error('The Go engine returned an invalid standalone reply.');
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

/** What a scan kind needs beyond its own payload. */
interface ScanKindOptions {
  /** Documents Node parsed for the kind's files with parsers the engine does not have. */
  documents?: readonly ParsedDocument[];
}

/** A scan kind's answer: the handler's own result, and the lines its notes print (each keyed note once per run). */
interface ScanKindResult<Result> {
  result: Result;
  notes: string[];
}

/**
 * Runs one scan that is not a program job (`maint`, `markup`, `files`: the handlers of engine/internal/engine/kinds.go)
 * and returns the handler's result. `payload` is the handler's own request and `Result` the shape it answers with; both
 * are the kind's to define. As for a program, a scan the engine cannot answer is an error: no fallback to a JS scan.
 * The caller prints `notes` where the JS scan would have printed them.
 */
function runScanKind<Result>(kind: string, payload: unknown, options: ScanKindOptions = {}): ScanKindResult<Result> {
  const watchInputs = (kind === 'maint' || kind === 'markup') && watchesSourceReads();
  const run = startEngineRun(
    engineBinary(),
    JSON.stringify({
      version: protocolVersion,
      currentDirectory: process.cwd(),
      pillars: [],
      omitInputs: true,
      ...(watchInputs && { watchInputs }),
      packageRoot,
      ...onlyFilter(),
      jobs: [],
      scans: [{ kind, payload }],
      ...(options.documents && { documents: options.documents }),
    }),
  ).wait();
  if (run.error) throw new Error(`The Go engine did not start (${run.error.message}).`);
  const replies = run.status === 0 ? parseReplies<Result>(run.stdout) : [];
  const answer = replies.find((reply) => (reply.kind === 'scan' || reply.kind === 'error') && reply.scan === kind);
  if (!replies.some((reply) => reply.kind === 'done') || !answer) {
    throw new Error(`The Go engine stopped early (exit ${run.status}): ${run.stderr.trim()}`);
  }
  const mismatch = protocolError(replies);
  if (mismatch) throw new Error(mismatch);
  if (watchInputs) observeInputs(replies);
  const notes = noteLines(answer.notes ?? []);
  if (answer.kind === 'error') {
    for (const line of [...notes, ...(answer.stderr ?? [])]) console.error(line);
    throw new Error(answer.message ?? `The Go engine failed on the ${kind} scan.`);
  }
  if (answer.result === undefined || answer.result === null)
    throw new Error(`The Go engine returned no result for the ${kind} scan.`);
  return { result: answer.result, notes };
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

export {
  checkStandaloneInGoEngine,
  goEngineSelected,
  plannedScanEngine,
  restoreUndefinedKeys,
  runInGoEngine,
  runScanKind,
  selectGoEngine,
  traceOutcome,
};
export type { ParsedDocument, ScanKindOptions, ScanKindResult, StandaloneCheck };
