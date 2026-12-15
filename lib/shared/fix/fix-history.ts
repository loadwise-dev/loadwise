import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createHash, randomUUID } from 'node:crypto';
import { isAgentSession } from '../agent/agent-session.js';
import { renameWithRetry, temporarySibling } from '../system/atomic-write.js';
import type { Finding, FindingFix, FixChange } from '../types.js';
import type { HistoryStorage, ReviewOutcome } from '../types/review-history.js';
import { findProjectRoot } from '../agent/agent-init.js';
import { realDirectory } from '../project-root.js';
import { realTarget } from '../system/real-target.js';
import { pillars } from '../reporting/pillars.js';
import { isRecord } from '../system/is-record.js';
import { CliUsageError } from '../system/sentry.js';
import { reversalProof } from './fix-reversal-proof.js';
import { withReversalLock } from './reversal-lock.js';
import type { ReversalProof } from './fix-reversal-proof.js';
import type { FileUpdate } from '../types/fix-run.js';

type OutcomeGroup = 'applied' | 'planned' | 'manual' | 'pendingReview' | 'alreadyApplied' | 'failed';
type ReversalState = 'applying' | 'applied' | 'reversing' | 'reversed';

/** A finding as a history receipt records it, with the checker that reported it. */
interface ReceiptFinding {
  id?: string;
  checker?: string;
  ruleId: string;
  file?: string;
  line?: number;
  column?: number;
  message: string;
  related?: unknown;
  fix?: Pick<FindingFix, 'note' | 'requiresReview' | 'requiresExplicitSelection' | 'changes'>;
}

/** A finding id (or a record with one) a fix run could not apply or found already applied. */
type OutcomeItem = string | { id: string; [detail: string]: unknown };

interface TaggedOutcome {
  id: string;
  checker: string;
  [detail: string]: unknown;
}

interface ReceiptGroups {
  applied: ReceiptFinding[];
  planned?: ReceiptFinding[];
  manual: ReceiptFinding[];
  pendingReview: ReceiptFinding[];
  alreadyApplied: TaggedOutcome[];
  failed: TaggedOutcome[];
}

/** One finding or outcome inside a stored history record. */
interface StoredEntry {
  id?: string;
  checker?: string;
  [detail: string]: unknown;
}

/** A history receipt and its public projection. */
interface HistoryRecord {
  at?: string;
  directory?: string;
  reversal?: ReversalProof;
  reversalId?: string;
  reversalState?: ReversalState;
  applied?: StoredEntry[];
  planned?: StoredEntry[];
  manual?: StoredEntry[];
  pendingReview?: StoredEntry[];
  alreadyApplied?: StoredEntry[];
  failed?: StoredEntry[];
  outcomes?: ReviewOutcome[];
}

interface BulkFixResult {
  applied: Finding[];
  manual: Finding[];
  pendingReview: Finding[];
}

interface CheckerHistory {
  begin(): (change: FixChange) => number;
  accept(finding: Finding): void;
  plan(finding: Finding, changes?: FixChange[]): void;
  finish(
    alreadyApplied: readonly OutcomeItem[],
    failed: readonly OutcomeItem[],
    findings?: readonly Finding[],
    deferredReview?: ReadonlySet<Finding>,
  ): void;
}

interface HistoryReport {
  enabled: boolean;
  runs: HistoryRecord[];
  reviews: ReviewOutcome[];
}

const runFile = /^\d{13}-\d{20}-[0-9a-f-]{36}\.json$/;
const reviewFile = /^\d{13}-\d{20}-[0-9a-f-]{36}\.review\.json$/;
const outcomes: readonly OutcomeGroup[] = ['applied', 'planned', 'manual', 'pendingReview', 'alreadyApplied', 'failed'];

function stateHome(): string {
  const home = os.homedir();
  const windows = process.platform === 'win32';
  const configured = windows ? process.env.LOCALAPPDATA : process.env.XDG_STATE_HOME;
  if (configured && path.isAbsolute(configured)) return configured;
  return windows ? path.join(home, 'AppData', 'Local') : path.join(home, '.local', 'state');
}

