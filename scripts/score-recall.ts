// Scores a built Loadwise CLI against bugs that real projects fixed (bench/corpus/recall/*.json). Each case is scanned
// at the commit before its fix, in a worktree of a mining clone, and counts as found when the case's rule reports within
// a few lines of the buggy line. With --post-fix the fix commit is scanned too (OSSF CVE benchmark style): a finding
// that is gone at the fixed location is "silent after fix", one that stays is a sign of an imprecise rule.
// Cases whose `covered` is "none" have no rule to find them; they are counted apart and never scored as a rule's miss.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { pillarOfRule } from '../lib/shared/rule-registry.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { compareText } from '../lib/shared/system/compare-text.js';
import {
  addWorktree,
  assertStrictlyInside,
  chooseCloneDirectory,
  cloneDirectoryName,
  ensureClone,
  git,
  gitObjectExists,
  removeWorktree,
  repoSlug,
} from './score-recall-git.js';
import { clusteredInterval, formatInterval, type Interval } from './score-corpus-intervals.js';

export { addWorktree, assertStrictlyInside, chooseCloneDirectory, cloneDirectoryName, removeWorktree, repoSlug };

export type Pillar = 'performance' | 'reliability' | 'maintainability' | 'security' | 'accessibility';
// not-applicable: the checker skipped the package (for example accessibility without frontend sources). It counts as a
// miss of the case for recall, but is listed apart from scan-error, with the coverage reason.
export type RecallOutcome = 'default' | 'contextual' | 'missed' | 'scan-error' | 'not-applicable';

export interface RecallCase {
  repo: string;
  url: string;
  commit: string;
  fixCommit: string;
  pillar: Pillar;
  ruleId: string;
  file: string;
  line: number;
  note: string;
  // Fields of the advisory and sampled case files; absent in cases.json, whose cases are all covered.
  source?: string;
  cwe?: string;
  covered?: string;
  class?: string;
  caseSet?: string;
}

export interface ReportedFinding {
  file?: string;
  line?: number;
  ruleId?: string;
  contextualReason?: string;
}

// silent: the finding is gone at the fixed location; persists: the same rule still reports there;
// file-removed: the fix deleted the file, so silence proves nothing.
// unjudged: the fix rewrote the line inside a replacement too wide to say where the old line went.
export type PostFixOutcome = 'silent' | 'persists' | 'file-removed' | 'unjudged' | 'scan-error';

export interface CaseResult {
  repo: string;
  caseSet?: string;
  fixCommit: string;
  pillar: Pillar;
  ruleId: string;
  file: string;
  line: number;
  outcome: RecallOutcome;
  nearestLine?: number;
  // Why a contextual-only match was held back from the default report.
  contextualReason?: string;
  // Other rules of the same checker reported near the case line, to show what a missed case was reported as instead.
  nearbyRuleIds?: string[];
  error?: string;
  notApplicableReason?: string;
  postFix?: PostFixOutcome;
  postFixLine?: number;
  postFixError?: string;
}

export type PillarSummary = Record<RecallOutcome | 'total', number>;

export interface PostFixSummary {
  checked: number;
  silent: number;
  persists: number;
  'file-removed': number;
  unjudged: number;
  'scan-error': number;
  // silent / (silent + persists); null when no case could be judged.
  silenceRate: number | null;
}

const LINE_TOLERANCE = 3;
const SCAN_TIMEOUT_MS = 15 * 60 * 1000;
const MAX_OUTPUT_BYTES = 1024 * 1024 * 1024;
const checkerFlags: Record<Pillar, string> = {
  performance: 'perf',
  reliability: 'rel',
  maintainability: 'maint',
  security: 'sec',
  accessibility: 'a11y',
};
const pillars: Pillar[] = ['performance', 'reliability', 'maintainability', 'security', 'accessibility'];

