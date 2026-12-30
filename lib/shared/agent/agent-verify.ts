import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { pillars } from '../reporting/pillars.js';
import { noSourceConfigReason } from '../reporting/checker-names.js';
import { isRecord } from '../system/is-record.js';
import { relativePosix } from '../system/posix-path.js';
import type { ReviewOutcome } from '../types/review-history.js';
import { saveReviewOutcomes } from '../fix/fix-history.js';
import { hasEvidence, primeVerdictContexts } from './remembered-verdicts.js';
import { isReviewEvent } from './pending-review.js';

type JsonRecord = Record<string, unknown>;

interface FindingIdentity {
  checker: string;
  id: string;
}

interface ExpectedFinding extends FindingIdentity {
  ruleId?: string;
  file?: string;
  line?: number;
  column?: number;
  /** The flagged line's hashes when a triage report captured them; see saveReviewOutcomes. */
  lineHash?: string;
  contextHash?: string;
}

interface FailedApplication extends Partial<FindingIdentity> {
  source: string;
  reason: unknown;
}

interface HistoryEntry {
  source: string;
  enabled: boolean;
  runs: number;
  reviews: number;
}

interface VerifyState {
  saving?: boolean;
  expected: Map<string, ExpectedFinding>;
  historical: Map<string, ExpectedFinding>;
  notApplicable: { source: string; checker: string; reason: string }[];
  unavailable: { source: string; checker: string }[];
  failedApplications: FailedApplication[];
  history: HistoryEntry[];
}

interface InvalidOutcome extends Partial<FindingIdentity> {
  index: number;
  reason: string;
}

interface CoverageResult {
  complete: boolean;
  expected: number;
  reviewed: number;
  counts: Record<string, number>;
  missing: ExpectedFinding[];
  duplicates: (Partial<FindingIdentity> & { count: number })[];
  unexpected: FindingIdentity[];
  invalid: InvalidOutcome[];
  unavailable: VerifyState['unavailable'];
  notApplicable?: VerifyState['notApplicable'];
  failedApplications: FailedApplication[];
  history: HistoryEntry[];
  saved?: number;
}

const usage =
  'Usage: loadwise agent verify [--save] [--checker perf|rel|maint|sec|a11y] --outcomes outcomes.json report.json [more-reports.json ...]\n' +
  'Pass raw scan, fix or history JSON, or a saved check or fix report from loadwise agent pending.';
const statuses = ['fixed', 'verified', 'intentional', 'false-positive', 'deferred'];
const checkerNames = new Map(
  pillars.flatMap(({ name, jsonKey }): [string, string][] => [
    [name, name],
    [jsonKey, name],
  ]),
);

function checkerNamed(value: unknown): string | undefined {
  return typeof value === 'string' ? checkerNames.get(value) : undefined;
}

function isStatus(value: unknown): value is string {
  return statuses.some((status) => status === value);
}

function readJson(file: string): unknown {
  const bytes = fs.readFileSync(file);
  if (bytes[0] === 0xfe && bytes[1] === 0xff && bytes.length % 2 === 0) bytes.swap16();
  const utf16 = bytes[0] === 0xff && bytes[1] === 0xfe;
  try {
    return JSON.parse(bytes.toString(utf16 ? 'utf16le' : 'utf8').replace(/^\uFEFF/, ''));
  } catch {
    throw new Error(`Invalid JSON in ${file}.`);
  }
}

function requireArray(value: unknown, label: string): unknown[] {
  if (!Array.isArray(value)) throw new Error(label + ' must be an array.');
  return value;
}

function identity(finding: unknown, defaultChecker?: string): FindingIdentity | undefined {
  if (!isRecord(finding)) return;
  const checker = checkerNamed('checker' in finding ? finding.checker : defaultChecker);
  const id = finding.id;
  if (
    !checker ||
    (defaultChecker && checker !== defaultChecker) ||
    typeof id !== 'string' ||
    !id.trim() ||
    id !== id.trim()
  )
    return;
  return { checker, id };
}

type FindingLocation = Omit<ExpectedFinding, keyof FindingIdentity>;

