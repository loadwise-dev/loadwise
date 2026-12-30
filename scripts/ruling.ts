// Ruling snapshots (after SonarJS its/ruling): every finding Loadwise reports on a small pinned subset of the
// development corpus, per repo and checker, committed under bench/ruling/expected/<repo>/<checker>.json. Labels
// cover a sample; the snapshot covers everything, so any detector change shows up as a reviewed diff of the
// findings that appeared or vanished.
// Entries hold rule, repo-relative file, a hash of the reported line, the contextual flag and the confidence.
// Line numbers, absolute paths and timings are left out so unrelated edits and machines do not churn the files.
// Usage: node dist/scripts/ruling.js [--update] [--corpus <dir>] [--repos a,b] [--concurrency n]
//        [--expected <dir>]
// Check mode prints the diff and exits 1 on any difference; --update rewrites the snapshots; --bootstrap writes only
// the snapshots that do not exist yet. Either write mode validates every unit first and writes nothing if one failed.
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';
import { packagePath, packageRoot } from '../lib/shared/package-root.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import { gitHead } from './score-corpus-collect.js';
import { codeAtLine, createLineReader } from './score-corpus-label-code.js';
import { resolveUnitFile } from './score-corpus-metrics.js';
import { runLoadwiseCombinedAsync, runPool } from './score-corpus-runner.js';
import type { CorpusRepo, ParsedScan, ScoredFinding } from './score-corpus-runner.js';
import { PILLARS } from './scorecard.js';

/** Small-to-medium development repos that together exercise every checker in a few minutes. */
export const RULING_REPOS = [
  'NodeGoat',
  'juice-shop',
  'dittofeed',
  'immich',
  'rallly',
  'umami',
  'outline',
  'hoppscotch',
];
const DEFAULT_EXPECTED_DIR = packagePath('bench', 'ruling', 'expected');
const DEFAULT_CORPUS_DIR = path.resolve(packageRoot, '..', 'loadwise-corpus');
const DEFAULT_CONCURRENCY = 3;
const MISSING_LINE_HASH = 'missing';
const OUTSIDE_REPO_FILE = '(outside repo)';
const COMPLETE = 'complete';
// The scorer's own coverage outcomes that describe a finished scan. Anything else is a crash, a timeout, an invalid
// report or an unexplained "incomplete" and may hold local paths or an empty list left by a checker that never ran.
const RECORDABLE_STATUS_PATTERNS = [
  /^complete$/,
  /^not applicable \([^)]*\)$/,
  /^incomplete scan \(no source configuration\)$/,
  /^incomplete scan \(\d+ skipped files?\)$/,
];

export interface RulingEntry {
  rule: string;
  file: string;
  lineHash: string;
  contextual: boolean;
  confidence: string | null;
}

export interface RulingSnapshot {
  repo: string;
  commit: string;
  checker: string;
  /** "complete", or the scorer's reason the scan was incomplete or not applicable. */
  status: string;
  skippedFiles: number;
  findings: RulingEntry[];
}

/** A normalized entry plus the current line, which is printed in a diff but never stored. */
interface LocatedEntry extends RulingEntry {
  line?: number;
}

export interface SnapshotDiff {
  unit: string;
  added: LocatedEntry[];
  removed: RulingEntry[];
  /** Changed snapshot fields other than findings, such as status or commit. */
  changes: string[];
  missingExpected: boolean;
}

interface UnitContext {
  repo: string;
  checker: string;
  loadwiseDir: string;
  repoDir: string;
}

const entryKey = ({ rule, file, lineHash, contextual, confidence }: RulingEntry) =>
  JSON.stringify([rule, file, lineHash, contextual, confidence]);
const ordinal = (first: string, second: string) => (first < second ? -1 : first > second ? 1 : 0);

function confidenceOf(finding: ScoredFinding): string | null {
  return 'confidence' in finding && typeof finding.confidence === 'string' ? finding.confidence : null;
}

export function normalizeFindings(
  findings: readonly ScoredFinding[],
  context: UnitContext,
  readLines = createLineReader(context.repoDir),
): LocatedEntry[] {
  const entries = findings.map((finding): LocatedEntry => {
    const file =
      resolveUnitFile(finding.file, {
        repo: context.repo,
        pillar: context.checker,
        workingDir: context.loadwiseDir,
        repoDir: context.repoDir,
        legacyReplay: false,
      }) ?? OUTSIDE_REPO_FILE;
    const lineHash =
      file === OUTSIDE_REPO_FILE ? MISSING_LINE_HASH : (codeAtLine(readLines(file), finding.line) ?? MISSING_LINE_HASH);
    return {
      rule: finding.ruleId,
      file,
      lineHash,
      contextual: Boolean(finding.contextualReason),
      confidence: confidenceOf(finding),
      line: finding.line,
    };
  });
  return entries.sort(
    (first, second) => ordinal(entryKey(first), entryKey(second)) || (first.line ?? 0) - (second.line ?? 0),
  );
}

