// Applies every bulk automatic fix to a copy of each corpus repo and fails when a fix introduces a
// type error or a new finding.
// Usage: node dist/scripts/fix-sweep.js [--corpus <dir>] [--repos a,b] [--no-verify-types] [--keep]
// [--json]
// Each pinned checkout from bench/corpus/manifest.json under ../loadwise-corpus is copied (tracked
// files only) to a temporary directory, so the checkout itself is never edited. The copy is scanned
// with `loadwise check`, fixed with `loadwise fix --all`, type-checked with the nearest
// tsconfig.json or jsconfig.json of each changed file (original text against fixed text) and
// scanned again. `--no-verify-types` passes the same flag to `loadwise fix`, so edits its own type
// check would refuse are applied and reported here instead. Exit 1 when a fix broke types or added
// a finding, 2 when a repo could not be swept or a step of its sweep did not complete, 0 otherwise.

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { parseArgs } from 'node:util';
import { spawnCaptured } from './bounded-spawn.js';
import { countBy, newEntries } from './count-delta.js';
import { selectCorpusRepos } from './corpus-selection.js';
import { diffHunks, newTypeErrors, originalLine } from './fix-sweep-types.js';
import type { AppliedChange, Hunk, NewTypeError } from './fix-sweep-types.js';
import { packagePath, packageRoot } from '../lib/shared/package-root.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import { requireProgram } from './find-program.js';

const CLI_PATH = packagePath('dist', 'bin', 'loadwise.js');
const MANIFEST_PATH = packagePath('bench', 'corpus', 'manifest.json');
const GIT_TIMEOUT_MS = 60 * 1000;
const GIT_LIST_MAX_BYTES = 256 * 1024 * 1024;
const SHORT_CHECKER_NAMES: Record<string, string> = {
  performance: 'perf',
  reliability: 'rel',
  maintainability: 'maint',
  security: 'sec',
  accessibility: 'a11y',
};
const CHECKERS = ['performance', 'reliability', 'maintainability', 'security', 'accessibility'];
const FAILURE_SUMMARY_LENGTH = 300;
const BROKEN_EXIT_CODE = 1;
const INCOMPLETE_EXIT_CODE = 2;
const REPO_COLUMN_WIDTH = 16;
const NUMBER_COLUMN_WIDTH = 10;

interface CorpusRepo {
  name: string;
  commit: string;
}

/** A finding as `loadwise check --json` and `loadwise fix --json` print it. */
interface ReportedFinding {
  checker?: string;
  ruleId: string;
  file?: string;
  line?: number;
  contextualReason?: string;
  fix?: { changes: { file: string; line: number; before: string; create?: boolean }[] };
}

interface FixReport {
  applied: ReportedFinding[];
  manual: ReportedFinding[];
  pendingReview: ReportedFinding[];
  notApplied: (ReportedFinding & { reason: string })[];
}

/** `loadwise check --json`: one section per checker, plus metadata keys. */
type CheckReport = Record<string, { findings?: ReportedFinding[] } | null | undefined>;

interface NewFinding {
  rule: string;
  file: string;
  line: number;
}

interface SkippedFix {
  rule: string;
  location: string;
  reason: string;
}

/**
 * The outcome of sweeping one repo; `error` is set when it could not be swept, and `incomplete`
 * names the steps of its sweep that did not complete, such as a checker whose fix run failed.
 */
interface RepoSweep {
  repo: string;
  error?: string;
  incomplete: string[];
  applied: Record<string, number>;
  pendingReview: Record<string, number>;
  manual: number;
  skippedFixes: SkippedFix[];
  newTypeErrors: NewTypeError[];
  newFindings: NewFinding[];
  persistingFindings: NewFinding[];
  notes: string[];
  ms: number;
}

const ruleName = (finding: ReportedFinding): string => `${finding.checker ?? '?'}/${finding.ruleId}`;

function tally(findings: readonly ReportedFinding[]): Record<string, number> {
  return Object.fromEntries([...countBy(findings, ruleName)].sort(([left], [right]) => left.localeCompare(right)));
}

function gitOutput(repoDir: string, args: readonly string[]): string | null {
  const result = spawnSync(requireProgram('git'), ['-C', repoDir, ...args], {
    encoding: 'utf8',
    timeout: GIT_TIMEOUT_MS,
    maxBuffer: GIT_LIST_MAX_BYTES,
  });
  return result.status === 0 ? result.stdout : null;
}

