// `maint --fix`: shows each fix as a diff and applies the ones the user accepts.
import path from 'node:path';
import { askChoice, diffLines, labelledLines } from './fix-terminal.js';
import { holdDoubtfulFixes } from './fix-hidden.js';
import { applyFix } from './apply-line-fix.js';
import { relocatedChanges, relocationNote } from '../../editor/apply-fix.js';
import type { RelocatedChange } from '../../editor/apply-fix.js';
import { combineApprovedBindings } from './fix-interactive.js';
import type { WrittenByFile } from './apply-line-fix.js';
import { applyFixSafely, needsFixReview } from './fix-safety.js';
import { projectFileAccess, UnrestoredFixError } from './project-file-access.js';
import { createWriteTracker, withoutComments } from './fix-presentation.js';
import type { Finding, FindingFix, FixChange } from '../types.js';
import type { ChangeCapture, FixRunOptions } from '../types/fix-files.js';
import { applyBulkFixes } from '../fix.js';
import { fixScopeGuard, type FixScopeGuard } from './fix-scope.js';
import { checkerHistory } from './fix-history.js';
import type * as FixHistory from './fix-history.js';
import { printTerminalLine } from '../system/terminal-safe.js';
import { errorMessage } from '../system/error-code.js';
import { CliUsageError } from '../system/sentry.js';

type WriteTracker = ReturnType<typeof createWriteTracker>;
type CheckerHistory = NonNullable<ReturnType<typeof FixHistory.checkerHistory>>;

// A finding that carries its fix.
type FixableFinding = Finding & { fix: FindingFix };

function printFix(finding: Finding, fix: FindingFix, index: number, total: number): void {
  printTerminalLine(`\n[${index}/${total}] ${finding.file}:${finding.line}:${finding.column} [${finding.ruleId}]`);
  printTerminalLine('  ' + finding.message);
  for (const change of fix.changes) {
    printTerminalLine(`  ${change.file}:${change.line}`);
    for (const line of diffLines(change.before, change.after)) printTerminalLine(line);
  }
  if (fix.note) for (const line of labelledLines('Note', fix.note)) printTerminalLine(line);
}

const alreadyAppliedSuffix = 'already applied';

// Records each written change for the fix history, and for the write tracker once `commit` confirms
// the write.
function captureFor(tracker: WriteTracker, root: string, history: CheckerHistory | undefined): ChangeCapture {
  const record = history?.begin();
  const written: FixChange[] = [];
  const capture: ChangeCapture = (change: FixChange) => {
    written.push(change);
    record?.(change);
  };
  capture.recover = (finding) => history?.plan(finding, written.length ? written : undefined);
  capture.commit = () => {
    tracker.recordWrites(
      written.map((change) => ({ ...change, file: path.resolve(root, change.file), owner: change })),
    );
  };
  return capture;
}

// What applying one fix needs besides the fix itself.
interface ApplyContext {
  readonly root: string;
  readonly files: ReturnType<typeof projectFileAccess>;
  readonly tracker: WriteTracker;
  readonly capture: ChangeCapture;
  // Changes this run already wrote, so a fix sharing one rewrite reports "already applied".
  readonly written: WrittenByFile;
}

interface FixOutcome {
  error?: string;
  // Edits that landed away from the reported line.
  relocated?: RelocatedChange[];
}

function printRelocations(relocated: readonly RelocatedChange[] | undefined): void {
  for (const change of relocated ?? []) printTerminalLine(relocationNote(change));
}

