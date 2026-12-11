// Runner helpers for score-corpus: combined/per-pillar execution, tiered repo partitioning,
// and saved report serialization.
import fs from 'node:fs';
import path from 'node:path';
import { MAX_OUTPUT_BYTES, spawnCaptured } from './bounded-spawn.js';
import { PILLARS } from './scorecard.js';
import type { UnitTiming } from './score-corpus-timings.js';

export interface ScoredFinding {
  ruleId: string;
  file: string;
  line: number;
  contextualReason?: string;
}

export interface ParsedScan {
  findings: ScoredFinding[];
  skippedFiles: number;
  unparsedFiles?: string[];
  standaloneOnly?: boolean;
  savedPaths?: ReportPaths;
  incompleteReason?: string;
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

type CorpusReport = Record<
  string,
  { findings?: ScoredFinding[]; skippedFiles?: unknown; scannedFiles?: unknown } | undefined
> & {
  _coverage?: Record<string, { status?: unknown; exitCode?: unknown } | undefined>;
  _corpusIncompleteReason?: unknown;
  _corpusPaths?: Partial<ReportPaths>;
};

export function parseScan(
  text: string,
  pillar: string,
  status: number | null = 0,
  combined = false,
): ParsedScan | null {
  const report: CorpusReport | null = text.trim() ? JSON.parse(text) : null;
  return parsePillar(report, pillar, status, combined);
}

function parsePillar(
  report: CorpusReport | null,
  pillar: string,
  status: number | null,
  combined: boolean,
): ParsedScan | null {
  const savedPaths = readReportPaths(report?._corpusPaths);
  const section = report?.[PILLARS[pillar]];
  if (!Array.isArray(section?.findings)) return null;
  const skipped = section.skippedFiles;
  const skippedFiles = Array.isArray(skipped) ? skipped.length : typeof skipped === 'number' ? skipped : 0;
  const coverage = report?._coverage?.[PILLARS[pillar]];
  const skippedFilesCoverage = coverage?.status === 'incomplete' && coverage.exitCode === incompleteExitCode;
  const savedExit = report?._corpusIncompleteReason;
  const savedExitReason =
    savedExit === undefined
      ? undefined
      : typeof savedExit === 'string' && savedExit.trim()
        ? savedExit
        : 'incomplete scan (invalid saved exit evidence)';
  const exitReason = incompleteExitReason(status, combined);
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
    (coverage ? 'incomplete scan (coverage marked incomplete)' : (exitReason ?? savedExitReason));
  return {
    findings: section.findings,
    skippedFiles,
    incompleteReason,
    ...(!incompleteReason && savedPaths && { savedPaths }),
  };
}

export function parseCombinedScan(text: string, status: number | null = 0): Record<string, ParsedScan | null> {
  const report: CorpusReport | null = text.trim() ? JSON.parse(text) : null;
  const results: Record<string, ParsedScan | null> = {};
  for (const pillar of Object.keys(PILLARS)) {
    results[pillar] = parsePillar(report, pillar, status, true);
  }
  return results;
}

export function writeSavedReports(
  directory: string,
  repo: string,
  rawJson: string,
  {
    onlyPillar,
    pillars = Object.keys(PILLARS),
    status = 0,
    paths,
  }: {
    onlyPillar?: string;
    pillars?: readonly string[];
    status?: number | null;
    paths?: ReportPaths;
  } = {},
): void {
  fs.mkdirSync(directory, { recursive: true });
  const selected = onlyPillar ? [onlyPillar] : pillars;
  for (const pillar of selected) {
    fs.rmSync(path.join(directory, `${repo}.${pillar}.json`), { force: true });
  }
  if (!rawJson.trim()) return;
  const parsed: Record<string, unknown> = JSON.parse(rawJson);
  const coverage = parsed._coverage;
  const exitReason =
    typeof parsed._corpusIncompleteReason === 'string'
      ? parsed._corpusIncompleteReason
      : incompleteExitReason(status, onlyPillar === undefined);
  for (const pillar of selected) {
    const key = PILLARS[pillar];
    const section = parsed[key];
    if (section === undefined) continue;
    const payload: Record<string, unknown> = { [key]: section };
    if (exitReason) payload._corpusIncompleteReason = exitReason;
    if (paths) payload._corpusPaths = paths;
    if (coverage && typeof coverage === 'object' && key in coverage) {
      payload._coverage = { [key]: Object.getOwnPropertyDescriptor(coverage, key)?.value };
    }
    fs.writeFileSync(path.join(directory, `${repo}.${pillar}.json`), JSON.stringify(payload));
  }
}

export function readFromDirectory(directory: string, repo: string, pillar: string): ParsedScan | null {
  const file = path.join(directory, `${repo}.${pillar}.json`);
  return fs.existsSync(file) ? parseScan(fs.readFileSync(file, 'utf8'), pillar) : null;
}

export interface RunLoadwiseOptions {
  loadwiseDir: string;
  repoDir: string;
  repoName: string;
  saveReportsDir?: string;
  maxOutputBytes?: number;
}

async function captureCorpusCheck(
  loadwiseDir: string,
  repoDir: string,
  pillars: readonly string[],
  label: string,
  maxOutputBytes: number,
) {
  const cliPath = path.join(loadwiseDir, 'dist', 'bin', 'loadwise.js');
  try {
    return await spawnCaptured(
      process.execPath,
      [cliPath, 'check', repoDir, '--only', pillars.join(','), '--json', '--include-contextual'],
      loadwiseDir,
      label,
      maxOutputBytes,
    );
  } catch (error) {
    // Preserve a failed unit and let the other scheduled repositories finish.
    const failed = Object.fromEntries(pillars.map((pillar) => [PILLARS[pillar], { findings: [] }]));
    const reason = error instanceof Error ? error.message : String(error);
    const stdout = JSON.stringify({ ...failed, _corpusIncompleteReason: reason });
    return { stdout, status: 0 };
  }
}

export async function runLoadwiseCombinedAsync({
  loadwiseDir,
  repoDir,
  repoName,
  saveReportsDir,
  maxOutputBytes = MAX_OUTPUT_BYTES * 5,
  pillars = Object.keys(PILLARS),
}: RunLoadwiseOptions & { pillars?: readonly string[] }): Promise<{ outputs: UnitOutput[]; timing: UnitTiming }> {
  const label = `loadwise check on ${repoDir}`;
  const started = performance.now();
  const { stdout, status } = await captureCorpusCheck(loadwiseDir, repoDir, pillars, label, maxOutputBytes);
  const ms = Math.round(performance.now() - started);
  if (saveReportsDir)
    writeSavedReports(saveReportsDir, repoName, stdout, {
      pillars,
      status,
      paths: { workingDir: path.resolve(loadwiseDir), repoDir: path.resolve(repoDir) },
    });
  const byPillar = parseCombinedScan(stdout, status);
  const outputs = pillars.map((pillar) => ({
    name: repoName,
    pillar,
    scan: byPillar[pillar] ?? null,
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
}: RunLoadwiseOptions & { pillar: string }): Promise<{ output: UnitOutput; timing: UnitTiming }> {
  const label = `loadwise ${pillar} on ${repoDir}`;
  const started = performance.now();
  const { stdout, status } = await captureCorpusCheck(loadwiseDir, repoDir, [pillar], label, maxOutputBytes);
  const ms = Math.round(performance.now() - started);
  if (saveReportsDir)
    writeSavedReports(saveReportsDir, repoName, stdout, {
      onlyPillar: pillar,
      status,
      paths: { workingDir: path.resolve(loadwiseDir), repoDir: path.resolve(repoDir) },
    });
  return {
    output: { name: repoName, pillar, scan: parseScan(stdout, pillar, status) },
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
