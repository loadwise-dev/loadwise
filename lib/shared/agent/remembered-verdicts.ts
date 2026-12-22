// Review decisions an agent saved with `agent verify --save` that keep a finding out of later reports. A verdict
// stays in force only while the flagged line reads the same: any edit to that line brings the finding back.
import fs from 'node:fs';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { findProjectRoot, readableHistory, reviewFile, storedRecords } from '../fix/history-store.js';
import { relativePosix } from '../system/posix-path.js';
import { readAnchors } from '../reporting/anchors.js';
import { watchedRepository, withoutSourceObservation } from '../system/source-observation.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import type { Finding } from '../types.js';
import type { HistoryStorage, ReviewOutcome } from '../types/review-history.js';

/** Statuses that say the finding needs no change, so a later scan can hold it back. */
const rememberedStatuses: ReadonlySet<string> = new Set(['false-positive', 'intentional']);
const reasonPrefix = 'Reviewed by an agent: ';
const lineHashLength = 12;

/**
 * The flagged line's anchor: the file relative to the history root and a hash of its text. The context hash
 * (enclosing declarations plus the whole statement's tokens) is the fallback for a line that was only reformatted.
 */
interface VerdictAnchor {
  rootFile: string;
  lineHash: string;
  contextHash?: string;
}

type FindingLocation = Pick<Finding, 'ruleId' | 'file' | 'line' | 'column'>;

// Same normalization as the corpus label hashes: reindenting or reflowing spaces keeps a verdict.
function hashLine(text: string): string {
  return createHash('sha1').update(text.replaceAll(/\s+/g, ' ').trim()).digest('hex').slice(0, lineHashLength);
}

function readSource(file: string): string | undefined {
  try {
    return fs.readFileSync(file, 'utf8');
  } catch {
    return undefined;
  }
}

function realFile(file: string): string | undefined {
  try {
    return fs.realpathSync.native(file);
  } catch {
    return undefined;
  }
}

interface VerdictSite {
  real: string;
  text: string;
  line: number;
  column?: number;
}

// Component files have no context hash.
const scriptFile = /\.[cm]?[jt]sx?$/i;
// Each hash with the text it was read from, so an edited file is read again.
const contextsBySite = new Map<string, { text: string; hash: string | undefined }>();
const siteOf = ({ real, line, column }: Omit<VerdictSite, 'text'>) => [real, line, column].join('\0');

// Verdicts are matched independently: a second finding in one statement keeps the ordinal it has as the only line
// asked about.
function readContextHashes(sites: readonly VerdictSite[]): void {
  const unread = sites.filter(
    (site) => scriptFile.test(site.real) && contextsBySite.get(siteOf(site))?.text !== site.text,
  );
  if (!unread.length) return;
  const anchors = readAnchors(
    unread.map(({ real, line, column }) => ({ file: real, line, column })),
    { texts: Object.fromEntries(unread.map(({ real, text }) => [real, text])), independent: true },
  );
  unread.forEach((site, index) =>
    contextsBySite.set(siteOf(site), { text: site.text, hash: anchors[index]?.contextFingerprint }),
  );
}

function contextHashAt(site: VerdictSite): string | undefined {
  readContextHashes([site]);
  return contextsBySite.get(siteOf(site))?.hash;
}

/**
 * Reads the context hashes of many findings in one engine request, ahead of the calls that ask for them one at a
 * time. Paths are absolute.
 */
function primeVerdictContexts(locations: readonly { file: string; line?: number; column?: number }[]): void {
  const sources = new Map<string, { real: string; text: string } | undefined>();
  const sourceOf = (file: string) => {
    if (!sources.has(file)) {
      const real = realFile(file);
      const text = real === undefined ? undefined : readSource(real);
      sources.set(file, real !== undefined && text !== undefined ? { real, text } : undefined);
    }
    return sources.get(file);
  };
  readContextHashes(
    locations.flatMap(({ file, line, column }) => {
      const source = line ? sourceOf(file) : undefined;
      return source && line ? [{ ...source, line, column }] : [];
    }),
  );
}

function hashesAt(site: VerdictSite): Pick<VerdictAnchor, 'lineHash' | 'contextHash'> | undefined {
  const flagged = site.text.split(/\r\n|\n|\r/)[site.line - 1];
  if (flagged === undefined) return;
  const contextHash = contextHashAt(site);
  return { lineHash: hashLine(flagged), ...(contextHash && { contextHash }) };
}

function createVerdictSourceReader() {
  return (real: string, line: number, column?: number) => {
    const text = readSource(real);
    if (text !== undefined) return hashesAt({ real, text, line, column });
  };
}

