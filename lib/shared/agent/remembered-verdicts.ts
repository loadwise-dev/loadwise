// Review decisions an agent saved with `agent verify --save` that keep a finding out of later reports. A verdict
// stays in force only while the flagged line reads the same: any edit to that line brings the finding back.
import fs from 'node:fs';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { findProjectRoot, readableHistory, reviewFile, storedRecords } from '../fix/history-store.js';
import { relativePosix } from '../system/posix-path.js';
import { readAnchors } from '../reporting/anchors.js';
import type { Finding } from '../types.js';
import type { HistoryStorage, ReviewOutcome } from '../types/review-history.js';

/** Statuses that say the finding needs no change, so a later scan can hold it back. */
const rememberedStatuses: ReadonlySet<string> = new Set(['false-positive', 'intentional']);
const reasonPrefix = 'Reviewed by an agent: ';
const lineHashLength = 12;
// disambiguateLineFindingIds appends an ordinal to later occurrences of the same generated id.
const occurrenceId = /^([0-9a-f]{12})(?:-(\d+))?$/;

/**
 * The flagged line's anchor: the file relative to the history root and a hash of its text. The context hash
 * (enclosing declarations plus the whole statement's tokens) is the fallback for a line that was only reformatted.
 */
interface VerdictAnchor {
  rootFile: string;
  lineHash: string;
  contextHash?: string;
}

type FindingLocation = Pick<Finding, 'id' | 'ruleId' | 'file' | 'line' | 'column'>;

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

interface VerdictSource {
  real: string;
  text: string;
  lines?: string[];
}