// Tracked files only, as they are in the checkout: build output and installed packages stay behind.
function copyTrackedFiles(repoDir: string, copyDir: string): void {
  const listing = gitOutput(repoDir, ['ls-files', '-z']);
  if (listing === null) throw new Error(`cannot list the tracked files of ${repoDir}`);
  for (const name of listing.split('\0').filter(Boolean)) {
    const source = path.join(repoDir, name);
    const stat = fs.lstatSync(source, { throwIfNoEntry: false });
    if (!stat?.isFile()) continue;
    const target = path.join(copyDir, name);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.copyFileSync(source, target);
  }
}

async function runLoadwise<Report>(
  args: readonly string[],
  cwd: string,
  cliPath = CLI_PATH,
): Promise<{ report: Report; status: number | null }> {
  const { stdout, status } = await spawnCaptured(process.execPath, [cliPath, ...args], cwd, `loadwise ${args[0]}`);
  const report: Report = JSON.parse(stdout);
  return { report, status };
}

// `loadwise check --json` keys each checker's section by its full name; `_coverage` and other
// underscore keys are metadata. Findings are tagged with the short checker name `loadwise fix`
// reports, so both name a rule the same way.
function checkFindings(report: CheckReport | null): ReportedFinding[] {
  const sections = Object.entries(report ?? {});
  return sections.flatMap(([checker, section]) =>
    checker.startsWith('_') || !Array.isArray(section?.findings)
      ? []
      : section.findings.map((finding) => ({ ...finding, checker: SHORT_CHECKER_NAMES[checker] ?? checker })),
  );
}

const relativeFile = (root: string, file: string | undefined): string =>
  path
    .relative(root, path.resolve(root, file ?? ''))
    .split(path.sep)
    .join('/');

// Findings move when a fix adds lines above them, so they are matched by rule, file and the text of
// the flagged line rather than by line number.
function findingKeyer(root: string) {
  const linesByFile = new Map<string, string[]>();
  return (finding: ReportedFinding): string => {
    const file = relativeFile(root, finding.file);
    if (!linesByFile.has(file)) {
      const absolute = path.join(root, file);
      linesByFile.set(file, fs.existsSync(absolute) ? fs.readFileSync(absolute, 'utf8').split('\n') : []);
    }
    const text = (linesByFile.get(file) ?? [])[(finding.line ?? 1) - 1]?.trim() ?? '';
    return `${ruleName(finding)}\0${file}\0${text}`;
  };
}

function groupKeyer(root: string) {
  return (finding: ReportedFinding): string => `${ruleName(finding)}\0${relativeFile(root, finding.file)}`;
}

/** The default-level findings before the fixes: by flagged text and by rule and file. */
interface FindingBaseline {
  texts: Map<string, number>;
  groups: Map<string, number>;
}

// Must run while the copy still holds the original text.
function findingBaseline(before: readonly ReportedFinding[], root: string): FindingBaseline {
  return { texts: countBy(before, findingKeyer(root)), groups: countBy(before, groupKeyer(root)) };
}

// A rule and file should report at most its earlier count less the default-level findings fixed
// there. Any excess is listed, preferring findings whose flagged text is new: as `persisting` when a
// fix of that rule was applied in the file, so the fix did not remove its own finding, and as
// `introduced` otherwise. A finding whose line another rule's fix rewrote keeps its count and is
// not listed.
function findingChanges(
  baseline: FindingBaseline,
  after: readonly ReportedFinding[],
  applied: readonly ReportedFinding[],
  root: string,
): { introduced: NewFinding[]; persisting: NewFinding[] } {
  const keyOf = findingKeyer(root);
  const groupOf = groupKeyer(root);
  const newTexts = new Set(newEntries(countBy(after, keyOf), baseline.texts));
  const fixed = countBy(
    applied.filter((finding) => !finding.contextualReason),
    groupOf,
  );
  const introduced: NewFinding[] = [];
  const persisting: NewFinding[] = [];
  for (const [group, count] of countBy(after, groupOf)) {
    const expected = Math.max((baseline.groups.get(group) ?? 0) - (fixed.get(group) ?? 0), 0);
    if (count <= expected) continue;
    const excess = after
      .filter((finding) => groupOf(finding) === group)
      .sort((left, right) => Number(newTexts.has(keyOf(right))) - Number(newTexts.has(keyOf(left))))
      .slice(0, count - expected)
      .map((finding) => ({ rule: ruleName(finding), file: relativeFile(root, finding.file), line: finding.line ?? 0 }));
    // In a fixed group only the findings above the earlier count are new; the rest are the fixed
    // findings that remain.
    const addedCount = fixed.has(group) ? Math.max(count - (baseline.groups.get(group) ?? 0), 0) : excess.length;
    introduced.push(...excess.slice(0, addedCount));
    persisting.push(...excess.slice(addedCount));
  }
  return { introduced, persisting };
}

