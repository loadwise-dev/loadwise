// Runner helpers for score-corpus: combined/per-pillar execution, tiered repo partitioning,
// and saved report serialization.
import fs from 'node:fs';
import path from 'node:path';
import { MAX_OUTPUT_BYTES, spawnCaptured } from './bounded-spawn.js';
import { PILLARS } from './scorecard.js';
import { digest } from './score-corpus-evidence.js';
import { workspaceArguments } from './score-corpus-scope.js';
import type { RepoScope } from './score-corpus-scope.js';
import { reportedSkipCount } from '../lib/shared/reporting/scan-response.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import type { UnitTiming } from './score-corpus-timings.js';

export interface ScoredFinding {
  ruleId: string;
  file: string;
  line: number;
  contextualReason?: string;
}

export interface ParsedScan {
  engine?: string;
  findings: ScoredFinding[];
  skippedFiles: number;
  unparsedFiles?: string[];
  standaloneOnly?: boolean;
  savedPaths?: ReportPaths;
  incompleteReason?: string;
  scope?: RepoScope;
}

interface ReportPaths {
  workingDir: string;
  repoDir: string;
}

export const STANDALONE_RELIABILITY_RULE = 'swallowed-error';

export interface CorpusRepo {
  name: string;
  commit: string;
}

export function validCorpusName(name: unknown): name is string {
  return typeof name === 'string' && /^[A-Za-z0-9_-][A-Za-z0-9._-]*$/.test(name);
}

export interface UnitOutput {
  name: string;
  pillar: string;
  scan: ParsedScan | null;
}

// Slowest first (n8n took about 800 s of a 25-minute run), so a parallel heavy lane starts the
// longest scan before the others.
const HEAVY_REPO_ORDER = ['n8n', 'strapi', 'medusa', 'cal.com'];
export const HEAVY_REPOS = new Set(HEAVY_REPO_ORDER);

export function partitionRepos(repos: readonly CorpusRepo[]): { light: CorpusRepo[]; heavy: CorpusRepo[] } {
  const light: CorpusRepo[] = [];
  const heavy: CorpusRepo[] = [];
  for (const repo of repos) {
    if (HEAVY_REPOS.has(repo.name)) heavy.push(repo);
    else light.push(repo);
  }
  heavy.sort((left, right) => HEAVY_REPO_ORDER.indexOf(left.name) - HEAVY_REPO_ORDER.indexOf(right.name));
  return { light, heavy };
}

/**
 * Runs the light tasks in a pool of `concurrency`. Without `heavyConcurrency` the heavy tasks then run
 * one at a time, which keeps peak memory to one heavy scan. With it they run in their own pool of that
 * size alongside the light pool, which finishes sooner on machines with the memory for it.
 */
export async function runTiered<Result>(
  light: readonly (() => Promise<Result>)[],
  heavy: readonly (() => Promise<Result>)[],
  concurrency: number,
  heavyConcurrency: number | undefined,
): Promise<Result[]> {
  if (heavyConcurrency === undefined) return [...(await runPool(light, concurrency)), ...(await runPool(heavy, 1))];
  const [lightResults, heavyResults] = await Promise.all([
    runPool(light, concurrency),
    runPool(heavy, heavyConcurrency),
  ]);
  return [...lightResults, ...heavyResults];
}

const incompleteExitCode = 2;
const skippedFilesExitReason = `incomplete scan (exit status ${incompleteExitCode})`;
const invalidFindingsReason = 'incomplete scan (invalid checker findings)';

function incompleteExitReason(status: number | null, combined: boolean): string | undefined {
  // Combined check exit code 2 aggregates failures already represented in each pillar's coverage.
  if (status === 0 || status === 1 || (combined && status === incompleteExitCode)) return;
  return `incomplete scan (exit status ${status ?? 'signal'})`;
}