function within(root: string, target: string): boolean {
  const relative = path.relative(root, target);
  return relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative);
}

function privateEntry(file: string, stat: fs.Stats | fs.BigIntStats): void {
  if (
    stat.isSymbolicLink() ||
    (process.getuid && (Number(stat.uid) !== process.getuid() || Number(stat.mode) & 0o077))
  ) {
    throw new Error('Expected a private, user-owned Loadwise history path: ' + file);
  }
}

// The folders from the project root up to the Git top level. Outside Git, or when the walk reaches the home folder
// (a dotfiles repository) or a folder holding the Loadwise state, only the project root: history there would sit
// inside the checkout it describes.
function historyCandidates(projectRoot: string): string[] {
  const home = realDirectory(os.homedir());
  const base = stateHome();
  const stateFolders = [base, realDirectory(base)].map((folder) => path.join(folder, 'loadwise'));
  const candidates: string[] = [];
  for (let current = projectRoot; ; current = path.dirname(current)) {
    if (current === home || stateFolders.some((folder) => within(current, folder))) return [projectRoot];
    candidates.push(current);
    if (fs.existsSync(path.join(current, '.git'))) return candidates;
    if (path.dirname(current) === current) return [projectRoot];
  }
}

// History belongs to the repository, so a fix run in a workspace package is recorded where `agent history` at the
// root reads it. New storage goes to the outermost candidate that already has history, then the Git top level.
// That write root comes first; the other candidates follow so reads still find history earlier releases stored
// per workspace package.
function historyRoots(project: string): string[] {
  const candidates = historyCandidates(fs.realpathSync.native(findProjectRoot(project)));
  const suffixes = ['', agentOnlySuffix, reversalOnlySuffix, pendingSuffix];
  const hasHistory = (directory: string) => suffixes.some((suffix) => storageAt(directory, false, suffix));
  const writeRoot = candidates.findLast(hasHistory) ?? candidates[candidates.length - 1];
  return [writeRoot, ...candidates.filter((candidate) => candidate !== writeRoot).reverse()];
}

// Creates, or opens, the store new history goes to.
function storage(project: string, suffix = ''): HistoryStorage {
  return storageAt(historyRoots(project)[0], true, suffix);
}

// Every existing store of this kind, the write root's first.
function existingStorages(project: string, suffix = ''): HistoryStorage[] {
  return historyRoots(project)
    .map((root) => storageAt(root, false, suffix))
    .filter(isHistoryStorage);
}

function storageAt(root: string, create: true, suffix?: string): HistoryStorage;
function storageAt(root: string, create: boolean, suffix?: string): HistoryStorage | undefined;
function storageAt(root: string, create: boolean, suffix = ''): HistoryStorage | undefined {
  const parts = ['loadwise', 'review-history', createHash('sha256').update(root).digest('hex') + suffix];
  const base = stateHome();
  const destination = path.join(base, ...parts);
  if (within(root, destination)) throw new Error('Loadwise review history must be outside the project.');
  if (create) fs.mkdirSync(base, { recursive: true, mode: 0o700 });
  const baseStat = fs.lstatSync(base, { throwIfNoEntry: false });
  if (!baseStat) return;
  if (baseStat.isSymbolicLink()) {
    const setting = process.platform === 'win32' ? 'LOCALAPPDATA' : 'XDG_STATE_HOME';
    throw new Error(
      `Linked Loadwise state base. Set ${setting} to an absolute user-owned state directory outside this project.`,
    );
  }
  if (!baseStat.isDirectory() || (process.getuid && (baseStat.uid !== process.getuid() || baseStat.mode & 0o022))) {
    throw new Error('Expected a user-owned local state directory: ' + base);
  }
  let directory = fs.realpathSync.native(base);
  if (within(root, path.join(directory, ...parts)))
    throw new Error('Loadwise review history must be outside the project.');
  for (const part of parts) {
    directory = path.join(directory, part);
    if (create) fs.mkdirSync(directory, { recursive: true, mode: 0o700 });
    const stat = fs.lstatSync(directory, { throwIfNoEntry: false });
    if (!stat) return;
    privateEntry(directory, stat);
    if (!stat.isDirectory()) throw new Error('Expected a review history directory: ' + directory);
  }
  return { root, directory };
}