const toPosix = (file: string): string => file.replaceAll('\\', '/').replace(/^\.\//, '');

// Findings report paths relative to the scanned directory, and the case file is made relative to it too, so only an
// identical path is the same file: a suffix match would credit examples/src/a.ts for src/a.ts.
export function sameFile(findingFile: string, caseFileInScan: string): boolean {
  return toPosix(findingFile) === toPosix(caseFileInScan);
}

export function classifyCase(
  recallCase: Pick<RecallCase, 'ruleId' | 'line'>,
  caseFileInScan: string,
  findings: readonly ReportedFinding[],
  tolerance = LINE_TOLERANCE,
): { outcome: RecallOutcome; nearestLine?: number; contextualReason?: string } {
  const matches = findings
    .filter(
      (finding): finding is ReportedFinding & { line: number } =>
        finding.ruleId === recallCase.ruleId &&
        typeof finding.line === 'number' &&
        Math.abs(finding.line - recallCase.line) <= tolerance &&
        sameFile(finding.file ?? '', caseFileInScan),
    )
    .sort(
      (left, right) =>
        Math.abs(left.line - recallCase.line) - Math.abs(right.line - recallCase.line) || left.line - right.line,
    );
  const defaultMatch = matches.find((finding) => !finding.contextualReason);
  if (defaultMatch) return { outcome: 'default', nearestLine: defaultMatch.line };
  if (matches.length > 0)
    return { outcome: 'contextual', nearestLine: matches[0].line, contextualReason: matches[0].contextualReason };
  return { outcome: 'missed' };
}

export function nearbyRuleIds(
  recallCase: Pick<RecallCase, 'ruleId' | 'line'>,
  caseFileInScan: string,
  findings: readonly ReportedFinding[],
  tolerance = LINE_TOLERANCE,
): string[] {
  const nearby = findings.filter(
    (finding) =>
      finding.ruleId !== recallCase.ruleId &&
      typeof finding.line === 'number' &&
      Math.abs(finding.line - recallCase.line) <= tolerance &&
      sameFile(finding.file ?? '', caseFileInScan),
  );
  return [...new Set(nearby.map((finding) => finding.ruleId ?? ''))].sort(compareText);
}

export function summarizeByPillar(results: readonly CaseResult[]): Record<string, PillarSummary> {
  const summary: Record<string, PillarSummary> = {};
  for (const result of results) {
    summary[result.pillar] ??= { total: 0, default: 0, contextual: 0, missed: 0, 'scan-error': 0, 'not-applicable': 0 };
    summary[result.pillar].total++;
    summary[result.pillar][result.outcome]++;
  }
  return summary;
}

export function summarizePostFix(results: readonly CaseResult[]): Record<string, PostFixSummary> {
  const summary: Record<string, PostFixSummary> = {};
  for (const result of results) {
    if (!result.postFix) continue;
    summary[result.pillar] ??= {
      checked: 0,
      silent: 0,
      persists: 0,
      'file-removed': 0,
      unjudged: 0,
      'scan-error': 0,
      silenceRate: null,
    };
    summary[result.pillar].checked++;
    summary[result.pillar][result.postFix]++;
  }
  for (const counts of Object.values(summary)) {
    const judged = counts.silent + counts.persists;
    counts.silenceRate = judged === 0 ? null : counts.silent / judged;
  }
  return summary;
}

// Cases whose covered is "none" are recall-ceiling data: no documented rule describes them.
export const isUncovered = (recallCase: Pick<RecallCase, 'covered'>): boolean => recallCase.covered === 'none';

export function countUncoveredByPillar(cases: readonly RecallCase[]): Record<string, number> {
  const counts: Record<string, number> = {};
  for (const recallCase of cases.filter(isUncovered)) counts[recallCase.pillar] = (counts[recallCase.pillar] ?? 0) + 1;
  return counts;
}

export interface PillarIntervals {
  // Not-applicable cases count as misses. Scan errors stay out of both recall estimates.
  defaultRecall: Interval | null;
  anyRecall: Interval | null;
  silence: Interval | null;
}

// Repos are the clusters: sites in one repository share an idiom and carry less evidence than the same count across repos.
export function pillarIntervals(results: readonly CaseResult[]): Record<string, PillarIntervals> {
  const byPillar = new Map<string, Map<string, CaseResult[]>>();
  for (const result of results) {
    const byRepo = byPillar.get(result.pillar) ?? new Map<string, CaseResult[]>();
    byRepo.set(result.repo, [...(byRepo.get(result.repo) ?? []), result]);
    byPillar.set(result.pillar, byRepo);
  }
  const intervals: Record<string, PillarIntervals> = {};
  for (const [pillar, byRepo] of byPillar) {
    const repoResults = [...byRepo.values()];
    const scored = repoResults.map((list) => list.filter((result) => result.outcome !== 'scan-error'));
    const judged = repoResults.map((list) =>
      list.filter((result) => result.postFix === 'silent' || result.postFix === 'persists'),
    );
    intervals[pillar] = {
      defaultRecall: clusteredInterval(
        scored.map((list) => ({ successes: list.filter((r) => r.outcome === 'default').length, trials: list.length })),
      ),
      anyRecall: clusteredInterval(
        scored.map((list) => ({
          successes: list.filter((r) => r.outcome === 'default' || r.outcome === 'contextual').length,
          trials: list.length,
        })),
      ),
      silence: clusteredInterval(
        judged.map((list) => ({ successes: list.filter((r) => r.postFix === 'silent').length, trials: list.length })),
      ),
    };
  }
  return intervals;
}

// Where a pre-fix line sits at the fix commit: a line number, null when the fix deleted the file, or AMBIGUOUS_LINE
// when the fix rewrote it inside a replacement wider than the match tolerance.
export const AMBIGUOUS_LINE = 'ambiguous';
export type MappedLine = number | null | typeof AMBIGUOUS_LINE;

// Maps a pre-fix line from `git diff -U0 <pre> <fix> -- <file>` output. A rewritten line keeps its position in an
// equal-sized replacement; in a small replacement every line is within tolerance of its start.
export function mapLineAcrossDiff(diff: string, line: number): MappedLine {
  if (/^deleted file mode/m.test(diff)) return null;
  let shift = 0;
  for (const hunk of diff.matchAll(/^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/gm)) {
    const oldStart = Number(hunk[1]);
    const oldCount = hunk[2] === undefined ? 1 : Number(hunk[2]);
    const newStart = Number(hunk[3]);
    const newCount = hunk[4] === undefined ? 1 : Number(hunk[4]);
    // A pure insertion (oldCount 0) lands after oldStart, so only lines past it move.
    const beforeHunk = oldCount === 0 ? line <= oldStart : line < oldStart;
    if (beforeHunk) break;
    if (oldCount > 0 && line < oldStart + oldCount) {
      if (oldCount === newCount) return newStart + (line - oldStart);
      return newCount <= LINE_TOLERANCE + 1 ? Math.max(1, newStart) : AMBIGUOUS_LINE;
    }
    shift += newCount - oldCount;
  }
  return line + shift;
}

export function classifyPostFix(
  recallCase: Pick<RecallCase, 'ruleId' | 'line'>,
  mappedLine: MappedLine,
  fileInScan: string,
  findings: readonly ReportedFinding[],
): { postFix: PostFixOutcome; postFixLine?: number } {
  if (mappedLine === null) return { postFix: 'file-removed' };
  if (mappedLine === AMBIGUOUS_LINE) return { postFix: 'unjudged' };
  const { outcome } = classifyCase({ ruleId: recallCase.ruleId, line: mappedLine }, fileInScan, findings);
  return { postFix: outcome === 'missed' ? 'silent' : 'persists', postFixLine: mappedLine };
}

const FULL_OBJECT_ID = /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/;

// Commits become filesystem paths and git revisions, and the file a scan path, so a case file is checked before any
// worktree is created: nothing it names may point outside the clone or the worktree.
export function validateRecallCase(recallCase: RecallCase): void {
  const label = `${recallCase.repo} ${recallCase.file}:${recallCase.line}`;
  for (const field of ['commit', 'fixCommit'] as const)
    if (typeof recallCase[field] !== 'string' || !FULL_OBJECT_ID.test(recallCase[field]))
      throw new Error(`case ${label}: ${field} must be a full lowercase hexadecimal Git object id.`);
  const file = typeof recallCase.file === 'string' ? recallCase.file : '';
  const segments = file.split(/[\\/]/);
  if (
    file === '' ||
    path.posix.isAbsolute(file.replaceAll('\\', '/')) ||
    path.win32.isAbsolute(file) ||
    segments.some((segment) => segment === '..' || segment === '' || segment === '.')
  )
    throw new Error(`case ${label}: file must be a normalized repository-relative path.`);
  if (!Number.isSafeInteger(recallCase.line) || recallCase.line < 1)
    throw new Error(`case ${label}: line must be a positive integer.`);
  if (!pillars.includes(recallCase.pillar)) throw new Error(`case ${label}: unknown pillar ${recallCase.pillar}.`);
  const registered = pillarOfRule(recallCase.ruleId);
  if (registered !== recallCase.pillar)
    throw new Error(
      `case ${label}: rule ${recallCase.ruleId} belongs to ${registered ?? 'no registered checker'}, not ${recallCase.pillar}.`,
    );
}

export function loadCaseFiles(files: readonly string[], limitPerFile?: number): RecallCase[] {
  if (limitPerFile !== undefined && (!Number.isSafeInteger(limitPerFile) || limitPerFile < 1))
    throw new Error('--limit-per-file must be a positive integer.');
  return files.flatMap((file) => {
    const parsed: { cases?: RecallCase[] } = JSON.parse(fs.readFileSync(file, 'utf8'));
    if (!Array.isArray(parsed.cases)) throw new Error(`${file} has no cases array`);
    const caseSet = path.basename(file, '.json');
    return parsed.cases.slice(0, limitPerFile).map((recallCase) => ({ ...recallCase, caseSet }));
  });
}

// The nearest directory holding a package.json is the project Loadwise would be pointed at for this file.
export function nearestPackageDirectory(file: string, hasPackageJson: (directory: string) => boolean): string {
  let directory = path.posix.dirname(toPosix(file));
  // Stops at a filesystem root too: dirname of "/" is "/", which an absolute file would otherwise loop on.
  while (directory !== '.' && directory !== '' && directory !== path.posix.dirname(directory)) {
    if (hasPackageJson(directory)) return directory;
    directory = path.posix.dirname(directory);
  }
  return '.';
}

// A checker that crashed leaves its section null; scoring that as a miss would blame the rule for a scan that never ran.
export class NotApplicableError extends Error {
  readonly reason: string;

  constructor(reason: string) {
    super(`not applicable: ${reason}`);
    this.reason = reason;
  }
}

// scanRoot turns absolute finding paths into the scan-relative ones cases are compared with.
export function findingsForPillar(report: unknown, pillar: Pillar, scanRoot?: string): ReportedFinding[] {
  const coverage = isRecord(report) && isRecord(report._coverage) ? report._coverage[pillar] : undefined;
  if (isRecord(coverage) && coverage.status === 'not-applicable')
    throw new NotApplicableError(typeof coverage.reason === 'string' ? coverage.reason : 'unspecified');
  const section = isRecord(report) ? report[pillar] : undefined;
  const findings = isRecord(section) ? section.findings : undefined;
  if (!Array.isArray(findings)) throw new Error(`the ${pillar} checker produced no findings section`);
  // Skipped files may include the case's file, and an empty or partial findings list then proves nothing.
  if (isRecord(coverage) && coverage.status === 'incomplete')
    throw new Error(
      `the ${pillar} checker scan was incomplete${typeof coverage.reason === 'string' ? ` (${coverage.reason})` : ''}`,
    );
  const skipped = isRecord(section) ? section.skippedFiles : undefined;
  if (Array.isArray(skipped) ? skipped.length : skipped)
    throw new Error(`the ${pillar} checker scan was incomplete (skipped files)`);
  if (!scanRoot) return findings;
  return findings.map((finding) =>
    typeof finding.file === 'string' && path.isAbsolute(finding.file)
      ? { ...finding, file: path.relative(scanRoot, finding.file) }
      : finding,
  );
}

function runLoadwise(loadwiseDirectory: string, projectDirectory: string, pillar: Pillar): unknown {
  const cli = path.join(loadwiseDirectory, 'dist', 'bin', 'loadwise.js');
  const args = [cli, 'check', projectDirectory, '--json', '--include-contextual', '--only', checkerFlags[pillar]];
  const run = spawnSync(process.execPath, args, {
    cwd: projectDirectory,
    encoding: 'utf8',
    timeout: SCAN_TIMEOUT_MS,
    maxBuffer: MAX_OUTPUT_BYTES,
    windowsHide: true,
  });
  if (run.error) throw run.error;
  return parseRecallReport(run);
}

export function parseRecallReport(run: { status: number | null; stdout: string; stderr: string }): unknown {
  // The CLI may emit valid partial JSON after a checker failure. Only 0 and the findings threshold are complete.
  if (run.status === 0 || run.status === 1) {
    try {
      return JSON.parse(run.stdout);
    } catch {
      // Surface the checker output below, as for a failed process.
    }
  }
  throw new Error(`exit ${run.status ?? 'signal'}: ${(run.stderr || run.stdout).slice(0, 400)}`);
}

interface ScanGroup {
  key: string;
  commit: string;
  cases: RecallCase[];
}

function groupCases(cases: readonly RecallCase[], commitOf: (recallCase: RecallCase) => string): ScanGroup[] {
  const groups = new Map<string, ScanGroup>();
  for (const recallCase of cases) {
    const commit = commitOf(recallCase);
    const key = `${recallCase.url}@${commit}`;
    const group = groups.get(key) ?? { key, commit, cases: [] };
    group.cases.push(recallCase);
    groups.set(key, group);
  }
  return [...groups.values()];
}

function resultFor(recallCase: RecallCase, outcome: RecallOutcome, extra: Partial<CaseResult> = {}): CaseResult {
  const { repo, caseSet, fixCommit, pillar, ruleId, file, line } = recallCase;
  return { repo, caseSet, fixCommit, pillar, ruleId, file, line, outcome, ...extra };
}

function required<Value>(value: Value | undefined, description: string): Value {
  if (value === undefined) throw new Error(`no ${description} was recorded for a case`);
  return value;
}

const errorMessage = (error: unknown): string =>
  String((isRecord(error) ? error.message : undefined) ?? error).slice(0, 400);

interface CaseScan {
  findings?: ReportedFinding[];
  fileInScan?: string;
  error?: string;
  notApplicableReason?: string;
}

// Scans every case of one group at its commit; a case whose scan fails carries the error instead of findings.
function scanGroup(
  group: ScanGroup,
  clone: string,
  miningDirectory: string,
  loadwiseDirectory: string,
): Map<RecallCase, CaseScan> {
  const scans = new Map<RecallCase, CaseScan>();
  // Every call owns a fresh directory, so two runs (or two builds named alike) never share or remove a checkout.
  const worktreesRoot = path.join(miningDirectory, '.recall-worktrees');
  fs.mkdirSync(worktreesRoot, { recursive: true });
  const ownedDirectory = fs.mkdtempSync(path.join(worktreesRoot, `${path.basename(loadwiseDirectory)}-`));
  const worktree = path.join(ownedDirectory, `${path.basename(clone)}-${group.commit.slice(0, 12)}`);
  try {
    assertStrictlyInside(ownedDirectory, worktree);
    addWorktree(clone, worktree, group.commit);
    const reports = new Map<string, unknown>();
    for (const recallCase of group.cases) {
      try {
        const scanDirectory = nearestPackageDirectory(recallCase.file, (directory) =>
          gitObjectExists(clone, `${group.commit}:${directory}/package.json`),
        );
        assertStrictlyInside(worktree, path.join(worktree, scanDirectory), true);
        const reportKey = `${scanDirectory}|${recallCase.pillar}`;
        if (!reports.has(reportKey))
          reports.set(reportKey, runLoadwise(loadwiseDirectory, path.join(worktree, scanDirectory), recallCase.pillar));
        const fileInScan =
          scanDirectory === '.' ? recallCase.file : path.posix.relative(scanDirectory, recallCase.file);
        scans.set(recallCase, {
          findings: findingsForPillar(reports.get(reportKey), recallCase.pillar, path.join(worktree, scanDirectory)),
          fileInScan,
        });
      } catch (error) {
        scans.set(
          recallCase,
          error instanceof NotApplicableError ? { notApplicableReason: error.reason } : { error: errorMessage(error) },
        );
      }
    }
  } catch (error) {
    for (const recallCase of group.cases) scans.set(recallCase, { error: errorMessage(error) });
  } finally {
    removeWorktree(clone, worktree);
    fs.rmSync(ownedDirectory, { recursive: true, force: true });
  }
  return scans;
}

function scoreCase(recallCase: RecallCase, scan: CaseScan): CaseResult {
  if (scan.notApplicableReason !== undefined)
    return resultFor(recallCase, 'not-applicable', { notApplicableReason: scan.notApplicableReason });
  if (!scan.findings || scan.fileInScan === undefined)
    return resultFor(recallCase, 'scan-error', { error: scan.error });
  const classified = classifyCase(recallCase, scan.fileInScan, scan.findings);
  return resultFor(recallCase, classified.outcome, {
    ...classified,
    nearbyRuleIds: nearbyRuleIds(recallCase, scan.fileInScan, scan.findings),
  });
}

function mappedLineAtFix(clone: string, recallCase: RecallCase): MappedLine {
  const diff = git(clone, [
    'diff',
    '-U0',
    '--no-color',
    '--no-renames',
    recallCase.commit,
    recallCase.fixCommit,
    '--',
    recallCase.file,
  ]);
  return mapLineAcrossDiff(diff, recallCase.line);
}

// Only cases found before the fix are scanned after it: a miss has no finding whose silence could be checked.
function addPostFixOutcomes(
  results: CaseResult[],
  cases: readonly RecallCase[],
  miningDirectory: string,
  loadwiseDirectory: string,
): void {
  const detected = cases.filter(
    (_, index) => results[index].outcome === 'default' || results[index].outcome === 'contextual',
  );
  for (const group of groupCases(detected, (recallCase) => recallCase.fixCommit)) {
    process.stderr.write(
      `scanning fix ${group.key} (${group.cases.length} case${group.cases.length === 1 ? '' : 's'})\n`,
    );
    let clone: string;
    let scans: Map<RecallCase, CaseScan>;
    try {
      clone = ensureClone(miningDirectory, group.cases[0]);
      scans = scanGroup(group, clone, miningDirectory, loadwiseDirectory);
    } catch (error) {
      for (const recallCase of group.cases)
        Object.assign(results[cases.indexOf(recallCase)], { postFix: 'scan-error', postFixError: errorMessage(error) });
      continue;
    }
    for (const recallCase of group.cases) {
      const result = results[cases.indexOf(recallCase)];
      const scan = required(scans.get(recallCase), 'scan');
      try {
        const mappedLine = mappedLineAtFix(clone, recallCase);
        if (mappedLine === null || mappedLine === AMBIGUOUS_LINE) {
          Object.assign(result, classifyPostFix(recallCase, mappedLine, scan.fileInScan ?? recallCase.file, []));
        } else if (scan.findings && scan.fileInScan !== undefined) {
          Object.assign(result, classifyPostFix(recallCase, mappedLine, scan.fileInScan, scan.findings));
        } else {
          Object.assign(result, { postFix: 'scan-error', postFixError: scan.error ?? scan.notApplicableReason });
        }
      } catch (error) {
        Object.assign(result, { postFix: 'scan-error', postFixError: errorMessage(error) });
      }
    }
  }
}

function scorePreFix(cases: readonly RecallCase[], miningDirectory: string, loadwiseDirectory: string): CaseResult[] {
  const results = new Map<RecallCase, CaseResult>();
  for (const group of groupCases(cases, (recallCase) => recallCase.commit)) {
    process.stderr.write(`scanning ${group.key} (${group.cases.length} case${group.cases.length === 1 ? '' : 's'})\n`);
    try {
      const clone = ensureClone(miningDirectory, group.cases[0]);
      const scans = scanGroup(group, clone, miningDirectory, loadwiseDirectory);
      for (const recallCase of group.cases)
        results.set(recallCase, scoreCase(recallCase, required(scans.get(recallCase), 'scan')));
    } catch (error) {
      for (const recallCase of group.cases)
        results.set(recallCase, resultFor(recallCase, 'scan-error', { error: errorMessage(error) }));
    }
  }
  return cases.map((recallCase) => required(results.get(recallCase), 'result'));
}

export function formatSummary(
  summary: Record<string, PillarSummary>,
  intervals: Record<string, PillarIntervals> = {},
): string {
  const lines = [
    '| Pillar | Cases | Default | Contextual only | Missed | Not applicable | Scan errors | Default recall (95%) | Any recall (95%) |',
    '| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- | --- |',
  ];
  for (const pillar of pillars) {
    const counts = summary[pillar];
    if (!counts) continue;
    const interval = intervals[pillar];
    lines.push(
      `| ${pillar} | ${counts.total} | ${counts.default} | ${counts.contextual} | ${counts.missed} | ${counts['not-applicable']} | ${counts['scan-error']} | ` +
        `${formatInterval(interval?.defaultRecall ?? null)} | ${formatInterval(interval?.anyRecall ?? null)} |`,
    );
  }
  return `${lines.join('\n')}\n`;
}

export function formatPostFix(
  summary: Record<string, PostFixSummary>,
  intervals: Record<string, PillarIntervals> = {},
): string {
  const lines = [
    '| Pillar | Checked | Silent after fix | Persists after fix | File removed | Unjudged | Scan errors | Silence rate (95%) |',
    '| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |',
  ];
  for (const pillar of pillars) {
    const counts = summary[pillar];
    if (!counts) continue;
    lines.push(
      `| ${pillar} | ${counts.checked} | ${counts.silent} | ${counts.persists} | ${counts['file-removed']} | ${counts.unjudged} | ${counts['scan-error']} | ` +
        `${formatInterval(intervals[pillar]?.silence ?? null)} |`,
    );
  }
  return `${lines.join('\n')}\n`;
}

export function formatUncovered(uncovered: Record<string, number>): string {
  const entries = pillars.filter((pillar) => uncovered[pillar]).map((pillar) => `${pillar} ${uncovered[pillar]}`);
  return entries.length === 0 ? '' : `No rule covers (not scored, not misses): ${entries.join(', ')}\n`;
}

export function parseRecallArgs(argv: string[]) {
  return parseArgs({
    args: argv,
    options: {
      loadwise: { type: 'string' },
      cases: { type: 'string' },
      'limit-per-file': { type: 'string' },
      'post-fix': { type: 'boolean' },
      mining: { type: 'string' },
      out: { type: 'string' },
    },
  }).values;
}

const DEFAULT_CASE_FILES = ['cases.json', 'advisory-cases.json', 'sampled-cases.json'].map((file) =>
  path.join('bench', 'corpus', 'recall', file),
);

const reportFile = 'recall.json';

export function recallOutputMode(file: string | undefined) {
  if (file === undefined) return 'summary';
  if (file === '-') return 'stdout';
  if (file !== reportFile) throw new Error('Use --out recall.json or redirect --out - to a custom path.');
  return 'file';
}

// A run whose every scan failed (a wrong --loadwise path, unreachable clones) measured nothing and must not pass.
function exitCodeFor(results: readonly CaseResult[]): number {
  return results.length > 0 && results.every((result) => result.outcome === 'scan-error') ? 2 : 0;
}

function main(argv: string[]): number {
  const options = parseRecallArgs(argv);
  const loadwiseDirectory = options.loadwise;
  if (!loadwiseDirectory) {
    process.stderr.write(
      'Usage: score-recall --loadwise <built loadwise dir> [--cases <a.json,b.json>] [--limit-per-file <n>] [--post-fix] [--mining <clones dir>] [--out recall.json|-]\n',
    );
    return 2;
  }
  const output = recallOutputMode(options.out);
  if (output === 'file' && fs.existsSync(reportFile))
    throw new Error('recall.json already exists. Move it or use --out -.');
  const caseFiles = options.cases?.split(',') ?? DEFAULT_CASE_FILES.filter((file) => fs.existsSync(file));
  const limitOption = options['limit-per-file'];
  const miningDirectory = path.resolve(options.mining ?? path.join('..', 'loadwise-recall-mining'));
  const allCases = loadCaseFiles(caseFiles, limitOption === undefined ? undefined : Number(limitOption));
  const cases = allCases.filter((recallCase) => !isUncovered(recallCase));
  if (!allCases.length) throw new Error('No historical recall cases selected.');
  cases.forEach(validateRecallCase);
  const uncovered = countUncoveredByPillar(allCases);
  const resolvedLoadwise = path.resolve(loadwiseDirectory);
  const results = scorePreFix(cases, miningDirectory, resolvedLoadwise);
  const postFixRequested = options['post-fix'];
  if (postFixRequested) addPostFixOutcomes(results, cases, miningDirectory, resolvedLoadwise);
  const summary = summarizeByPillar(results);
  const intervals = pillarIntervals(results);
  const postFix = summarizePostFix(results);
  if (output !== 'summary') {
    const report = `${JSON.stringify({ loadwise: resolvedLoadwise, caseFiles, summary, intervals, uncovered, postFix, results }, null, 2)}\n`;
    if (output === 'stdout') {
      process.stdout.write(report);
      return exitCodeFor(results);
    }
    fs.writeFileSync(reportFile, report, { flag: 'wx' });
  }
  process.stdout.write(formatSummary(summary, intervals));
  process.stdout.write(formatUncovered(uncovered));
  if (postFixRequested) process.stdout.write(`\n${formatPostFix(postFix, intervals)}`);
  return exitCodeFor(results);
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  try {
    process.exitCode = main(process.argv.slice(2));
  } catch (error) {
    process.stderr.write(`${errorMessage(error)}\n`);
    process.exitCode = 2;
  }
}