function appliedChanges(applied: readonly ReportedFinding[], root: string): AppliedChange[] {
  return applied.flatMap((finding) =>
    (finding.fix?.changes ?? []).map((change) => ({
      rule: ruleName(finding),
      file: path.resolve(root, change.file),
      line: change.line,
      lineCount: change.create ? 0 : change.before.split('\n').length,
    })),
  );
}

function skippedFixes(report: FixReport): SkippedFix[] {
  return report.notApplied.map((finding) => ({
    rule: ruleName(finding),
    location: `${finding.file ?? ''}:${finding.line ?? ''}`,
    reason: finding.reason,
  }));
}

// Each checker's change lines count lines of the file as the earlier checkers left it. The type
// check attributes errors by lines of the original text, so they are mapped back before use.
function inOriginalLines(
  finding: ReportedFinding,
  root: string,
  earlierHunks: ReadonlyMap<string, Hunk[]>,
): ReportedFinding {
  if (!finding.fix) return finding;
  const changes = finding.fix.changes.map((change) => {
    const hunks = earlierHunks.get(path.resolve(root, change.file));
    return hunks ? { ...change, line: originalLine(change.line, hunks) } : change;
  });
  return { ...finding, fix: { ...finding.fix, changes } };
}

// The checkers are fixed one at a time: `loadwise fix` refuses every edit when one selected checker
// cannot run, which would hide the fixes of the others. A completed fix run exits 0; any other exit
// or unreadable output leaves that checker's fixes unswept.
async function fixEachChecker(
  copyDir: string,
  verifyTypes: boolean,
  incomplete: string[],
  originalOf: (file: string) => string | undefined,
  cliPath = CLI_PATH,
): Promise<FixReport> {
  const combined: FixReport = { applied: [], manual: [], pendingReview: [], notApplied: [] };
  const editedFiles = new Set<string>();
  for (const checker of CHECKERS) {
    const args = ['fix', '.', '--all', checker, '--json', ...(verifyTypes ? [] : ['--no-verify-types'])];
    const earlierHunks = new Map([...editedFiles].map((file) => [file, diffHunks(originalOf(file), file)]));
    try {
      const { report: fix, status } = await runLoadwise<Partial<FixReport>>(args, copyDir, cliPath);
      if (status !== 0) incomplete.push(`loadwise fix ${checker} exited ${status}`);
      const applied = (fix.applied ?? []).map((finding) => inOriginalLines(finding, copyDir, earlierHunks));
      for (const change of applied.flatMap((finding) => finding.fix?.changes ?? [])) {
        editedFiles.add(path.resolve(copyDir, change.file));
      }
      combined.applied.push(...applied);
      combined.manual.push(...(fix.manual ?? []));
      combined.pendingReview.push(...(fix.pendingReview ?? []));
      combined.notApplied.push(...(fix.notApplied ?? []));
    } catch (error) {
      incomplete.push(`${checker} not fixed: ${failureSummary(error)}`);
    }
  }
  return combined;
}

// A failed run's message carries its stderr, which often starts with coverage notes; the first
// other line says why it stopped.
function failureSummary(error: unknown): string {
  const lines = (error instanceof Error ? error.message : String(error)).split(/\r?\n/);
  const reason = lines.find((line, index) => index > 0 && line.trim() && !line.startsWith('Note:')) ?? lines[0];
  return reason.slice(0, FAILURE_SUMMARY_LENGTH);
}

// A checker that crashed or skipped files leaves a null or partial section, which would read as
// findings removed (or added) by the fixes. A check exits 0 or 1 when it completed.
function incompleteCheckers(report: Record<string, unknown>, status: number | null): string[] {
  // `_coverage` maps a checker name to its status, unlike the checker sections around it.
  const rawCoverage = report._coverage;
  const coverage: Record<string, { status?: string } | undefined> =
    typeof rawCoverage === 'object' && rawCoverage !== null ? Object.fromEntries(Object.entries(rawCoverage)) : {};
  const incomplete = Object.entries(coverage)
    .filter(([, entry]) => entry?.status === 'incomplete')
    .map(([checker]) => checker);
  const missing = Object.entries(report)
    .filter(([checker, section]) => !checker.startsWith('_') && section === null)
    .map(([checker]) => checker)
    .filter((checker) => coverage[checker]?.status !== 'not-applicable');
  const failed = status === 0 || status === 1 ? [] : [`exit ${status}`];
  return [...new Set([...incomplete, ...missing, ...failed])];
}