function enableHistory(project: string): string {
  return storage(project).directory;
}

const pendingSuffix = '.pending';

// An inbox shares the checkout's private storage rules but does not opt the user into fix history.
function pendingReviewStorage(directory: string, create: true): HistoryStorage;
function pendingReviewStorage(directory: string, create: false): HistoryStorage[];
function pendingReviewStorage(directory: string, create: boolean): HistoryStorage | HistoryStorage[] {
  const project = fs.realpathSync.native(directory);
  return create ? storage(project, pendingSuffix) : existingStorages(project, pendingSuffix);
}

// The original directory means the user explicitly enabled recording for manual CLI fixes.
const agentOnlySuffix = '.agent';
// Holds the receipts of `fix --record-reversal` runs outside an agent session in a project that never opted
// in, so a one-off reversal does not turn history on.
const reversalOnlySuffix = '.reversal';

function isHistoryStorage(history: HistoryStorage | undefined): history is HistoryStorage {
  return history !== undefined;
}

// The storages an opt-in or an agent session created; their existence means history is on.
function recordingHistory(project: string): HistoryStorage[] {
  return [...existingStorages(project), ...existingStorages(project, agentOnlySuffix)];
}

function readableHistory(project: string): HistoryStorage[] {
  return [...recordingHistory(project), ...existingStorages(project, reversalOnlySuffix)];
}

function sourceHistoryProject(directory: string, files: readonly string[]): string | null {
  if (!files.length) return directory;
  const roots = [...new Set(files.map((file) => findProjectRoot(path.dirname(path.resolve(file)))))];
  if (roots.length === 1) return roots[0];
  if (isAgentSession() || roots.some((root) => historyForFix(root))) {
    console.error(
      'Review history cannot record fixes spanning separate projects. Run each project separately to record its edits.',
    );
  }
  return null;
}

function historyForFix(project: string | null): HistoryStorage | undefined {
  if (project === null) return;
  try {
    return existingStorages(project)[0] ?? (isAgentSession() ? storage(project, agentOnlySuffix) : undefined);
  } catch (error) {
    console.error('Loadwise review history unavailable: ' + (error instanceof Error ? error.message : String(error)));
  }
}

// Receipts contain the finding and its edited lines. Examples and unrelated source file contents
// stay out.
function receiptFinding(finding: Finding, checker?: string, changes?: FixChange[]): ReceiptFinding {
  const { id, ruleId, file, line, column, message, related, fix } = finding;
  return {
    id,
    checker: typeof finding.checker === 'string' ? finding.checker : checker,
    ruleId,
    file,
    line,
    column,
    message,
    related,
    ...(fix && {
      fix: {
        note: fix.note,
        requiresReview: fix.requiresReview,
        requiresExplicitSelection: fix.requiresExplicitSelection,
        changes: changes ?? fix.changes,
      },
    }),
  };
}

function publishRecord(file: string, data: object, assertCurrent?: () => void): void {
  const temporary = temporarySibling(file);
  const fd = fs.openSync(temporary, 'wx', 0o600);
  try {
    try {
      fs.writeFileSync(fd, JSON.stringify(data));
    } finally {
      fs.closeSync(fd);
    }
    renameWithRetry(temporary, file, assertCurrent);
  } finally {
    fs.rmSync(temporary, { force: true });
  }
}