function reviewLocation(finding: JsonRecord): FindingLocation {
  const location: FindingLocation = {};
  const { ruleId, file, line, column, lineHash, contextHash } = finding;
  if (typeof ruleId === 'string') location.ruleId = ruleId;
  if (typeof lineHash === 'string') location.lineHash = lineHash;
  if (typeof contextHash === 'string') location.contextHash = contextHash;
  if (typeof file === 'string') location.file = file;
  if (typeof line === 'number' && Number.isSafeInteger(line) && line > 0) location.line = line;
  if (typeof column === 'number' && Number.isSafeInteger(column) && column > 0) location.column = column;
  return location;
}

function locationsConflict(previous: FindingLocation, current: FindingLocation): boolean {
  for (const field of ['ruleId', 'file', 'line', 'column'] as const) {
    if (previous[field] !== undefined && current[field] !== undefined && previous[field] !== current[field])
      return true;
  }
  return false;
}

function recordFindings(
  rows: unknown,
  source: string,
  state: VerifyState,
  scan: { checker?: string; fileBase?: string; locations: Map<string, FindingLocation> } = { locations: new Map() },
): unknown[] {
  const checked = requireArray(rows, source);
  for (const row of checked) {
    const item = identity(row, scan.checker);
    if (!item || !isRecord(row)) throw new Error(source + ' contains a finding without a valid checker and id.');
    const key = JSON.stringify(item);
    const location = reviewLocation(row);
    if (scan.fileBase && location.file && !path.isAbsolute(location.file))
      location.file = relativePosix(process.cwd(), path.resolve(scan.fileBase, location.file));
    const previous = scan.locations.get(key);
    if (previous && locationsConflict(previous, location))
      throw new Error(`${source} contains conflicting locations for ${item.checker} finding ${item.id}.`);
    scan.locations.set(key, previous ? { ...previous, ...location } : location);
    state.expected.set(key, { ...state.expected.get(key), ...item, ...location });
  }
  return checked;
}

function recordFixRun(run: unknown, source: string, state: VerifyState, checker?: string): void {
  const fields: JsonRecord = isRecord(run) ? run : {};
  const scan = { locations: new Map<string, FindingLocation>() };
  if (hasSkippedFiles(fields, source)) state.unavailable.push({ source, checker: checker ?? 'unknown' });
  for (const field of ['applied', 'manual', 'pendingReview'])
    recordFindings(fields[field], source + '.' + field, state, scan);
  // Recovery receipts list intended edits separately until the whole write has completed.
  if ('planned' in fields) recordFindings(fields.planned, source + '.planned', state, scan);
  // History receipts predate notApplied and never store it.
  if ('notApplied' in fields) recordFindings(fields.notApplied, source + '.notApplied', state, scan);
  if ('alreadyApplied' in fields) recordFindings(fields.alreadyApplied, source + '.alreadyApplied', state, scan);
  if ('failed' in fields) {
    for (const finding of recordFindings(fields.failed, source + '.failed', state, scan)) {
      state.failedApplications.push({
        ...identity(finding),
        source,
        reason: isRecord(finding) ? finding.reason : undefined,
      });
    }
  }
}

// A direct checker --fix --only run prints IDs without checker names. Keep the richer bulk and history formats strict.
function isDirectFix(report: JsonRecord): boolean {
  return (
    'alreadyApplied' in report &&
    'failed' in report &&
    Object.keys(report).every((key) => ['applied', 'alreadyApplied', 'failed', 'skippedFiles'].includes(key))
  );
}

function recordDirectFix(report: JsonRecord, source: string, state: VerifyState, checker?: string): void {
  if (!checker) throw new Error(source + ' needs --checker perf|rel|maint|sec|a11y for a direct checker fix.');
  const tagged = (id: unknown) => ({ checker, id });
  const detailed = (row: unknown, field: 'status' | 'reason') => {
    if (!isRecord(row) || 'checker' in row || typeof row[field] !== 'string')
      throw new Error(`${source} expects a direct fix result with an id and ${field}. Use --checker to label the run.`);
    return { checker, id: row.id, reason: row.reason };
  };
  const applied = requireArray(report.applied, source + '.applied').map(tagged);
  const alreadyApplied = requireArray(report.alreadyApplied, source + '.alreadyApplied').map((row) =>
    checker === 'maint' ? tagged(row) : detailed(row, 'status'),
  );
  const failed = requireArray(report.failed, source + '.failed').map((row) => detailed(row, 'reason'));
  if (hasSkippedFiles(report, source)) state.unavailable.push({ source, checker });
  recordFixRun({ applied, alreadyApplied, failed, manual: [], pendingReview: [] }, source, state);
}

