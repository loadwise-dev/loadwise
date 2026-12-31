import fs from 'node:fs';
import path from 'node:path';
import { randomUUID } from 'node:crypto';
import { isAgentSession } from '../agent/agent-session.js';
import { renameWithRetry, temporarySibling } from '../system/atomic-write.js';
import type { Finding, FindingFix, FixChange } from '../types.js';
import type { HistoryStorage, ReviewOutcome } from '../types/review-history.js';
import { realTarget } from '../system/real-target.js';
import { terminalSafe } from '../system/terminal-safe.js';
import { toPosixPath } from '../system/posix-path.js';
import { pillars } from '../reporting/pillars.js';
import { CliUsageError } from '../system/sentry.js';
import { reversalProof } from './fix-reversal-proof.js';
import { withReversalLock } from './reversal-lock.js';
import type { ReversalProof } from './fix-reversal-proof.js';
import {
  existingStorages,
  findProjectRoot,
  historyCandidates,
  latestReviews,
  readableHistory,
  readReceipt,
  recordingHistory,
  reviewFile,
  reviewKey,
  runFile,
  storage,
  storedRecords,
  within,
  agentOnlySuffix,
  pendingSuffix,
  reversalOnlySuffix,
} from './history-store.js';
import type { HistoryRecord, ReversalState, StoredEntry } from './history-store.js';
import type { FileUpdate } from '../types/fix-run.js';
import { createVerdictSourceReader, isRemembered, verdictAnchor } from '../agent/remembered-verdicts.js';
import type { VerdictAnchor } from '../agent/remembered-verdicts.js';

type OutcomeGroup = 'applied' | 'planned' | 'manual' | 'pendingReview' | 'alreadyApplied' | 'failed';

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
  fix?: Pick<FindingFix, 'note' | 'requiresReview' | 'safety' | 'requiresExplicitSelection' | 'changes'>;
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

const outcomes: readonly OutcomeGroup[] = ['applied', 'planned', 'manual', 'pendingReview', 'alreadyApplied', 'failed'];

function enableHistory(project: string): string {
  return storage(project).directory;
}

// An inbox shares the checkout's private storage rules but does not opt the user into fix history.
function pendingReviewStorage(directory: string, create: true): HistoryStorage;
function pendingReviewStorage(directory: string, create: false): HistoryStorage[];
function pendingReviewStorage(directory: string, create: boolean): HistoryStorage | HistoryStorage[] {
  const project = fs.realpathSync.native(directory);
  return create ? storage(project, pendingSuffix) : existingStorages(project, pendingSuffix);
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
        safety: fix.safety,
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
      fs.fsyncSync(fd);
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

function* records(histories: readonly HistoryStorage[], pattern: RegExp): Generator<HistoryRecord> {
  for (const { name, receipt } of storedRecords(histories, pattern)) {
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
    previous.evidence === current.evidence &&
    previous.lineHash === current.lineHash &&
    previous.contextHash === current.contextHash
  );
}

// A report that captured the flagged line's hashes was judged against that code. When the line or its statement has
// changed since, the decision describes code that is gone, so it is kept as evidence without an anchor and cannot hide
// whatever now sits at that line.
function currentAnchor(reviewed: ReviewOutcome, anchor: VerdictAnchor | undefined): VerdictAnchor | undefined {
  if (!anchor) return;
  const lineChanged = reviewed.lineHash !== undefined && reviewed.lineHash !== anchor.lineHash;
  const contextChanged = reviewed.contextHash !== undefined && reviewed.contextHash !== anchor.contextHash;
  if (!lineChanged && !contextChanged) return anchor;
  // A successful edit normally changes the reviewed line. Only suppression decisions need a fresh anchor.
  if (!isRemembered(reviewed)) return;
  console.error(
    terminalSafe(
      `Not remembering ${reviewed.checker}/${reviewed.id}: ${reviewed.file}:${reviewed.line} changed since the report was produced. Rescan and review it again.`,
    ),
  );
}

function saveReviewOutcomes(project: string, outcomes: readonly ReviewOutcome[]): number {
  const histories = readableHistory(project);
  const history = recordingHistory(project)[0] ?? (isAgentSession() ? storage(project, agentOnlySuffix) : undefined);
  if (!history) throw new Error('Initialize local review history with loadwise agent init before saving outcomes.');
  const previous = latestReviews(histories);
  const changed: ReviewOutcome[] = [];
  const readSource = createVerdictSourceReader();
  for (const reviewed of outcomes) {
    const { id, checker, ruleId, file, line, column, status, evidence } = reviewed;
    // The anchor lets a later scan recognize the same unchanged line; see remembered-verdicts.ts.
    const anchor =
      file === undefined
        ? undefined
        : verdictAnchor(history.root, path.resolve(project, file), line, column, readSource);
    const outcome = { id, checker, ruleId, file, line, column, status, evidence, ...currentAnchor(reviewed, anchor) };
    if (!sameOutcome(previous.get(reviewKey(outcome)), outcome)) changed.push(outcome);
  }
  if (changed.length) writeRecord(history.directory, '.review.json', { outcomes: changed });
  return changed.length;
}

interface ForgetSelection {
  rule?: string;
  file?: string;
  /** A finding id, as `agent verdicts list` prints it. */
  id?: string;
}

// rootFile is the selected file relative to the store's root, the form remembered decisions are anchored by.
function forgetsOutcome(
  outcome: ReviewOutcome,
  { rule, id }: Pick<ForgetSelection, 'rule' | 'id'>,
  rootFile: string | undefined,
): boolean {
  if (!isRemembered(outcome)) return false;
  if ((rule !== undefined && outcome.ruleId !== rule) || (id !== undefined && outcome.id !== id)) return false;
  return rootFile === undefined || outcome.rootFile === rootFile;
}

// Removes remembered false-positive and intentional decisions so their findings return on the next scan. Other
// decisions stay as review evidence. Returns how many decisions were removed.
function forgetReviewOutcomes(project: string, selection: ForgetSelection): number {
  // An empty selector is a mistake, never "everything": omit the option to widen the selection.
  if (Object.values(selection).some((value) => value !== undefined && !value.trim()))
    throw new CliUsageError('Selectors for forgetting verdicts cannot be empty.');
  let removed = 0;
  const selected = selection.file === undefined ? undefined : realTarget(path.resolve(project, selection.file));
  for (const { root, directory } of readableHistory(project)) {
    const rootFile = selected === undefined ? undefined : toPosixPath(path.relative(root, selected));
    for (const name of fs.readdirSync(directory).filter((entry) => reviewFile.test(entry))) {
      const receipt = readReceipt(directory, name);
      const kept = (receipt.outcomes ?? []).filter((outcome) => !forgetsOutcome(outcome, selection, rootFile));
      const dropped = (receipt.outcomes ?? []).length - kept.length;
      if (!dropped) continue;
      removed += dropped;
      if (kept.length) publishRecord(path.join(directory, name), { ...receipt, outcomes: kept });
      else fs.rmSync(path.join(directory, name), { force: true });
    }
  }
  return removed;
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
  forgetReviewOutcomes,
  sourceHistoryProject,
  historyCandidates,
  pendingReviewStorage,
};