// Applies the finding's fix where earlier fixes of this run have moved its lines.
function applyFinding(finding: Finding, findingFix: FindingFix, context: ApplyContext): FixOutcome {
  const { root, files, tracker, capture, written } = context;
  const fix = tracker.rebase(findingFix, (file) => path.resolve(root, file));
  try {
    if (!fix.changes.some((change: FixChange) => change.create)) {
      const appliedChanges: FixChange[] = [];
      const result = applyFixSafely(
        applyFix,
        fix,
        files,
        (change: FixChange) => {
          appliedChanges.push(change);
          capture(change);
        },
        written,
      );
      return { ...result, relocated: relocatedChanges(fix.changes, appliedChanges, findingFix.changes) };
    }
    // An extraction must publish the new module and rewrite its consumers together.
    for (const change of fix.changes) files.assertCanFix(change.file);
    const { refused } = applyBulkFixes([{ ...finding, fix }], root, {
      includeReview: true,
      selectedById: true,
    });
    if (refused.length) return { error: refused[0].reason };
    fix.changes.forEach(capture);
    return {};
  } catch (error) {
    if (error instanceof UnrestoredFixError) capture.recover({ ...finding, fix });
    return { error: error instanceof Error ? error.message : String(error) };
  }
}

// Why a chosen id could not be applied, or undefined once its fix went in.
function chosenFixOutcome(finding: Finding | undefined, context: ApplyContext): FixOutcome {
  if (!finding) return { error: 'unknown id' };
  if (!finding.fix) return { error: 'no automatic fix; this finding needs a manual change' };
  return applyFinding(finding, finding.fix, context);
}

function printChosenOutcome(id: string, error: string | undefined): void {
  if (!error) console.log('  Applied.');
  else if (error.endsWith(alreadyAppliedSuffix)) console.log(`  ${id}: already applied by an earlier fix.`);
  else printTerminalLine(`  ${id}: not applied, ${error}.`);
}

interface ScopedFixOptions {
  root: string;
  guard: FixScopeGuard;
  reviewReservations: readonly Finding[];
  format?: boolean;
  history?: CheckerHistory;
  requireAll?: boolean;
}

interface ChosenResults {
  applied: string[];
  alreadyApplied: string[];
  failed: { id: string; reason: string }[];
}

function failedBatch(approved: Finding[], reason: string) {
  return { applied: [], failed: approved.map(({ id }) => ({ id: id ?? '', reason })) };
}

// Validate the complete write set once, before the first edit can make another staged hunk
// look partially staged. Use the unified writer's final check on the formatted file bytes.
function applyScoped(
  approved: Finding[],
  { root, guard, reviewReservations, format, history, requireAll = false }: ScopedFixOptions,
) {
  let batch: ReturnType<typeof applyBulkFixes>;
  try {
    batch = applyBulkFixes(approved, root, {
      guard,
      reviewReservations,
      requireAll,
      format: format !== false,
      includeReview: true,
      selectedById: true,
    });
  } catch (error) {
    if (error instanceof UnrestoredFixError) {
      for (const finding of approved) history?.plan(finding);
    }
    return failedBatch(approved, errorMessage(error));
  }
  const { applied, refused } = batch;
  for (const finding of applied) {
    const capture = history?.begin();
    if (capture) finding.fix.changes.forEach(capture);
    history?.accept(finding);
  }
  return {
    applied: applied.map(({ id }) => id ?? ''),
    failed: refused.map(({ finding, reason }) => ({ id: finding.id ?? '', reason })),
  };
}

// A missing or manual ID prevents the entire scoped selection from being written.
function applyScopedSelection(approved: Finding[], options: ScopedFixOptions, results: ChosenResults, json: boolean) {
  const batch = results.failed.length
    ? failedBatch(approved, 'Another selected id is unavailable. Rescan before applying.')
    : applyScoped(approved, { ...options, requireAll: true });
  results.applied.push(...batch.applied);
  results.failed.push(...batch.failed);
  if (!json) for (const failure of batch.failed) printChosenOutcome(failure.id, failure.reason);
}

function printChosenResults(results: ChosenResults, total: number, json: boolean): void {
  if (json) console.log(JSON.stringify(results, null, 2));
  else {
    console.log(`\nApplied ${results.applied.length} of ${total} chosen fix(es).`);
    if (results.applied.length) console.log('Review the changes and run your tests; rerun the check to confirm.');
  }
}