function writeRecord(
  directory: string,
  filenameSuffix: string,
  data: object,
  commit?: (runId: string) => void,
): string {
  const timestamp = new Date();
  // Same-millisecond decisions must replay in the order they were written.
  const sequence = process.hrtime.bigint().toString().padStart(20, '0');
  const id = [timestamp.getTime(), sequence, randomUUID()].join('-');
  const publish = () => {
    publishRecord(path.join(directory, id + filenameSuffix), {
      at: timestamp.toISOString(),
      ...data,
      ...(commit && { reversalState: 'applying' }),
    });
    commit?.(id);
    return id;
  };
  return commit ? withReversalLock(directory, id, publish) : publish();
}

function writeReceipt(
  history: HistoryStorage | undefined,
  directory: string,
  groups: ReceiptGroups,
  reversal?: { proof: ReversalProof; commit?: (runId: string) => void },
): string | undefined {
  if (!history || (!groups.applied.length && !groups.planned?.length)) return;
  try {
    const inProject = (change: FixChange) => within(history.root, realTarget(path.resolve(directory, change.file)));
    const intended = [...groups.applied, ...(groups.planned ?? [])];
    if (!intended.every((finding: ReceiptFinding) => (finding.fix?.changes ?? []).every(inProject))) {
      throw new Error('an edited file lies outside the initialized project');
    }
    for (const finding of groups.pendingReview) {
      if (finding.fix) finding.fix.changes = finding.fix.changes.filter(inProject);
    }
    const record = { directory: path.resolve(directory), ...groups, ...(reversal && { reversal: reversal.proof }) };
    return writeRecord(history.directory, '.json', record, reversal?.commit);
  } catch (error) {
    if (reversal) throw error;
    console.error(
      'Fixes were applied, but Loadwise could not save their review history: ' +
        (error instanceof Error ? error.message : String(error)),
    );
  }
}

function recordBulk(
  directory: string,
  result: BulkFixResult,
  updates?: readonly FileUpdate[],
  commit?: (runId: string) => void,
): string | undefined {
  const history = updates
    ? (existingStorages(directory)[0] ?? storage(directory, isAgentSession() ? agentOnlySuffix : reversalOnlySuffix))
    : historyForFix(directory);
  if (!history) return;
  const pack = (findings: Finding[]) => findings.map((finding: Finding) => receiptFinding(finding));
  return writeReceipt(
    history,
    directory,
    {
      applied: pack(result.applied),
      manual: pack(result.manual),
      pendingReview: pack(result.pendingReview),
      alreadyApplied: [],
      failed: [],
    },
    updates && { proof: reversalProof(directory, updates), commit },
  );
}

function checkerHistory(project: string | null, directory: string, checker: string): CheckerHistory | undefined {
  const history = historyForFix(project);
  if (!history) return;
  const applied: ReceiptFinding[] = [];
  let planned: ReceiptFinding[] | undefined;
  let pending: FixChange[] | undefined;
  return {
    begin() {
      const collected: FixChange[] = [];
      pending = collected;
      return (change: FixChange) => collected.push(change);
    },
    accept(finding: Finding) {
      applied.push(receiptFinding(finding, checker, pending));
    },
    plan(finding, changes) {
      planned ??= [];
      planned.push(receiptFinding(finding, checker, changes));
    },
    finish(alreadyApplied, failed, findings = [], deferredReview) {
      if (!applied.length && !planned?.length) return;
      const tagged = (items: readonly OutcomeItem[]): TaggedOutcome[] =>
        items.map((item: OutcomeItem) => ({ ...(typeof item === 'string' ? { id: item } : item), checker }));
      const groups: ReceiptGroups = {
        applied,
        planned,
        manual: [],
        pendingReview: [],
        alreadyApplied: tagged(alreadyApplied),
        failed: tagged(failed),
      };
      const handled = new Set(
        [...applied, ...(planned ?? []), ...groups.alreadyApplied, ...groups.failed].map(({ id }) => id),
      );
      for (const finding of findings) {
        if (handled.has(finding.id)) continue;
        const remaining = finding.fix || deferredReview?.has(finding) ? groups.pendingReview : groups.manual;
        remaining.push(receiptFinding(finding, checker));
      }
      writeReceipt(history, directory, groups);
    },
  };
}