function recordHistory(report: JsonRecord, source: string, state: VerifyState): void {
  const { enabled } = report;
  if (typeof enabled !== 'boolean') throw new Error(source + '.enabled must be a boolean.');
  const runs = requireArray(report.runs, source + '.runs');
  const reviews = requireArray(report.reviews === undefined ? [] : report.reviews, source + '.reviews');
  // One-off --record-reversal runs are readable even without history opt-in.
  // Disabled history still makes the final result incomplete and prevents --save.
  const oneOff = (run: unknown) => isRecord(run) && typeof run.reversalId === 'string' && run.reversalId.length > 0;
  if (!enabled && (reviews.length || !runs.every(oneOff)))
    throw new Error(source + ' contains records despite history being disabled.');
  state.history.push({ source, enabled, runs: runs.length, reviews: reviews.length });
  runs.forEach((run: unknown, index: number) => recordFixRun(run, `${source}.runs[${index}]`, state));
  // Past decisions are evidence to inspect. They do not count as current outcomes.
  recordFindings(reviews, source + '.reviews', state);
}

function declaredChecker(finding: unknown): unknown {
  return isRecord(finding) ? finding.checker : undefined;
}

function recordStandaloneScan(report: JsonRecord, source: string, state: VerifyState, selectedChecker?: string): void {
  const findings = requireArray(report.findings, source + '.findings');
  let checker: string | undefined = selectedChecker;
  if ('checker' in report) {
    checker = checkerNamed(report.checker);
    if (!checker || (selectedChecker && checker !== selectedChecker))
      throw new Error(source + ' declares an unknown checker or disagrees with --checker.');
  }
  if (!checker) {
    const declared = new Set(findings.map((finding) => checkerNamed(declaredChecker(finding))));
    if (!declared.size || declared.has(undefined))
      throw new Error(source + ' needs --checker perf|rel|maint|sec|a11y for an unlabelled standalone scan.');
  }
  if (hasSkippedFiles(report, source)) {
    const checkers = checker ? [checker] : new Set(findings.map((finding) => checkerNamed(declaredChecker(finding))));
    for (const name of checkers) if (name) state.unavailable.push({ source, checker: name });
  }
  recordFindings(findings, source + '.findings', state, { checker, locations: new Map() });
}

// `agent triage --json` names its checkers, so an empty finding list is still a complete review of them, and the
// checkers it could not cover are unavailable.
function triageCheckers(value: unknown, source: string): string[] {
  return requireArray(value, source).map((name) => {
    const checker = checkerNamed(name);
    if (!checker) throw new Error(source + ' names an unknown checker: ' + String(name));
    return checker;
  });
}

function recordTriage(report: JsonRecord, source: string, state: VerifyState, selectedChecker?: string): void {
  if ('version' in report && report.version !== 1)
    throw new Error(source + ' has an unsupported triage report version. Expected version 1.');
  const checkers = triageCheckers(report.checkers, source + '.checkers');
  const incomplete = triageCheckers(report.incompleteCheckers, source + '.incompleteCheckers');
  if (!checkers.length || incomplete.some((checker) => !checkers.includes(checker)))
    throw new Error(source + ' has an invalid checker selection.');
  if (selectedChecker && checkers.some((checker) => checker !== selectedChecker))
    throw new Error(source + ' covers checkers other than --checker ' + selectedChecker + '.');
  const unavailable = unattributedTriageSkips(report, source, incomplete) ? checkers : incomplete;
  for (const checker of unavailable) state.unavailable.push({ source, checker });
  const findings = recordFindings(report.findings, source + '.findings', state, { locations: new Map() });
  if (findings.some((finding) => !checkers.includes(checkerNamed(declaredChecker(finding)) ?? '')))
    throw new Error(source + ' contains a finding outside its checkers.');
}