/** Anchors a saved decision to its line, or undefined when the file or line cannot be read. */
function verdictAnchor(
  historyRoot: string,
  absoluteFile: string,
  line: number | undefined,
  column?: number,
  read = createVerdictSourceReader(),
): VerdictAnchor | undefined {
  if (!line) return;
  const real = realFile(absoluteFile);
  if (real === undefined) return;
  const hashes = read(real, line, column);
  if (hashes) return { rootFile: relativePosix(historyRoot, real), ...hashes };
}

/** The flagged line's hashes as a report captured them, so a verdict saved later is checked against the same code. */
function sourceFingerprint(
  absoluteFile: string,
  line: number,
  column: number | undefined,
): Pick<VerdictAnchor, 'lineHash' | 'contextHash'> | undefined {
  const real = realFile(absoluteFile);
  if (real !== undefined) return createVerdictSourceReader()(real, line, column);
}

function verdictKey(ruleId: string, rootFile: string, lineHash: string): string {
  return [ruleId, rootFile, lineHash].join('\0');
}

function contextKey(ruleId: string, rootFile: string, contextHash: string): string {
  return ['context', ruleId, rootFile, contextHash].join('\0');
}

function fileKey(ruleId: string, rootFile: string): string {
  return ruleId + '\0' + rootFile;
}

function isRemembered(outcome: ReviewOutcome): boolean {
  return rememberedStatuses.has(outcome.status);
}

function readHistories(fileBase: string): HistoryStorage[] {
  try {
    return readableHistory(fileBase);
  } catch {
    // An unreadable or untrusted history store must not fail a scan; findings are then reported as usual.
    return [];
  }
}

// Every readable store's review decisions, oldest first across stores: a project initialized after an agent session
// keeps both stores, and the newest decision must win whichever store holds it. A damaged store is skipped so its
// verdicts leave findings visible rather than failing the scan.
function mergedReviewOutcomes(histories: readonly HistoryStorage[]): ReviewOutcome[] {
  const records: { name: string; outcomes: readonly ReviewOutcome[] }[] = [];
  for (const history of histories) {
    try {
      for (const { name, receipt } of storedRecords([history], reviewFile))
        records.push({ name, outcomes: receipt.outcomes ?? [] });
    } catch {
      continue;
    }
  }
  records.sort((first, second) => first.name.localeCompare(second.name));
  return records.flatMap(({ outcomes }) => outcomes);
}

/** The decisions that currently hold findings back, found by the one-line hash or, for a reformatted line, the context hash. */
interface VerdictIndex {
  byLine: Map<string, ReviewOutcome>;
  byContext: Map<string, ReviewOutcome>;
}

// The latest decision per rule and anchored line wins, so a later "verified" for the same line lifts an older
// false-positive verdict even when the finding id changed in between. The context index follows the same rule.
function verdictsIn(outcomes: readonly ReviewOutcome[]): VerdictIndex {
  const byLine = new Map<string, ReviewOutcome>();
  const byContext = new Map<string, ReviewOutcome>();
  for (const outcome of outcomes) {
    if (!outcome.ruleId || !outcome.rootFile) continue;
    if (outcome.lineHash) byLine.set(verdictKey(outcome.ruleId, outcome.rootFile, outcome.lineHash), outcome);
    if (outcome.contextHash) byContext.set(contextKey(outcome.ruleId, outcome.rootFile, outcome.contextHash), outcome);
  }
  for (const index of [byLine, byContext])
    for (const [key, outcome] of index) if (!isRemembered(outcome)) index.delete(key);
  return { byLine, byContext };
}

interface VerdictStore {
  root: string;
  verdicts: VerdictIndex & {
    /** Active verdicts per rule and file, so a finding in a file without verdicts never reads or parses it. */
    byFile: ReadonlyMap<string, readonly ReviewOutcome[]>;
  };
}

// All stores of one project share its root, so they form one merged index.
function loadVerdicts(histories: readonly HistoryStorage[]): VerdictStore[] {
  if (!histories.length) return [];
  const { byLine, byContext } = verdictsIn(mergedReviewOutcomes(histories));
  const byFile = new Map<string, ReviewOutcome[]>();
  for (const outcome of new Set([...byLine.values(), ...byContext.values()])) {
    if (!outcome.ruleId || !outcome.rootFile) continue;
    const key = fileKey(outcome.ruleId, outcome.rootFile);
    byFile.set(key, [...(byFile.get(key) ?? []), outcome]);
  }
  if (!byFile.size) return [];
  return [{ root: histories[0].root, verdicts: { byLine, byContext, byFile } }];
}

const hiddenByVerdict = new Set<string>();
let reportsHiddenAtExit = false;