function parseReceipt(text: string, file: string): HistoryRecord {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new Error('Invalid Loadwise history file: ' + file);
  }
  if (!isRecord(parsed)) throw new Error('Invalid Loadwise history file: ' + file);
  return parsed;
}

function readReceipt(directory: string, name: string): HistoryRecord {
  const file = path.join(directory, name);
  // Bigint stats keep NTFS file ids exact for the identity check below.
  const stat = fs.lstatSync(file, { bigint: true });
  privateEntry(file, stat);
  if (!stat.isFile() || Number(stat.nlink) !== 1) throw new Error('Invalid Loadwise history file: ' + file);
  const fd = fs.openSync(file, fs.constants.O_RDONLY | (fs.constants.O_NOFOLLOW ?? 0));
  try {
    const opened = fs.fstatSync(fd, { bigint: true });
    if (stat.dev !== opened.dev || stat.ino !== opened.ino)
      throw new Error('Review history changed while opening: ' + file);
    return parseReceipt(fs.readFileSync(fd, 'utf8'), file);
  } finally {
    fs.closeSync(fd);
  }
}

function locateReversal(directory: string, runId: string) {
  const filename = runId + '.json';
  if (!runFile.test(filename)) throw new Error('Invalid fix run ID. Use the ID printed when the fix was recorded.');
  const matches = readableHistory(directory).filter(({ directory: recordsDirectory }) =>
    fs.lstatSync(path.join(recordsDirectory, filename), { throwIfNoEntry: false }),
  );
  if (matches.length !== 1) throw new Error('No unique matching fix receipt in this project: ' + runId);
  return { filename, recordsDirectory: matches[0].directory };
}

function withReversalReceiptLock<Result>(directory: string, runId: string, run: () => Result): Result {
  return withReversalLock(locateReversal(directory, runId).recordsDirectory, runId, run);
}

function readReversalReceipt(directory: string, runId: string) {
  const { filename, recordsDirectory } = locateReversal(directory, runId);
  const receipt = readReceipt(recordsDirectory, filename);
  if (
    typeof receipt.directory !== 'string' ||
    !path.isAbsolute(receipt.directory) ||
    realTarget(receipt.directory) !== realTarget(directory)
  )
    throw new Error('This fix receipt belongs to a different project directory.');
  if (
    !Array.isArray(receipt.applied) ||
    receipt.applied.length === 0 ||
    !Array.isArray(receipt.failed) ||
    receipt.failed.length !== 0 ||
    !receipt.reversal
  )
    throw new Error('This incomplete or legacy receipt has no reversible evidence.');
  if (receipt.reversalState === 'reversed') throw new Error('This fix run has already been reversed.');
  return {
    proof: receipt.reversal,
    state: receipt.reversalState,
    setState(reversalState: ReversalState) {
      publishRecord(path.join(recordsDirectory, filename), { ...receipt, reversalState }, () => {
        if (JSON.stringify(readReceipt(recordsDirectory, filename)) !== JSON.stringify(receipt))
          throw new Error('This reversal receipt changed while processing it.');
      });
      receipt.reversalState = reversalState;
    },
    // An apply that failed and restored every file left nothing to reverse.
    discard() {
      fs.rmSync(path.join(recordsDirectory, filename), { force: true });
    },
  };
}

function selectOutcomes(run: HistoryRecord, selected: ReadonlySet<string>): HistoryRecord | undefined {
  if (!selected.size) return run;
  for (const key of outcomes) {
    if (key === 'planned' && !run.planned) continue;
    run[key] = (run[key] ?? []).filter(
      (finding: StoredEntry) => finding.checker !== undefined && selected.has(finding.checker),
    );
  }
  if (outcomes.some((key) => (run[key] ?? []).length)) return run;
}

function reviewKey(outcome: Pick<ReviewOutcome, 'checker' | 'id'>): string {
  return outcome.checker + '/' + outcome.id;
}