export function buildSnapshot(
  repo: CorpusRepo,
  checker: string,
  scan: ParsedScan | null,
  entries: readonly LocatedEntry[],
): RulingSnapshot {
  return {
    repo: repo.name,
    commit: repo.commit,
    checker,
    status: scan ? (scan.incompleteReason ?? COMPLETE) : 'no report',
    skippedFiles: scan?.skippedFiles ?? 0,
    findings: entries.map(({ rule, file, lineHash, contextual, confidence }) => ({
      rule,
      file,
      lineHash,
      contextual,
      confidence,
    })),
  };
}

/** Multiset difference: two identical entries on one line hash count twice. */
export function diffSnapshots(
  unit: string,
  expected: RulingSnapshot | undefined,
  actual: RulingSnapshot,
  located: readonly LocatedEntry[] = actual.findings,
): SnapshotDiff {
  if (!expected) return { unit, added: [...located], removed: [], changes: [], missingExpected: true };
  const remaining = new Map<string, number>();
  for (const entry of expected.findings) remaining.set(entryKey(entry), (remaining.get(entryKey(entry)) ?? 0) + 1);
  const added: LocatedEntry[] = [];
  for (const entry of located) {
    const key = entryKey(entry);
    const count = remaining.get(key) ?? 0;
    if (count > 0) remaining.set(key, count - 1);
    else added.push(entry);
  }
  const removed = expected.findings.filter((entry) => {
    const key = entryKey(entry);
    const count = remaining.get(key) ?? 0;
    if (count === 0) return false;
    remaining.set(key, count - 1);
    return true;
  });
  const changes = (['commit', 'status', 'skippedFiles'] as const)
    .filter((field) => expected[field] !== actual[field])
    .map((field) => `${field}: ${expected[field]} -> ${actual[field]}`);
  return { unit, added, removed, changes, missingExpected: false };
}

/** A crashed or timed-out scan would commit an empty snapshot as if the rules had gone quiet. */
export function isRecordable(snapshot: Pick<RulingSnapshot, 'status'>): boolean {
  return RECORDABLE_STATUS_PATTERNS.some((pattern) => pattern.test(snapshot.status));
}

export const hasDifferences = ({ added, removed, changes, missingExpected }: SnapshotDiff) =>
  missingExpected || added.length > 0 || removed.length > 0 || changes.length > 0;

function describeEntry({ rule, file, lineHash, contextual, confidence, line }: LocatedEntry): string {
  const location = line === undefined ? file : `${file}:${line}`;
  return `${rule} ${location} #${lineHash} (${contextual ? 'contextual' : 'default'}, ${confidence ?? 'no confidence'})`;
}

export function formatDiff(diff: SnapshotDiff): string {
  if (diff.missingExpected)
    return `${diff.unit}: no expected snapshot (${diff.added.length} findings). Create the missing ones with npm run bench:ruling -- --bootstrap and review.`;
  const lines = [`${diff.unit}: ${diff.added.length} added, ${diff.removed.length} removed`];
  for (const change of diff.changes) lines.push(`  ~ ${change}`);
  for (const entry of diff.added) lines.push(`  + ${describeEntry(entry)}`);
  for (const entry of diff.removed) lines.push(`  - ${describeEntry(entry)}`);
  return lines.join('\n');
}

export function snapshotPath(expectedDir: string, repo: string, checker: string): string {
  return path.join(expectedDir, repo, `${checker}.json`);
}

interface RulingOptions {
  update: boolean;
  /** Writes only the snapshots that do not exist yet and leaves reviewed ones alone. */
  bootstrap: boolean;
  corpus: string;
  repos: string[];
  concurrency: number;
  expected: string;
}

export function parseRulingArgs(argv: readonly string[]): RulingOptions {
  const { values, tokens } = parseArgs({
    args: argv,
    tokens: true,
    options: {
      update: { type: 'boolean' },
      bootstrap: { type: 'boolean' },
      corpus: { type: 'string' },
      repos: { type: 'string' },
      concurrency: { type: 'string' },
      expected: { type: 'string' },
    },
  });
  const supplied = new Set<string>();
  for (const token of tokens) {
    if (token.kind !== 'option' || token.value === undefined) continue;
    if (!token.value.trim()) throw new Error(`--${token.name} requires a value.`);
    if (supplied.has(token.name)) throw new Error(`Specify --${token.name} only once.`);
    supplied.add(token.name);
  }
  const repos =
    values.repos
      ?.split(',')
      .map((name) => name.trim())
      .filter(Boolean) ?? RULING_REPOS;
  if (!repos.length || new Set(repos).size !== repos.length)
    throw new Error('--repos must name at least one repository without duplicates.');
  const unknown = repos.filter((name) => !RULING_REPOS.includes(name));
  if (unknown.length)
    throw new Error(`Not a ruling repo: ${unknown.join(', ')}. Choose from ${RULING_REPOS.join(', ')}.`);
  const concurrency = Number(values.concurrency ?? DEFAULT_CONCURRENCY);
  if (!Number.isSafeInteger(concurrency) || concurrency < 1)
    throw new Error('--concurrency must be a positive integer.');
  if (values.update && values.bootstrap) throw new Error('--update and --bootstrap exclude each other.');
  return {
    update: Boolean(values.update),
    bootstrap: Boolean(values.bootstrap),
    corpus: path.resolve(values.corpus ?? DEFAULT_CORPUS_DIR),
    repos,
    concurrency,
    expected: path.resolve(values.expected ?? DEFAULT_EXPECTED_DIR),
  };
}