// These reporters identify file-local parser failures separately from an aborted checker.
function unparsedSourceFiles(pillar: string, skipped: unknown): string[] | undefined {
  if ((pillar !== 'maint' && pillar !== 'rel') || !Array.isArray(skipped) || !skipped.length) return;
  const files: string[] = [];
  for (const entry of skipped) {
    if (typeof entry?.file !== 'string' || typeof entry?.reason !== 'string') return;
    const reason = entry.reason.trim();
    const parserFailure =
      pillar === 'maint'
        ? /^\d+:\d+\s+\S|^The file exceeds the \w+ parser size limit\.$|^Could not verify this file with the \w+ parser\.$/.test(
            reason,
          )
        : /\(\d+,\d+\):?\s+\S/.test(reason);
    if (!parserFailure) return;
    files.push(entry.file);
  }
  return files;
}

function readReportPaths(paths: Partial<ReportPaths> | undefined): ReportPaths | undefined {
  const { workingDir, repoDir } = paths ?? {};
  if (typeof workingDir !== 'string' || typeof repoDir !== 'string') return;
  const flavor = path.posix.isAbsolute(workingDir) ? path.posix : path.win32;
  if (flavor.isAbsolute(workingDir) && flavor.isAbsolute(repoDir)) return { workingDir, repoDir };
}

interface CorpusReport extends Record<string, unknown> {
  _coverage?: Record<string, { status?: unknown; exitCode?: unknown; reason?: unknown } | undefined>;
  _corpusIncompleteReason?: unknown;
  _corpusPaths?: Partial<ReportPaths>;
  _corpusScope?: unknown;
}

function decodeCorpusReport(text: string): CorpusReport | null {
  if (!text.trim()) return null;
  const report: unknown = JSON.parse(text);
  if (!isRecord(report)) throw new Error('checker report is not a JSON object');
  return report;
}

function isScoredFinding(finding: unknown): finding is ScoredFinding {
  return (
    isRecord(finding) &&
    typeof finding.ruleId === 'string' &&
    finding.ruleId.trim() !== '' &&
    typeof finding.file === 'string' &&
    finding.file.trim() !== '' &&
    typeof finding.line === 'number' &&
    Number.isSafeInteger(finding.line) &&
    finding.line > 0
  );
}

export function parseScan(
  text: string,
  pillar: string,
  status: number | null = 0,
  combined = false,
): ParsedScan | null {
  return parsePillar(decodeCorpusReport(text), pillar, status, combined);
}