function unattributedTriageSkips(report: JsonRecord, source: string, incomplete: readonly string[]): boolean {
  // Earlier reports only counted skipped files across all checkers. Never treat an unassigned skip as clean.
  const skipped = hasSkippedFiles(report, source);
  const attribution = report.skippedFilesByChecker;
  if (attribution === undefined) return skipped;
  if (!isRecord(attribution)) throw new Error(source + ' has invalid skipped file counts.');
  let total = 0;
  for (const [checker, count] of Object.entries(attribution)) {
    if (!incomplete.includes(checker) || typeof count !== 'number' || !Number.isSafeInteger(count) || count <= 0)
      throw new Error(source + ' has invalid skipped file counts.');
    total += count;
  }
  if (total !== report.skippedFiles) throw new Error(source + ' has inconsistent skipped file counts.');
  return false;
}

function hasSkippedFiles(report: JsonRecord, source: string): boolean {
  const skipped = report.skippedFiles;
  if (skipped === undefined) return false;
  if (typeof skipped === 'number' && Number.isSafeInteger(skipped) && skipped >= 0) return skipped > 0;
  if (Array.isArray(skipped)) return skipped.length > 0;
  throw new Error(source + '.skippedFiles must be a nonnegative count or an array.');
}

/** An incomplete checker carries its failing exit code, or the reason it left source files out, with or without a report. */
function isValidIncompleteCoverage(detail: JsonRecord): boolean {
  if (detail.status !== 'incomplete') return false;
  if ('reason' in detail) return detail.reason === noSourceConfigReason && !('exitCode' in detail);
  return Number.isInteger(detail.exitCode) && Number(detail.exitCode) >= 2;
}

function notApplicableReason(checker: string, detail: JsonRecord): string | undefined {
  if (detail.status !== 'not-applicable' || 'exitCode' in detail) return;
  if (checker === 'a11y' && detail.reason === 'no-frontend-sources') return detail.reason;
  if (checker === 'maint' && detail.reason === 'no-supported-sources') return detail.reason;
}

function combinedCoverage(report: JsonRecord, source: string): JsonRecord {
  const coverage = report._coverage === undefined ? {} : report._coverage;
  if (!isRecord(coverage) || Object.keys(coverage).some((name) => !checkerNamed(name) || !Object.hasOwn(report, name)))
    throw new Error(source + ' declares coverage for an unknown or absent checker.');
  return coverage;
}

function recordCombinedScan(report: JsonRecord, source: string, state: VerifyState, checkCwd?: string): void {
  const coverage = combinedCoverage(report, source);
  const locations = new Map<string, FindingLocation>();
  for (const [name, result] of Object.entries(report)) {
    if (name === '_coverage') continue;
    // Unused-dismissal comments are reported alongside the checkers; they are cleanup, not findings to review.
    if (name === 'unusedDismissals') {
      requireArray(result, source + '.unusedDismissals');
      continue;
    }
    const checker = checkerNamed(name);
    if (!checker) throw new Error(source + ' has an unrecognized checker: ' + name);
    const detail = coverage[name];
    if (detail !== undefined) {
      if (!isRecord(detail)) throw new Error(source + ' has invalid coverage for ' + name);
      const reason = result === null ? notApplicableReason(checker, detail) : undefined;
      if (reason) {
        state.notApplicable.push({ source, checker, reason });
        continue;
      }
      if (!isValidIncompleteCoverage(detail)) throw new Error(source + ' has invalid coverage for ' + name);
    }
    if (result === null || detail !== undefined || (isRecord(result) && hasSkippedFiles(result, source + '.' + name)))
      state.unavailable.push({ source, checker });
    // Maintainability already reports paths relative to the checked directory. Other checkers use the caller's cwd.
    if (result !== null)
      recordFindings(isRecord(result) ? result.findings : undefined, source + '.' + name + '.findings', state, {
        checker,
        fileBase: checker === 'maint' ? undefined : checkCwd,
        locations,
      });
  }
}