function readSnapshot(file: string): RulingSnapshot | undefined {
  return fs.existsSync(file) ? parseJsonFile<RulingSnapshot>(file) : undefined;
}

// Snapshots are only comparable on the exact pinned commit.
function checkoutProblem(repo: CorpusRepo, repoDir: string): string | undefined {
  if (!fs.existsSync(repoDir)) return `${repo.name}: no checkout at ${repoDir}`;
  const head = gitHead(repoDir);
  return head === repo.commit
    ? undefined
    : `${repo.name}: checkout is at ${head ?? 'unknown'}, manifest pins ${repo.commit}`;
}

async function scanRepo(repo: CorpusRepo, options: RulingOptions) {
  const repoDir = path.join(options.corpus, repo.name);
  const { outputs } = await runLoadwiseCombinedAsync({ loadwiseDir: packageRoot, repoDir, repoName: repo.name });
  const readLines = createLineReader(repoDir);
  return outputs.map(({ pillar, scan }) => {
    const located = normalizeFindings(
      scan?.findings ?? [],
      { repo: repo.name, checker: pillar, loadwiseDir: packageRoot, repoDir },
      readLines,
    );
    return { checker: pillar, scan, located, snapshot: buildSnapshot(repo, pillar, scan, located) };
  });
}

export async function main(argv: readonly string[]): Promise<number> {
  const options = parseRulingArgs(argv);
  const manifest = parseJsonFile<{ repos: CorpusRepo[] }>(packagePath('bench', 'corpus', 'manifest.json'));
  const repos = options.repos.map((name) => {
    const repo = manifest.repos.find((entry) => entry.name === name);
    if (!repo) throw new Error(`${name} is not in bench/corpus/manifest.json.`);
    return repo;
  });
  const problems = repos.flatMap((repo) => checkoutProblem(repo, path.join(options.corpus, repo.name)) ?? []);
  for (const problem of problems) console.error(problem);
  if (problems.length) return 1;

  const scanned = await runPool(
    repos.map((repo) => () => scanRepo(repo, options)),
    options.concurrency,
  );
  const units = scanned.flat();
  return options.update || options.bootstrap ? writeSnapshots(units, options) : checkSnapshots(units, options, repos);
}

type ScannedUnit = Awaited<ReturnType<typeof scanRepo>>[number];

function checkSnapshots(units: readonly ScannedUnit[], options: RulingOptions, repos: readonly CorpusRepo[]): number {
  let failed = false;
  for (const { checker, located, snapshot } of units) {
    const file = snapshotPath(options.expected, snapshot.repo, checker);
    const diff = diffSnapshots(`${snapshot.repo} ${checker}`, readSnapshot(file), snapshot, located);
    if (!hasDifferences(diff)) continue;
    console.log(formatDiff(diff));
    failed = true;
  }
  if (!failed) console.log(`Ruling matches for ${repos.length} repos x ${Object.keys(PILLARS).length} checkers.`);
  return failed ? 1 : 0;
}

// Reviewed snapshots are replaced only after the whole batch is known to be good: one crashed checker must not leave
// a half-updated set.
function writeSnapshots(units: readonly ScannedUnit[], options: RulingOptions): number {
  const targets = units.filter(
    ({ checker, snapshot }) => options.update || !fs.existsSync(snapshotPath(options.expected, snapshot.repo, checker)),
  );
  const unrecordable = targets.filter(({ scan, snapshot }) => !scan || !isRecordable(snapshot));
  for (const { checker, snapshot } of unrecordable)
    console.error(`${snapshot.repo} ${checker}: ${snapshot.status}; no snapshot was written.`);
  if (unrecordable.length) return 1;
  for (const { checker, snapshot } of targets) {
    const file = snapshotPath(options.expected, snapshot.repo, checker);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    writeFileAtomic(file, JSON.stringify(snapshot, null, 2) + '\n');
  }
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  main(process.argv.slice(2))
    .then((code) => {
      process.exitCode = code;
    })
    .catch((error: unknown) => {
      console.error(error instanceof Error ? error.message : String(error));
      process.exitCode = 1;
    });