function parsePillar(
  report: CorpusReport | null,
  pillar: string,
  status: number | null,
  combined: boolean,
): ParsedScan | null {
  const savedPaths = readReportPaths(report?._corpusPaths);
  const section = report?.[PILLARS[pillar]];
  const coverage = report?._coverage?.[PILLARS[pillar]];
  const savedExit = report?._corpusIncompleteReason;
  const savedExitReason =
    savedExit === undefined
      ? undefined
      : typeof savedExit === 'string' && savedExit.trim()
        ? savedExit
        : 'incomplete scan (invalid saved exit evidence)';
  const exitReason = incompleteExitReason(status, combined);
  // Skipped checkers emit null. Older saved reports replace null with an empty findings array.
  if (
    !exitReason &&
    (!savedExitReason || savedExitReason === invalidFindingsReason || savedExitReason === skippedFilesExitReason) &&
    (section === null || (isRecord(section) && Array.isArray(section.findings) && section.findings.length === 0))
  ) {
    if (pillar === 'a11y' && coverage?.status === 'not-applicable' && coverage.reason === 'no-frontend-sources')
      return { findings: [], skippedFiles: 0, incompleteReason: 'not applicable (no frontend sources)' };
    if (pillar === 'maint' && coverage?.status === 'not-applicable' && coverage.reason === 'no-supported-sources')
      return { findings: [], skippedFiles: 0, incompleteReason: 'not applicable (no supported sources)' };
    if (coverage?.status === 'incomplete' && coverage.reason === 'no-source-config')
      return { findings: [], skippedFiles: 0, incompleteReason: 'incomplete scan (no source configuration)' };
  }
  if (!isRecord(section) || !Array.isArray(section.findings) || !section.findings.every(isScoredFinding)) {
    const reason =
      savedExitReason ??
      exitReason ??
      (status === incompleteExitCode ? skippedFilesExitReason : undefined) ??
      (section === undefined ? undefined : invalidFindingsReason);
    if (reason) return { findings: [], skippedFiles: 0, incompleteReason: reason };
    return null;
  }
  const skipped = section.skippedFiles;
  const engine = typeof section.engine === 'string' ? section.engine : undefined;
  const skippedFiles = reportedSkipCount(skipped);
  if (skippedFiles === undefined)
    return {
      findings: [],
      skippedFiles: 0,
      incompleteReason: savedExitReason ?? exitReason ?? 'incomplete scan (invalid skipped file count)',
    };
  const skippedFilesCoverage = coverage?.status === 'incomplete' && coverage.exitCode === incompleteExitCode;
  const scannedFiles = section.scannedFiles;
  // Reliability's reported file count excludes the standalone JavaScript/TypeScript sweep.
  const standaloneOnly =
    pillar === 'rel' &&
    scannedFiles === 0 &&
    section.findings.some(({ ruleId }) => ruleId === STANDALONE_RELIABILITY_RULE);
  const unparsedFiles = unparsedSourceFiles(pillar, skipped);
  // Maint reports its source inventory size, which includes its parser skips.
  const skippedInventoryFiles = pillar === 'maint' ? new Set(unparsedFiles).size : 0;
  const recoverable =
    unparsedFiles &&
    ((typeof scannedFiles === 'number' && scannedFiles > skippedInventoryFiles) || standaloneOnly) &&
    (!coverage || skippedFilesCoverage) &&
    (!exitReason || (skippedFilesCoverage && exitReason === skippedFilesExitReason)) &&
    (!savedExitReason || (skippedFilesCoverage && savedExitReason === skippedFilesExitReason));
  if (recoverable) {
    return {
      ...(engine && { engine }),
      findings: section.findings,
      skippedFiles,
      unparsedFiles,
      ...(standaloneOnly && { standaloneOnly }),
      ...(savedPaths && { savedPaths }),
    };
  }

  const fileNote =
    skippedFiles > 0 ? `incomplete scan (${skippedFiles} skipped file${skippedFiles === 1 ? '' : 's'})` : undefined;
  const incompleteReason =
    (exitReason !== skippedFilesExitReason ? exitReason : undefined) ??
    (savedExitReason !== skippedFilesExitReason ? savedExitReason : undefined) ??
    fileNote ??
    exitReason ??
    savedExitReason ??
    (coverage ? 'incomplete scan (coverage marked incomplete)' : undefined);
  return {
    ...(engine && { engine }),
    findings: section.findings,
    skippedFiles,
    incompleteReason,
    ...(!incompleteReason && savedPaths && { savedPaths }),
  };
}

export function parseCombinedScan(text: string, status: number | null = 0): Record<string, ParsedScan | null> {
  const report = decodeCorpusReport(text);
  const results: Record<string, ParsedScan | null> = {};
  for (const pillar of Object.keys(PILLARS)) {
    results[pillar] = parsePillar(report, pillar, status, true);
  }
  return results;
}

interface SaveReportOptions {
  onlyPillar?: string;
  pillars?: readonly string[];
  status?: number | null;
  paths?: ReportPaths;
  scope?: RepoScope;
}

export function writeSavedReports(directory: string, repo: string, rawJson: string, options?: SaveReportOptions): void {
  writeReportObject(directory, repo, decodeCorpusReport(rawJson), options);
}