function requireCompleteChecks(
  runs: Record<'before' | 'after', { report: Record<string, unknown>; status: number | null }>,
) {
  const problems = Object.entries(runs).flatMap(([name, run]) => {
    const checkers = incompleteCheckers(run.report, run.status);
    return checkers.length ? [`${name}: ${checkers.join(', ')}`] : [];
  });
  if (problems.length) throw new Error(`incomplete check (${problems.join('; ')})`);
}

async function sweepCopy(repoDir: string, copyDir: string, verifyTypes: boolean, sweep: RepoSweep): Promise<void> {
  copyTrackedFiles(repoDir, copyDir);
  const before = await runLoadwise<CheckReport>(['check', '.', '--json'], copyDir);
  const baseline = findingBaseline(checkFindings(before.report), copyDir);
  const originalOf = (file: string) => {
    const original = path.join(repoDir, path.relative(copyDir, file));
    return fs.existsSync(original) ? original : undefined;
  };
  const fix = await fixEachChecker(copyDir, verifyTypes, sweep.incomplete, originalOf);
  sweep.applied = tally(fix.applied);
  sweep.pendingReview = tally(fix.pendingReview);
  sweep.manual = fix.manual.length;
  sweep.skippedFixes = skippedFixes(fix);
  const changes = appliedChanges(fix.applied, copyDir);
  const types = newTypeErrors(copyDir, changes, originalOf);
  sweep.newTypeErrors = types.newErrors;
  sweep.notes.push(...types.notes);
  sweep.incomplete.push(...types.incomplete);
  const after = await runLoadwise<CheckReport>(['check', '.', '--json'], copyDir);
  requireCompleteChecks({ before, after });
  const { introduced, persisting } = findingChanges(baseline, checkFindings(after.report), fix.applied, copyDir);
  sweep.newFindings = introduced;
  sweep.persistingFindings = persisting;
}

async function sweepRepo(corpusDir: string, repo: CorpusRepo, options: SweepOptions): Promise<RepoSweep> {
  const started = performance.now();
  const sweep: RepoSweep = {
    repo: repo.name,
    incomplete: [],
    applied: {},
    pendingReview: {},
    manual: 0,
    skippedFixes: [],
    newTypeErrors: [],
    newFindings: [],
    persistingFindings: [],
    notes: [],
    ms: 0,
  };
  const repoDir = path.join(corpusDir, repo.name);
  const head = gitOutput(repoDir, ['rev-parse', 'HEAD'])?.trim();
  if (head !== repo.commit) {
    sweep.error = `HEAD ${head ?? 'unavailable'} differs from pin ${repo.commit}`;
    return sweep;
  }
  // Loadwise reports resolved paths; the resolved spelling keeps them matching (a Windows short
  // name or a macOS /var link would not).
  const copyDir = fs.realpathSync.native(fs.mkdtempSync(path.join(os.tmpdir(), `loadwise-fix-sweep-${repo.name}-`)));
  try {
    await sweepCopy(repoDir, copyDir, options.verifyTypes, sweep);
  } catch (error) {
    sweep.error = failureSummary(error);
  } finally {
    if (options.keep) sweep.notes.push(`kept the fixed copy in ${copyDir}`);
    else fs.rmSync(copyDir, { recursive: true, force: true });
  }
  sweep.ms = Math.round(performance.now() - started);
  return sweep;
}

const sum = (counts: Record<string, number>): number =>
  Object.values(counts).reduce((total, count) => total + count, 0);

function formatSweeps(sweeps: readonly RepoSweep[]): string {
  const row = (name: string, cells: readonly (string | number)[]) =>
    name.padEnd(REPO_COLUMN_WIDTH) + cells.map((cell) => String(cell).padStart(NUMBER_COLUMN_WIDTH)).join('');
  const header = ['applied', 'review', 'refused', 'manual', 'type-errs', 'new-finds', 'persist', 'ms'];
  const lines = [row('repo', header)];
  for (const sweep of sweeps) {
    if (sweep.error) {
      lines.push(row(sweep.repo, []) + `  not swept: ${sweep.error}`);
      continue;
    }
    lines.push(
      row(sweep.repo, [
        sum(sweep.applied),
        sum(sweep.pendingReview),
        sweep.skippedFixes.length,
        sweep.manual,
        sweep.newTypeErrors.length,
        sweep.newFindings.length,
        sweep.persistingFindings.length,
        sweep.ms,
      ]) + (sweep.incomplete.length ? `  incomplete: ${sweep.incomplete.join('; ')}` : ''),
    );
  }
  const appliedTotals: Record<string, number> = {};
  for (const sweep of sweeps) {
    for (const [rule, count] of Object.entries(sweep.applied)) appliedTotals[rule] = (appliedTotals[rule] ?? 0) + count;
  }
  lines.push('', 'Fixes applied per rule:');
  for (const rule of Object.keys(appliedTotals).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)))
    lines.push(`  ${rule}: ${appliedTotals[rule]}`);
  return lines.join('\n');
}