interface VerdictSite extends VerdictSource {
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
 * time. Triage can use the same source for its excerpts and fingerprints. Saving a decision still reads the file
 * again to detect intervening edits. Paths are absolute.
 */
function primeVerdictContexts(locations: readonly { file: string; line?: number; column?: number }[]) {
  const sources = new Map<string, VerdictSource | undefined>();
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
  return (file: string) => {
    const source = sources.get(file);
    if (!source) return;
    source.lines ??= source.text.split(/\r\n|\n|\r/);
    return source;
  };
}

function hashesAt(site: VerdictSite): Pick<VerdictAnchor, 'lineHash' | 'contextHash'> | undefined {
  const flagged = (site.lines ?? site.text.split(/\r\n|\n|\r/))[site.line - 1];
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
  source: string | VerdictSource,
  line: number,
  column: number | undefined,
): Pick<VerdictAnchor, 'lineHash' | 'contextHash'> | undefined {
  if (typeof source !== 'string') return hashesAt({ ...source, line, column });
  const real = realFile(source);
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

const emptyEvidence =
  /^(?:n\/?a|none|tbd|todo|ok|done|passed|reviewed|fixed|verified|intentional|false[- ]positive|deferred)[.!]?$/i;

function hasEvidence(value: unknown): boolean {
  return typeof value === 'string' && /[\p{L}\p{N}]/u.test(value) && !emptyEvidence.test(value.trim());
}

// Filter only after indexing so a damaged replacement cannot revive an older verdict.
function canHideFinding(outcome: ReviewOutcome): boolean {
  return isRemembered(outcome) && hasEvidence(outcome.evidence);
}

function readHistories(fileBase: string): HistoryStorage[] {
  try {
    return readableHistory(fileBase);
  } catch {
    // An unreadable or untrusted history store must not fail a scan; findings are then reported as usual.
    return [];
  }
}

interface RecordedOutcome extends ReviewOutcome {
  receipt: string;
}

// Every readable store's review decisions, oldest first across stores: a project initialized after an agent session
// keeps both stores, and the newest decision must win whichever store holds it. A damaged store is skipped so its
// verdicts leave findings visible rather than failing the scan.
function* mergedReviewOutcomes(histories: readonly HistoryStorage[]): Generator<RecordedOutcome> {
  const records: { name: string; root: string; outcomes: readonly ReviewOutcome[] }[] = [];
  for (const history of histories) {
    const start = records.length;
    try {
      for (const { name, receipt } of storedRecords([history], reviewFile))
        if (Array.isArray(receipt.outcomes)) records.push({ name, root: history.root, outcomes: receipt.outcomes });
    } catch {
      // A later unreadable record could have reversed any of this store's earlier decisions.
      records.length = start;
    }
  }
  records.sort((first, second) => first.name.localeCompare(second.name));
  for (const { name, root, outcomes } of records) {
    for (const outcome of outcomes) {
      const recorded = { ...outcome, receipt: name };
      // Older releases wrote package-local receipts. A later repository-wide decision must match the same file.
      if (root !== histories[0].root && typeof recorded.rootFile === 'string' && recorded.rootFile)
        recorded.rootFile = relativePosix(histories[0].root, path.resolve(root, recorded.rootFile));
      yield recorded;
    }
  }
}

type VerdictIndex = Map<string, RecordedOutcome[]>;

// A rewrap changes the base id. The ordinal still distinguishes siblings that remain together on one line.
function differentOccurrences(left?: string, right?: string, sameBase = false): boolean {
  if (!left || !right || left === right) return false;
  const saved = occurrenceId.exec(left);
  const current = occurrenceId.exec(right);
  return !!saved && !!current && (!sameBase || saved[1] === current[1]) && saved[2] !== current[2];
}

// An update saves only changed decisions. Preserve other occurrences judged together or distinguished by id.
function indexDecision(index: VerdictIndex, key: string, outcome: RecordedOutcome): void {
  let group = index.get(key) ?? [];
  if (group.length && group[0].receipt !== outcome.receipt) {
    const updatesKnownId = outcome.id && group.some((item) => item.id === outcome.id);
    group = group.filter(
      (item) =>
        item.receipt === outcome.receipt ||
        (updatesKnownId ? item.id !== outcome.id : differentOccurrences(item.id, outcome.id, true)),
    );
  }
  group.push(outcome);
  index.set(key, group);
}

// The latest decision per rule and anchored line wins, so a later "verified" for the same line lifts an older
// false-positive verdict even when the finding id changed in between. The context index follows the same rule.
function verdictsIn(outcomes: Iterable<RecordedOutcome>): Set<ReviewOutcome> {
  const byLine: VerdictIndex = new Map();
  const byContext: VerdictIndex = new Map();
  const latestReceipt = new Map<string, string>();
  const lineIdentity = ({ ruleId, rootFile, lineHash, id }: RecordedOutcome) =>
    [ruleId, rootFile, lineHash, id].join('\0');
  for (const outcome of outcomes) {
    const { ruleId, rootFile, lineHash, contextHash } = outcome;
    if (!ruleId || !rootFile) continue;
    if (lineHash) {
      const key = verdictKey(ruleId, rootFile, lineHash);
      if (outcome.id && byLine.has(key)) latestReceipt.set(lineIdentity(outcome), outcome.receipt);
      indexDecision(byLine, key, outcome);
    }
    if (contextHash) indexDecision(byContext, contextKey(ruleId, rootFile, contextHash), outcome);
  }
  // Context-bearing verdicts are replayed from their newest context group only. Otherwise a rewrapped
  // statement can still recover a superseded verdict through its old line hash.
  const active = new Set<ReviewOutcome>();
  for (const group of byLine.values())
    for (const outcome of group) if (!outcome.contextHash && canHideFinding(outcome)) active.add(outcome);
  for (const group of byContext.values()) {
    for (const outcome of group) {
      if (!canHideFinding(outcome)) continue;
      // Renaming a declaration changes its context, but a unique unchanged line keeps its finding id.
      const newer = latestReceipt.size ? latestReceipt.get(lineIdentity(outcome)) : undefined;
      if (newer !== undefined && newer !== outcome.receipt) continue;
      active.add(outcome);
    }
  }
  return active;
}

interface VerdictStore {
  root: string;
  /** Active verdicts per rule and file, so a finding in a file without verdicts never reads or parses it. */
  byFile: ReadonlyMap<string, readonly ReviewOutcome[]>;
}

// The loader normalizes all receipts against the first store before indexing.
function loadVerdicts(histories: readonly HistoryStorage[]): VerdictStore[] {
  if (!histories.length) return [];
  const byFile = new Map<string, ReviewOutcome[]>();
  for (const outcome of verdictsIn(mergedReviewOutcomes(histories))) {
    if (!outcome.ruleId || !outcome.rootFile) continue;
    const key = fileKey(outcome.ruleId, outcome.rootFile);
    const candidates = byFile.get(key);
    if (candidates) candidates.push(outcome);
    else byFile.set(key, [outcome]);
  }
  if (!byFile.size) return [];
  return [{ root: histories[0].root, byFile }];
}

const hiddenByVerdict = new Set<string>();
let reportsHiddenAtExit = false;

// The summary goes to stderr once per process, so scans that apply verdicts repeatedly still print one line.
function noteHiddenByVerdict(finding: FindingLocation, absoluteFile: string): void {
  hiddenByVerdict.add([finding.ruleId, absoluteFile, finding.line, finding.column].join('\0'));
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

// A statement's hash describes every diagnostic in it. After a rewrap, two different calls can both be the
// first occurrence on their new line. Only index peers when matching a moved verdict, once per rule and file.
function ambiguousContexts(fileBase: string, findings: readonly FindingLocation[]) {
  let peers: Map<string, FindingLocation[]> | undefined;
  const ambiguous = new Set<string>();
  return (finding: FindingLocation, absolute: string, file: FileLines, context: string) => {
    if (findings.length < 2 || !finding.id || !occurrenceId.test(finding.id)) return false;
    if (!peers) {
      peers = new Map();
      for (const item of findings) {
        if (!item.file || !item.line) continue;
        const key = fileKey(item.ruleId, path.resolve(fileBase, item.file));
        const group = peers.get(key) ?? [];
        group.push(item);
        peers.set(key, group);
      }
    }
    const key = fileKey(finding.ruleId, absolute);
    const group = peers.get(key);
    const identity = (id: string | undefined, hash: string) => [key, hash, occurrenceId.exec(id ?? '')?.[2]].join('\0');
    if (group && group.length > 1) {
      peers.delete(key);
      const sites = group.map(({ line, column }) => ({ ...file, line: line ?? 0, column }));
      readContextHashes(sites);
      const seen = new Set<string>();
      const record = (candidate: string) => {
        if (seen.has(candidate)) ambiguous.add(candidate);
        seen.add(candidate);
      };
      for (const [index, site] of sites.entries()) {
        const hash = contextHashAt(site);
        if (!hash) continue;
        // Without a suffix the saved id may have named the only call on a line before two lines were joined.
        const anyOccurrence = identity(undefined, hash);
        record(anyOccurrence);
        const specific = identity(group[index].id, hash);
        if (specific !== anyOccurrence) record(specific);
      }
    }
    return ambiguous.has(identity(finding.id, context));
  };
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
  options: { announce?: boolean; findings?: readonly FindingLocation[] } = {},
): (finding: FindingLocation) => string | undefined {
  const { announce = true } = options;
  const ambiguous = ambiguousContexts(fileBase, options.findings ?? []);
  const storesByProject = new Map<string, VerdictStore[]>();
  const projectByDirectory = new Map<string, string>();
  const storesFor = (directory: string) => {
    let project = projectByDirectory.get(directory);
    if (project === undefined) {
      project = findProjectRoot(directory);
      projectByDirectory.set(directory, project);
    }
    let stores = storesByProject.get(project);
    if (!stores) {
      stores = loadVerdicts(readHistories(project));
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
    for (const { root, byFile } of storesFor(path.dirname(absolute))) {
      const real = realFile(absolute);
      if (real === undefined) continue;
      const candidates = byFile.get(fileKey(finding.ruleId, relativePosix(root, real)));
      if (!candidates) continue;
      const file = linesOf(absolute);
      const lineHash = file?.hashes[line - 1];
      if (!file || lineHash === undefined) continue;
      const repeated = (file.hashCounts.get(lineHash) ?? 0) > 1;
      const direct = candidates.find(
        (outcome) =>
          outcome.lineHash === lineHash &&
          sameLineOccurrence(outcome, finding) &&
          claimable(outcome, asker) &&
          (!needsSiteCheck(outcome, finding, repeated) ||
            sameSite(outcome, contextHashAt({ ...file, line, column }), line)),
      );
      const fallback =
        direct ??
        candidates.find(
          (outcome) =>
            outcome.contextHash !== undefined &&
            !file.hashCounts.has(outcome.lineHash ?? '') &&
            !differentOccurrences(outcome.id, finding.id) &&
            claimable(outcome, asker) &&
            outcome.contextHash === contextHashAt({ ...file, line, column }) &&
            !ambiguous(finding, absolute, file, outcome.contextHash),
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

// Reindentation keeps the id, even when a sibling moves into the saved column. A different scan root can change
// the id, so a matching column still counts unless the two ids explicitly name different occurrences.
function sameLineOccurrence(outcome: ReviewOutcome, finding: FindingLocation): boolean {
  if (!outcome.id || !finding.id || outcome.id === finding.id) return true;
  if (outcome.column !== undefined && finding.column !== undefined && outcome.column !== finding.column) return false;
  return !differentOccurrences(outcome.id, finding.id);
}

// Removing one of two identical lines can make its unreviewed twin unique and change its declaration-based id.
function needsSiteCheck(outcome: ReviewOutcome, finding: FindingLocation, repeated: boolean): boolean {
  return repeated || !!(outcome.contextHash && outcome.id && finding.id && outcome.id !== finding.id);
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
  for (const outcome of verdictsIn(mergedReviewOutcomes(readHistories(project)))) {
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

export {
  createVerdictSourceReader,
  hasEvidence,
  hashLine,
  isRemembered,
  listVerdicts,
  primeVerdictContexts,
  reasonPrefix,
  rememberedVerdicts,
  sourceFingerprint,
  verdictAnchor,
  verdictStats,
};
export type { ListedVerdict, RuleVerdictStats, VerdictAnchor };