// The summary goes to stderr once per process, so scans that apply verdicts repeatedly still print one line.
function noteHiddenByVerdict(finding: FindingLocation, absoluteFile: string): void {
  hiddenByVerdict.add([finding.ruleId, absoluteFile, finding.line].join('\0'));
  if (reportsHiddenAtExit) return;
  reportsHiddenAtExit = true;
  process.once('exit', () => {
    if (!hiddenByVerdict.size) return;
    const noun = hiddenByVerdict.size === 1 ? 'finding' : 'findings';
    process.stderr.write(
      `${hiddenByVerdict.size} ${noun} hidden by earlier review verdicts (loadwise agent verdicts list)\n`,
    );
  });
}

/** One file's lines, read once per lookup, with how many lines share each hash. */
interface FileLines {
  real: string;
  text: string;
  hashes: string[];
  hashCounts: Map<string, number>;
}

function readFileLines(absoluteFile: string): FileLines | undefined {
  const real = realFile(absoluteFile);
  if (real === undefined) return;
  let text: string;
  try {
    text = fs.readFileSync(real, 'utf8');
  } catch {
    return;
  }
  const hashes = text.split(/\r\n|\n|\r/).map(hashLine);
  const hashCounts = new Map<string, number>();
  for (const hash of hashes) hashCounts.set(hash, (hashCounts.get(hash) ?? 0) + 1);
  return { real, text, hashes, hashCounts };
}

/**
 * Returns a lookup from a finding to its remembered verdict reason. File paths in findings are relative to
 * fileBase. History is read from each finding's own project, so scanning a project from a parent folder still
 * finds the verdicts saved inside it; each project's history is read once per lookup. A verdict matches by the
 * flagged line's hash first; only when that fails does the context hash (see context-fingerprint.ts) decide.
 * Each verdict hides at most one finding: a line repeated in the file needs its context to match too, and the context
 * fallback never takes a verdict whose saved line still exists, since that line's own finding owns it.
 */
function rememberedVerdicts(
  fileBase: string,
  options: { announce?: boolean } = {},
): (finding: FindingLocation) => string | undefined {
  const { announce = true } = options;
  const storesByProject = new Map<string, VerdictStore[]>();
  const projectByDirectory = new Map<string, string>();
  let keyedDirectories: ReadonlySet<string> | undefined;
  const storesFor = (directory: string) => {
    let project = projectByDirectory.get(directory);
    if (project === undefined) {
      project = findProjectRoot(directory);
      projectByDirectory.set(directory, project);
    }
    let stores = storesByProject.get(project);
    if (!stores) {
      const histories = readHistories(project);
      // Nested packages often share the repository's store. An additional package-local store is not in the key.
      const directories = (keyedDirectories ??= keyedHistoryDirectories());
      const load = () => loadVerdicts(histories);
      stores = histories.every(({ directory }) => directories.has(directory)) ? withoutSourceObservation(load) : load();
      storesByProject.set(project, stores);
    }
    return stores;
  };
  const filesByPath = new Map<string, FileLines | undefined>();
  const linesOf = (absolute: string) => {
    if (!filesByPath.has(absolute)) filesByPath.set(absolute, readFileLines(absolute));
    return filesByPath.get(absolute);
  };
  // A repeated question about the same finding gets the same answer; no verdict hides two findings, including two
  // findings of one rule on one line, told apart by column.
  const claimedBy = new Map<ReviewOutcome, string>();
  const claimable = (outcome: ReviewOutcome, asker: string) => (claimedBy.get(outcome) ?? asker) === asker;
  const verdictFor = (finding: FindingLocation, absolute: string): ReviewOutcome | undefined => {
    const { line, column } = finding;
    if (!line) return;
    const asker = [finding.ruleId, absolute, line, column].join('\0');
    for (const { root, verdicts } of storesFor(path.dirname(absolute))) {
      const real = realFile(absolute);
      if (real === undefined) continue;
      const candidates = verdicts.byFile.get(fileKey(finding.ruleId, relativePosix(root, real)));
      if (!candidates) continue;
      const file = linesOf(absolute);
      const lineHash = file?.hashes[line - 1];
      if (!file || lineHash === undefined) continue;
      const repeated = (file.hashCounts.get(lineHash) ?? 0) > 1;
      const direct = candidates.find(
        (outcome) =>
          outcome.lineHash === lineHash &&
          claimable(outcome, asker) &&
          (!repeated || sameSite(outcome, contextHashAt({ ...file, line, column }), line)),
      );
      const fallback =
        direct ??
        candidates.find(
          (outcome) =>
            outcome.contextHash !== undefined &&
            !file.hashCounts.has(outcome.lineHash ?? '') &&
            claimable(outcome, asker) &&
            outcome.contextHash === contextHashAt({ ...file, line, column }),
        );
      if (!fallback) continue;
      claimedBy.set(fallback, asker);
      return fallback;
    }
  };
  return (finding) => {
    if (!finding.file) return;
    const absolute = path.resolve(fileBase, finding.file);
    const outcome = verdictFor(finding, absolute);
    if (!outcome) return;
    if (announce) noteHiddenByVerdict(finding, absolute);
    return reasonPrefix + outcome.evidence;
  };
}