function* records(histories: readonly HistoryStorage[], pattern: RegExp): Generator<HistoryRecord> {
  const files = histories.flatMap(({ directory }) =>
    fs
      .readdirSync(directory)
      .filter((name: string) => pattern.test(name))
      .map((name: string) => ({ directory, name })),
  );
  for (const { directory, name } of files.sort((first, second) => first.name.localeCompare(second.name))) {
    const receipt = readReceipt(directory, name);
    if (runFile.test(name) && receipt.reversal) {
      delete receipt.reversal;
      receipt.reversalId = name.slice(0, -'.json'.length);
      if (receipt.reversalState === 'applying' && receipt.applied) {
        receipt.planned = receipt.applied;
        receipt.applied = [];
      }
    }
    yield receipt;
  }
}

function latestReviews(histories: readonly HistoryStorage[]): Map<string, ReviewOutcome> {
  const entries = new Map<string, ReviewOutcome>();
  for (const record of records(histories, reviewFile)) {
    for (const outcome of record.outcomes ?? []) entries.set(reviewKey(outcome), outcome);
  }
  return entries;
}

function sameOutcome(previous: ReviewOutcome | undefined, current: ReviewOutcome): boolean {
  return (
    previous !== undefined &&
    previous.id === current.id &&
    previous.checker === current.checker &&
    previous.ruleId === current.ruleId &&
    previous.file === current.file &&
    previous.line === current.line &&
    previous.column === current.column &&
    previous.status === current.status &&
    previous.evidence === current.evidence
  );
}

function saveReviewOutcomes(project: string, outcomes: readonly ReviewOutcome[]): number {
  const histories = readableHistory(project);
  const history = recordingHistory(project)[0] ?? (isAgentSession() ? storage(project, agentOnlySuffix) : undefined);
  if (!history) throw new Error('Initialize local review history with loadwise agent init before saving outcomes.');
  const previous = latestReviews(histories);
  const changed: ReviewOutcome[] = [];
  for (const { id, checker, ruleId, file, line, column, status, evidence } of outcomes) {
    const outcome = { id, checker, ruleId, file, line, column, status, evidence };
    if (!sameOutcome(previous.get(reviewKey(outcome)), outcome)) changed.push(outcome);
  }
  if (changed.length) writeRecord(history.directory, '.review.json', { outcomes: changed });
  return changed.length;
}

function historyReport(project: string, args: readonly string[]): HistoryReport {
  // History always prints JSON, so --json is accepted as a no-op like on the other commands.
  const names = args.filter((arg: string) => arg !== '--json');
  const unknownFlag = names.find((arg: string) => arg.startsWith('-'));
  if (unknownFlag) throw new CliUsageError('Unknown option in agent history: ' + unknownFlag);
  const selected = new Set<string>(
    names
      .flatMap((arg: string) => arg.split(','))
      .map((name: string) => {
        const pillar = pillars.find((candidate) => candidate.name === name || candidate.jsonKey === name);
        if (!pillar) throw new CliUsageError('Unknown checker in agent history: ' + name);
        return pillar.name;
      }),
  );
  // Only the opt-in from agent init or an agent session turns history on. Receipts of one-off
  // `fix --record-reversal` runs are still listed while it is off, so a failed or interrupted apply
  // keeps a findable run ID for recovery.
  const enabled = recordingHistory(project).length > 0 || isAgentSession();
  const histories = readableHistory(project);
  const runs: HistoryRecord[] = [];
  for (const record of records(histories, runFile)) {
    const run = selectOutcomes(record, selected);
    if (run) runs.push(run);
  }
  const reviews = [...latestReviews(histories).values()].filter(
    (outcome) => !selected.size || selected.has(outcome.checker),
  );
  return { enabled, runs, reviews };
}

export {
  enableHistory,
  recordBulk,
  readReversalReceipt,
  withReversalReceiptLock,
  checkerHistory,
  historyReport,
  saveReviewOutcomes,
  sourceHistoryProject,
  historyCandidates,
  pendingReviewStorage,
};