function readReport(document: unknown, source: string, saving = false) {
  if (!isRecord(document)) throw new Error(source + ' must be a report object.');
  let report = document;
  let command: 'check' | 'fix' | undefined;
  let checkCwd: string | undefined;
  if (
    ('version' in document && 'command' in document) ||
    ('report' in document && ('version' in document || 'command' in document))
  ) {
    if (document.version !== 1)
      throw new Error(source + ' has an unsupported saved review event version. Expected version 1.');
    if (!isReviewEvent(document))
      throw new Error(source + ' has an invalid saved review event. Expected a check or fix, directory and report.');
    if (saving && path.relative(fs.realpathSync(process.cwd()), fs.realpathSync(document.directory)))
      throw new Error(
        source + ' belongs to a different directory. Run --save in the project that produced the report.',
      );
    command = document.command;
    if (saving && command === 'check') checkCwd = document.cwd;
    report = document.report;
  }
  const exitCode = command && document.exitCode;
  if (exitCode !== undefined && (typeof exitCode !== 'number' || !Number.isSafeInteger(exitCode) || exitCode < 0))
    throw new Error(source + ' has an invalid saved review event exit code.');
  return { command, checkCwd, report, failed: exitCode !== undefined && exitCode >= 2 };
}

function recordReport(document: unknown, source: string, state: VerifyState, selectedChecker?: string): void {
  const parsed = readReport(document, source, state.saving);
  const unavailableBefore = state.unavailable.length;
  const failuresBefore = state.failedApplications.length;
  recordContents(parsed, source, state, selectedChecker);
  // A fix can exit 2 for an individual failed edit. Its ID already requires a review outcome.
  if (parsed.command === 'fix' && state.failedApplications.length > failuresBefore) return;
  // Older events may carry only an overall failure. Keep precise per-checker coverage when available.
  if (!parsed.failed || state.unavailable.length !== unavailableBefore) return;
  const { report } = parsed;
  const checkers = new Set(Object.keys(report).map(checkerNamed));
  if (Array.isArray(report.checkers)) for (const name of report.checkers) checkers.add(checkerNamed(name));
  if (Array.isArray(report.findings)) {
    checkers.add(checkerNamed(report.checker));
    for (const finding of report.findings) checkers.add(checkerNamed(declaredChecker(finding)));
  }
  checkers.delete(undefined);
  if (!checkers.size) checkers.add(selectedChecker ?? 'unknown');
  for (const checker of checkers) if (checker) state.unavailable.push({ source, checker });
}

function recordContents(
  { command, checkCwd, report }: ReturnType<typeof readReport>,
  source: string,
  state: VerifyState,
  selectedChecker?: string,
): void {
  const isHistory = 'runs' in report || 'enabled' in report;
  const isFix = 'applied' in report || 'manual' in report || 'pendingReview' in report || 'notApplied' in report;
  const isScan = Object.keys(report).some((name) => checkerNames.has(name));
  const isStandalone = 'findings' in report;
  if ((command === 'check' && !isScan && !isStandalone) || (command === 'fix' && !isFix))
    throw new Error(source + ' has a saved review report that does not match its ' + command + ' command.');
  if ([isHistory, isFix, isScan, isStandalone].filter(Boolean).length !== 1)
    throw new Error(source + ' must contain one scan, fix or history report.');
  if ('_coverage' in report && !isScan) throw new Error(source + ' declares coverage outside a combined scan.');
  // A damaged triage report must not pass as a standalone scan with its incomplete checkers ignored.
  if (isStandalone && ('checkers' in report || 'incompleteCheckers' in report || 'skippedFilesByChecker' in report)) {
    recordTriage(report, source, state, selectedChecker);
    return;
  }
  if (isStandalone) {
    recordStandaloneScan(report, source, state, selectedChecker);
    return;
  }
  if (isHistory) {
    recordHistory(report, source, { ...state, expected: state.historical });
    return;
  }
  if (isFix) {
    if (!command && isDirectFix(report)) recordDirectFix(report, source, state, selectedChecker);
    else recordFixRun(report, source, state, selectedChecker);
    return;
  }
  recordCombinedScan(report, source, state, checkCwd);
}