// `--fix --only`: applies exactly the named fixes without asking. An id whose change an earlier id
// in the same run already made counts as done; any other id that cannot be applied is a failure.
function applyChosenFixes(
  findings: Finding[],
  ids: readonly string[],
  root: string,
  { json = false, comments, format, scope }: FixRunOptions = {},
): number {
  const history = checkerHistory(root, root, 'maint');
  const findingsById = new Map<string, Finding>();
  for (const finding of findings) if (finding.id !== undefined) findingsById.set(finding.id, finding);
  const files = projectFileAccess([root]);
  withoutComments(findings, comments);
  const tracker = createWriteTracker();
  const written: WrittenByFile = new Map();
  const results: ChosenResults = { applied: [], alreadyApplied: [], failed: [] };
  const { applied, alreadyApplied, failed } = results;
  const guard = scope && fixScopeGuard(scope);
  const approved = new Set<Finding>();
  for (const [index, id] of ids.entries()) {
    const finding = findingsById.get(id);
    if (finding?.fix && !json) printFix(finding, finding.fix, index + 1, ids.length);
    if (guard && finding?.fix) {
      approved.add(finding);
      continue;
    }
    const capture = captureFor(tracker, root, history);
    const { error, relocated } = chosenFixOutcome(finding, { root, files, tracker, capture, written });
    if (!json && !error) printRelocations(relocated);
    if (finding && !error) {
      applied.push(id);
      capture.commit();
      history?.accept(finding);
    } else if (error?.endsWith(alreadyAppliedSuffix)) alreadyApplied.push(id);
    else failed.push({ id, reason: error ?? '' });
    if (!json) printChosenOutcome(id, error);
  }
  if (guard)
    applyScopedSelection([...approved], { root, guard, reviewReservations: findings, format, history }, results, json);
  else if (format !== false && applied.length) tracker.format(root);
  history?.finish(alreadyApplied, failed);
  printChosenResults(results, ids.length, json);
  return failed.length ? 2 : 0;
}

type Confirmation = 'cancel' | 'quit' | 'skip' | 'apply' | 'all';

async function confirmFix(needsReview: boolean): Promise<Confirmation> {
  const choice = await askChoice(needsReview);
  if (choice === undefined) return 'cancel';
  if (choice === 'q') return 'quit';
  if (choice === 'n') return 'skip';
  if (choice === 'a') return 'all';
  return 'apply';
}

// What an interactive run did with its fixes.
interface FixTally {
  applied: number;
  readonly alreadyApplied: string[];
  readonly failed: { id: string; reason: string }[];
}

// Reports one fix's result and counts it; an applied fix is committed to the write tracker and
// history.
function recordOutcome(
  finding: FixableFinding,
  result: FixOutcome,
  tally: FixTally,
  settle: { capture: ChangeCapture; history: CheckerHistory | undefined },
): void {
  if (result.error?.endsWith(alreadyAppliedSuffix)) {
    tally.alreadyApplied.push(finding.id ?? '');
    console.log('  Already applied by an earlier fix.');
  } else if (result.error) {
    tally.failed.push({ id: finding.id ?? '', reason: result.error });
    printTerminalLine('  Skipped: ' + result.error + '.');
  } else {
    tally.applied++;
    printRelocations(result.relocated);
    settle.capture.commit();
    settle.history?.accept(finding);
    console.log('  Applied.');
  }
}

// How many findings fall outside the automatic fixes.
interface UnfixedCounts {
  readonly automatic: number;
  readonly review: number;
  readonly manual: number;
}

function unfixedCounts(findings: Finding[], automatic: number, all: boolean): UnfixedCounts {
  const review = all ? findings.filter((finding) => needsFixReview(finding.fix)).length : 0;
  return { automatic, review, manual: findings.length - automatic - review };
}