// For a line repeated in the file, the context tells the copies apart; a verdict saved without one needs its line.
function sameSite(outcome: ReviewOutcome, contextHash: string | undefined, line: number): boolean {
  if (outcome.contextHash !== undefined) return outcome.contextHash === contextHash;
  return outcome.line === line;
}

/** One saved verdict, as `agent verdicts list` shows it. */
interface ListedVerdict {
  id: string;
  checker: string;
  ruleId: string;
  file: string;
  line?: number;
  status: string;
  evidence: string;
}

/** The verdicts that hold findings back right now. The line is the one the verdict was saved at. */
function listVerdicts(project: string, selection: { rule?: string } = {}): ListedVerdict[] {
  const listed: ListedVerdict[] = [];
  const { byLine, byContext } = verdictsIn(mergedReviewOutcomes(readHistories(project)));
  for (const outcome of new Set([...byLine.values(), ...byContext.values()])) {
    if (!outcome.ruleId || !outcome.rootFile) continue;
    if (selection.rule !== undefined && outcome.ruleId !== selection.rule) continue;
    listed.push({
      id: outcome.id,
      checker: outcome.checker,
      ruleId: outcome.ruleId,
      file: outcome.rootFile,
      ...(outcome.line !== undefined && { line: outcome.line }),
      status: outcome.status,
      evidence: outcome.evidence,
    });
  }
  return listed.sort((left, right) => left.ruleId.localeCompare(right.ruleId) || left.file.localeCompare(right.file));
}

/** Local per-rule share of reviewed findings that turned out to need no change, from saved verdicts only. */
interface RuleVerdictStats {
  ruleId: string;
  reviewed: number;
  falsePositive: number;
  intentional: number;
  fixed: number;
  verified: number;
  /** False positives over decisions that judged the finding (everything except deferred), 0..1. */
  falsePositiveRate: number;
}

function verdictStats(project: string): RuleVerdictStats[] {
  const byRule = new Map<string, RuleVerdictStats>();
  const latest = new Map<string, ReviewOutcome>();
  for (const outcome of mergedReviewOutcomes(readHistories(project)))
    if (outcome.ruleId) latest.set(outcome.checker + '/' + outcome.id, outcome);
  for (const outcome of latest.values()) {
    if (!outcome.ruleId || outcome.status === 'deferred') continue;
    const stats = byRule.get(outcome.ruleId) ?? {
      ruleId: outcome.ruleId,
      reviewed: 0,
      falsePositive: 0,
      intentional: 0,
      fixed: 0,
      verified: 0,
      falsePositiveRate: 0,
    };
    stats.reviewed++;
    if (outcome.status === 'false-positive') stats.falsePositive++;
    else if (outcome.status === 'intentional') stats.intentional++;
    else if (outcome.status === 'fixed') stats.fixed++;
    else if (outcome.status === 'verified') stats.verified++;
    byRule.set(outcome.ruleId, stats);
  }
  for (const stats of byRule.values()) stats.falsePositiveRate = stats.falsePositive / stats.reviewed;
  return [...byRule.values()].sort(
    (left, right) => right.reviewed - left.reviewed || left.ruleId.localeCompare(right.ruleId),
  );
}

function keyedHistoryDirectories(): ReadonlySet<string> {
  const topLevel = watchedRepository();
  if (!topLevel) return new Set();
  // For a launch outside Git the cache fingerprints the scanned project, which includes its repository's stores.
  const base = isPathInsideOrEqual(topLevel, process.cwd()) ? process.cwd() : topLevel;
  return withoutSourceObservation(() => new Set(readHistories(base).map(({ directory }) => directory)));
}

/** Changes whenever saved review decisions change, so a cached report is not replayed across a new verdict. */
function verdictsFingerprint(fileBase: string): string {
  const hash = createHash('sha256');
  for (const history of readHistories(fileBase)) {
    hash.update(`${history.directory}\0`);
    // A restored review can have the same name, size and timestamps but a different decision.
    for (const { name, receipt } of storedRecords([history], reviewFile)) {
      hash.update(JSON.stringify([name, receipt.outcomes])).update('\0');
    }
  }
  return hash.digest('hex').slice(0, lineHashLength);
}

export {
  createVerdictSourceReader,
  hashLine,
  isRemembered,
  listVerdicts,
  primeVerdictContexts,
  reasonPrefix,
  rememberedVerdicts,
  sourceFingerprint,
  verdictAnchor,
  verdictStats,
  verdictsFingerprint,
};
export type { ListedVerdict, RuleVerdictStats, VerdictAnchor };