function reviewCoverage(state: VerifyState, outcomes: readonly unknown[]): CoverageResult {
  const byFinding = new Map<string, JsonRecord[]>();
  const invalid: InvalidOutcome[] = [];
  const unexpected: FindingIdentity[] = [];
  for (const [index, outcome] of outcomes.entries()) {
    const item = identity(outcome);
    if (!item || !isRecord(outcome)) {
      invalid.push({ index, reason: 'Expected a recognized checker and a nonempty id.' });
      continue;
    }
    const key = JSON.stringify(item);
    if (!byFinding.has(key)) byFinding.set(key, []);
    byFinding.get(key)?.push(outcome);
    if (!state.expected.has(key)) unexpected.push(item);
    if (!isStatus(outcome.status) || !hasEvidence(outcome.evidence)) {
      invalid.push({ index, ...item, reason: 'Use a documented status and specific evidence.' });
    }
  }
  const missing: ExpectedFinding[] = [];
  const duplicates: CoverageResult['duplicates'] = [];
  const counts = Object.fromEntries(statuses.map((status) => [status, 0]));
  for (const [key, rows] of byFinding) {
    const [first] = rows;
    if (rows.length > 1) duplicates.push({ ...identity(first), count: rows.length });
    else if (state.expected.has(key) && isStatus(first.status) && hasEvidence(first.evidence)) counts[first.status]++;
  }
  for (const [key, item] of state.expected) if (!byFinding.has(key)) missing.push(item);
  const complete = [state.unavailable, missing, duplicates, unexpected, invalid].every(
    (issues: readonly unknown[]) => !issues.length,
  );
  return {
    complete: complete && state.history.every((history) => history.enabled),
    expected: state.expected.size,
    reviewed: Object.values(counts).reduce((sum, count) => sum + count, 0),
    counts,
    missing,
    duplicates,
    unexpected,
    invalid,
    unavailable: state.unavailable,
    ...(state.notApplicable.length > 0 && { notApplicable: state.notApplicable }),
    failedApplications: state.failedApplications,
    history: state.history,
  };
}

function decisionFor(state: VerifyState, outcome: unknown): ReviewOutcome {
  const expected = state.expected.get(JSON.stringify(identity(outcome)));
  if (!expected || !isRecord(outcome)) throw new Error('Cannot save an outcome that matches no expected finding.');
  return { ...expected, status: String(outcome.status), evidence: String(outcome.evidence).trim() };
}

function runAgentVerify(args: string[]): number {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: {
      outcomes: { type: 'string' },
      checker: { type: 'string', multiple: true },
      save: { type: 'boolean' },
      help: { type: 'boolean', short: 'h' },
    },
  });
  if (values.help) {
    console.log(usage);
    return 0;
  }
  if (!values.outcomes || !positionals.length) throw new Error(usage);
  const selectedChecker = checkerNamed(values.checker?.[0]);
  if (values.checker && (!selectedChecker || values.checker.length !== 1))
    throw new Error('Pass one checker name to --checker: perf, rel, maint, sec or a11y.');
  const outcomesDocument = readJson(values.outcomes);
  const outcomes = requireArray(
    isRecord(outcomesDocument) ? outcomesDocument.outcomes : undefined,
    values.outcomes + '.outcomes',
  );
  const state: VerifyState = {
    saving: values.save,
    expected: new Map(),
    historical: new Map(),
    notApplicable: [],
    unavailable: [],
    failedApplications: [],
    history: [],
  };
  for (const report of positionals) recordReport(readJson(report), report, state, selectedChecker);
  // A stable id survives edits above a finding. Historical coordinates and hashes belong to the earlier source.
  for (const [key, previous] of state.historical) {
    const current = state.expected.get(key);
    if (!current?.file) state.expected.set(key, { ...previous, ...current });
  }
  const result = reviewCoverage(state, outcomes);
  if (values.save && result.complete) {
    const decisions = outcomes.map((outcome: unknown) => decisionFor(state, outcome));
    primeVerdictContexts(
      decisions.flatMap(({ file, line, column }) =>
        file === undefined ? [] : [{ file: path.resolve(file), line, column }],
      ),
    );
    result.saved = saveReviewOutcomes(process.cwd(), decisions);
  }
  console.log(JSON.stringify(result, null, 2));
  return result.complete ? 0 : 1;
}

export { readJson, runAgentVerify };