function printSummary(tally: FixTally, counts: UnfixedCounts): void {
  const { applied, alreadyApplied, failed } = tally;
  const { automatic, review, manual } = counts;
  console.log(
    `
Applied ${applied} of ${automatic} automatic fix(es)` +
      (alreadyApplied.length ? `, ${alreadyApplied.length} already applied` : '') +
      (failed.length ? `, ${failed.length} could not be applied` : '') +
      (review ? `; ${review} fix(es) require individual review` : '') +
      (manual ? `; ${manual} finding(s) need a manual change.` : '.'),
  );
  if (applied) console.log('Review the changes and run your tests; rerun the check to confirm.');
  if (failed.length) console.log('Run the same scan again to generate fixes against the current files.');
}

// An export removal that had to be selected by itself waits to be combined with the others of its list.
function isExplicitExportRemoval({ ruleId, fix }: FixableFinding): boolean {
  return ruleId === 'unused-export' && Boolean(fix.requiresExplicitSelection);
}

/**
 * Shows each fix in order, asks about the ones `applyAll` does not cover and hands every approved one to `approve`.
 * Returns true when the user cancelled, which drops the approvals still waiting to be applied.
 */
async function reviewFixes(
  fixable: FixableFinding[],
  applyAll: boolean,
  approve: (finding: FixableFinding) => void,
): Promise<boolean> {
  let applyRest = applyAll;
  for (const [index, finding] of fixable.entries()) {
    printFix(finding, finding.fix, index + 1, fixable.length);
    const needsReview = needsFixReview(finding.fix);
    if (!applyRest || needsReview) {
      const decision = await confirmFix(needsReview);
      if (decision === 'cancel') return true;
      if (decision === 'quit') break;
      if (decision === 'skip') continue;
      if (decision === 'all') applyRest = true;
    }
    approve(finding);
  }
  return false;
}

// Findings must already carry their site fixes. Several fixes can touch one function; a later fix
// whose lines an earlier one changed is skipped as stale and reappears, rebuilt, on the next run.
async function applyFixes(
  reported: Finding[],
  root: string,
  { all = false, comments, format, scope }: FixRunOptions & { all?: boolean } = {},
): Promise<number> {
  // An unattended run leaves a doubtful finding's edit to `--only` or an individual approval.
  const findings = all ? holdDoubtfulFixes(reported, root).findings : reported;
  const history = checkerHistory(root, root, 'maint');
  const fixable = findings.filter(
    (finding): finding is FixableFinding => Boolean(finding.fix) && (!all || !needsFixReview(finding.fix)),
  );
  // With nothing to apply there is no question to ask, so a clean project passes without a terminal.
  if (!all && fixable.length && !process.stdin.isTTY)
    throw new CliUsageError('--fix asks before each change; use --fix --yes without a terminal.');
  const files = projectFileAccess([root]);
  withoutComments(findings, comments);
  const tracker = createWriteTracker();
  const written: WrittenByFile = new Map();
  const tally: FixTally = { applied: 0, alreadyApplied: [], failed: [] };
  const guard = scope && fixScopeGuard(scope);
  const approved: FixableFinding[] = [];
  function applyApproved(finding: FixableFinding) {
    const capture = captureFor(tracker, root, history);
    const result = applyFinding(finding, finding.fix, { root, files, tracker, capture, written });
    recordOutcome(finding, result, tally, { capture, history });
  }
  const cancelled = await reviewFixes(fixable, all, (finding) => {
    if (guard || isExplicitExportRemoval(finding) || (!all && finding.ruleId === 'unused-import'))
      approved.push(finding);
    else applyApproved(finding);
  });
  if (cancelled) approved.length = 0;
  combineApprovedBindings(approved);
  if (guard) {
    const batch = applyScoped(approved, { root, guard, reviewReservations: findings, format, history });
    tally.applied = batch.applied.length;
    tally.failed.push(...batch.failed);
    for (const failure of tally.failed) printChosenOutcome(failure.id, failure.reason);
  } else {
    for (const finding of approved) applyApproved(finding);
    if (format !== false && tally.applied) tracker.format(root);
  }
  history?.finish(tally.alreadyApplied, tally.failed, findings);
  printSummary(tally, unfixedCounts(findings, fixable.length, all));
  return tally.failed.length ? 2 : 0;
}

export { applyFixes, applyChosenFixes };