function writeReportObject(
  directory: string,
  repo: string,
  parsed: CorpusReport | null,
  { onlyPillar, pillars = Object.keys(PILLARS), status = 0, paths, scope }: SaveReportOptions = {},
): void {
  fs.mkdirSync(directory, { recursive: true });
  const selected = onlyPillar ? [onlyPillar] : pillars;
  for (const pillar of selected) {
    const key = PILLARS[pillar];
    const section = parsed?.[key];
    const file = path.join(directory, `${repo}.${pillar}.json`);
    const failedAttempt = path.join(directory, `${repo}.${pillar}.failed.json`);
    const scan = parsePillar(parsed, pillar, status, onlyPillar === undefined);
    if (!scan) {
      fs.rmSync(file, { force: true });
      fs.rmSync(failedAttempt, { force: true });
      continue;
    }
    const payload: Record<string, unknown> = { [key]: section ?? { findings: [] } };
    if (paths) payload._corpusPaths = paths;
    if (scope) payload._corpusScope = scope;
    const coverage = parsed?._coverage?.[key];
    if (coverage) payload._coverage = { [key]: coverage };
    if (scan.incompleteReason) {
      // A failed attempt controls replay while the last completed report stays available.
      payload._corpusIncompleteReason = scan.incompleteReason;
      fs.writeFileSync(failedAttempt, JSON.stringify(payload));
      continue;
    }
    fs.writeFileSync(file, JSON.stringify(payload));
    fs.rmSync(failedAttempt, { force: true });
  }
}

export function readFromDirectory(
  directory: string,
  repo: string,
  pillar: string,
  expectedDigest?: string | null,
): ParsedScan | null {
  // Legacy directories have no index. With an index, skip stale successes and failures alike.
  if (expectedDigest === null) return null;
  const failedAttempt = path.join(directory, `${repo}.${pillar}.failed.json`);
  const file = fs.existsSync(failedAttempt) ? failedAttempt : path.join(directory, `${repo}.${pillar}.json`);
  if (!fs.existsSync(file))
    return expectedDigest ? { findings: [], skippedFiles: 0, incompleteReason: 'missing recorded report' } : null;
  const body = fs.readFileSync(file, 'utf8');
  if (expectedDigest && digest(body) !== expectedDigest)
    return { findings: [], skippedFiles: 0, incompleteReason: 'saved report differs from the recorded run' };
  const report = decodeCorpusReport(body);
  const scan = parsePillar(report, pillar, 0, false);
  if (file === failedAttempt && !scan?.incompleteReason)
    return { findings: [], skippedFiles: 0, incompleteReason: 'invalid saved failure report' };
  if (!scan) return { findings: [], skippedFiles: 0, incompleteReason: 'invalid saved report' };
  const scope = readSavedScope(report?._corpusScope);
  return scope ? { ...scan, scope } : scan;
}

function readSavedScope(saved: unknown): RepoScope | undefined {
  if (!isRecord(saved)) return undefined;
  if (
    saved.mode === 'labelled' &&
    Array.isArray(saved.workspaces) &&
    saved.workspaces.every((entry) => typeof entry === 'string')
  )
    return {
      mode: 'labelled',
      workspaces: saved.workspaces,
      ...(Array.isArray(saved.uncoveredFiles) && { uncoveredFiles: saved.uncoveredFiles.map(String) }),
    };
  if (saved.mode === 'full' && typeof saved.reason === 'string') return { mode: 'full', reason: saved.reason };
  return undefined;
}

export interface RunLoadwiseOptions {
  loadwiseDir: string;
  repoDir: string;
  repoName: string;
  saveReportsDir?: string;
  maxOutputBytes?: number;
  scope?: RepoScope;
}

interface CorpusCheckRequest {
  loadwiseDir: string;
  repoDir: string;
  pillars: readonly string[];
  label: string;
  maxOutputBytes: number;
  scope?: RepoScope;
}

// The Go notice can span chunks or follow the retained stderr prefix. Keep only
// enough bytes to recognize a full notice, including the bounded duration text.
const gitTimeoutNotice =
  /Git timed out: [^\r\n]{1,96}\. The scan is incomplete, so findings may be missing\. Run it again\./;
const noticeOverlapBytes = 192;

export function createGitTimeoutDetector() {
  let tail = '';
  return (chunk: Buffer) => {
    const output = tail + chunk.toString('latin1');
    tail = output.slice(-noticeOverlapBytes);
    return gitTimeoutNotice.test(output) ? 'incomplete scan (Git timed out)' : undefined;
  };
}