// Printed as soon as a repo is swept, so a long run that is stopped keeps what it found.
function formatSweepDetails(sweep: RepoSweep): string {
  const lines: string[] = [];
  for (const error of sweep.newTypeErrors) {
    const where = error.inChangedLine ? 'fixed line' : 'unchanged line';
    lines.push(
      `NEW TYPE ERROR ${sweep.repo} ${error.file}:${error.line} TS${error.code} ${error.message} [${where}; ${error.rules.join(', ')}]`,
    );
  }
  for (const finding of sweep.newFindings) {
    lines.push(`NEW FINDING ${sweep.repo} ${finding.rule} ${finding.file}:${finding.line}`);
  }
  for (const finding of sweep.persistingFindings) {
    lines.push(`still reported after its fix ${sweep.repo} ${finding.rule} ${finding.file}:${finding.line}`);
  }
  for (const skipped of sweep.skippedFixes) {
    lines.push(`skipped fix ${sweep.repo} ${skipped.rule} ${skipped.location}: ${skipped.reason}`);
  }
  for (const note of sweep.notes) lines.push(`note ${sweep.repo}: ${note}`);
  for (const step of sweep.incomplete) lines.push(`incomplete ${sweep.repo}: ${step}`);
  const applied = Object.entries(sweep.applied).map(([rule, count]) => `${rule} ${count}`);
  lines.push(`swept ${sweep.repo} in ${sweep.ms} ms${sweep.error ? ` (not swept: ${sweep.error})` : ''}`);
  if (applied.length) lines.push(`  applied: ${applied.join(', ')}`);
  return lines.join('\n');
}

function sweepExitCode(sweeps: readonly RepoSweep[]): number {
  if (sweeps.some((sweep) => sweep.newTypeErrors.length > 0 || sweep.newFindings.length > 0)) return BROKEN_EXIT_CODE;
  return sweeps.some((sweep) => sweep.error || sweep.incomplete.length > 0) ? INCOMPLETE_EXIT_CODE : 0;
}

interface SweepOptions {
  corpus: string;
  repos?: string;
  verifyTypes: boolean;
  keep: boolean;
  json: boolean;
}

function parseSweepArgs(argv: readonly string[]): SweepOptions {
  const { values } = parseArgs({
    args: [...argv],
    options: {
      corpus: { type: 'string' },
      repos: { type: 'string' },
      'no-verify-types': { type: 'boolean', default: false },
      keep: { type: 'boolean', default: false },
      json: { type: 'boolean', default: false },
    },
  });
  return {
    corpus: path.resolve(values.corpus ?? path.join(packageRoot, '..', 'loadwise-corpus')),
    repos: values.repos,
    verifyTypes: !values['no-verify-types'],
    keep: values.keep,
    json: values.json,
  };
}

async function main(argv: readonly string[]): Promise<number> {
  let options: SweepOptions;
  try {
    options = parseSweepArgs(argv);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return INCOMPLETE_EXIT_CODE;
  }
  const manifest = parseJsonFile<{ repos: CorpusRepo[] }>(MANIFEST_PATH);
  let repos: CorpusRepo[];
  try {
    repos = selectCorpusRepos(manifest.repos, options.repos);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return INCOMPLETE_EXIT_CODE;
  }
  const sweeps: RepoSweep[] = [];
  for (const repo of repos) {
    const sweep = await sweepRepo(options.corpus, repo, options);
    if (!options.json) console.log(formatSweepDetails(sweep));
    sweeps.push(sweep);
  }
  console.log(options.json ? JSON.stringify(sweeps, null, 2) : `\n${formatSweeps(sweeps)}`);
  return sweepExitCode(sweeps);
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  main(process.argv.slice(2))
    .then((code) => {
      process.exitCode = code;
    })
    .catch((error: unknown) => {
      const text = error instanceof Error ? error.message : String(error);
      console.error(text.replaceAll(/[\r\n]+/g, ' '));
      process.exitCode = 1;
    });

export {
  checkFindings,
  findingBaseline,
  findingChanges,
  appliedChanges,
  fixEachChecker,
  sweepExitCode,
  incompleteCheckers,
  requireCompleteChecks,
  formatSweeps,
  formatSweepDetails,
  parseSweepArgs,
  main,
};
export type { RepoSweep };