async function captureCorpusCheck({ loadwiseDir, repoDir, pillars, label, maxOutputBytes, scope }: CorpusCheckRequest) {
  const cliPath = path.join(loadwiseDir, 'dist', 'bin', 'loadwise.js');
  try {
    const { stdout, stderrNotice, status } = await spawnCaptured(
      process.execPath,
      [
        cliPath,
        'check',
        repoDir,
        '--only',
        pillars.join(','),
        '--json',
        '--include-contextual',
        ...workspaceArguments(scope),
      ],
      loadwiseDir,
      label,
      { maxOutputBytes, detectNotice: createGitTimeoutDetector() },
    );
    const report = decodeCorpusReport(stdout);
    // A shared Git timeout invalidates the inventory even if a checker also
    // lists individual parse skips. Keep the cause without saving raw stderr.
    if (report && status === incompleteExitCode && stderrNotice) report._corpusIncompleteReason ??= stderrNotice;
    return { report, status };
  } catch (error) {
    // Preserve a failed unit and let the other scheduled repositories finish.
    const failed = Object.fromEntries(pillars.map((pillar) => [PILLARS[pillar], { findings: [] }]));
    const reason = error instanceof Error ? error.message : String(error);
    const report: CorpusReport = { ...failed, _corpusIncompleteReason: reason };
    return { report, status: 0 };
  }
}

export async function runLoadwiseCombinedAsync({
  loadwiseDir,
  repoDir,
  repoName,
  saveReportsDir,
  maxOutputBytes = MAX_OUTPUT_BYTES,
  pillars = Object.keys(PILLARS),
  scope,
}: RunLoadwiseOptions & { pillars?: readonly string[] }): Promise<{ outputs: UnitOutput[]; timing: UnitTiming }> {
  const label = `loadwise check on ${repoDir}`;
  const started = performance.now();
  const { report, status } = await captureCorpusCheck({
    loadwiseDir,
    repoDir,
    pillars,
    label,
    maxOutputBytes,
    scope,
  });
  const ms = Math.round(performance.now() - started);
  if (saveReportsDir)
    writeReportObject(saveReportsDir, repoName, report, {
      pillars,
      status,
      paths: { workingDir: path.resolve(loadwiseDir), repoDir: path.resolve(repoDir) },
      scope,
    });
  const outputs = pillars.map((pillar) => ({
    name: repoName,
    pillar,
    scan: parsePillar(report, pillar, status, true),
  }));
  return { outputs, timing: { repo: repoName, pillar: 'combined', ms } };
}

export async function runLoadwisePillarAsync({
  loadwiseDir,
  repoDir,
  repoName,
  pillar,
  saveReportsDir,
  maxOutputBytes = MAX_OUTPUT_BYTES,
  scope,
}: RunLoadwiseOptions & { pillar: string }): Promise<{ output: UnitOutput; timing: UnitTiming }> {
  const label = `loadwise ${pillar} on ${repoDir}`;
  const started = performance.now();
  const { report, status } = await captureCorpusCheck({
    loadwiseDir,
    repoDir,
    pillars: [pillar],
    label,
    maxOutputBytes,
    scope,
  });
  const ms = Math.round(performance.now() - started);
  if (saveReportsDir)
    writeReportObject(saveReportsDir, repoName, report, {
      onlyPillar: pillar,
      status,
      paths: { workingDir: path.resolve(loadwiseDir), repoDir: path.resolve(repoDir) },
      scope,
    });
  return {
    output: { name: repoName, pillar, scan: parsePillar(report, pillar, status, false) },
    timing: { repo: repoName, pillar, ms },
  };
}

export async function runPool<Result>(
  tasks: readonly (() => Promise<Result>)[],
  concurrency: number,
): Promise<Result[]> {
  const results: Result[] = [];
  let next = 0;
  async function worker(): Promise<void> {
    while (next < tasks.length) {
      const index = next++;
      results[index] = await tasks[index]();
    }
  }
  const count = Math.max(1, Math.min(concurrency, tasks.length));
  await Promise.all(Array.from({ length: count }, worker));
  return results;
}
