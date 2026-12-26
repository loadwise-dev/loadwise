// `perf`, `rel`, `sec` and `a11y --fix`: shows each fix as a diff and applies the ones the user accepts.
import path from 'node:path';
import { isControlledAutoplayReview } from '../rules/accessibility/autoplay-review.js';
import { askChoice, labelledLines } from './fix-terminal.js';
import { holdDoubtfulFixes } from './fix-hidden.js';
import { CliUsageError } from '../system/sentry.js';
import { applyFix, relocatedChanges, relocationNote } from '../../editor/apply-fix.js';
import type { RelocatedChange } from '../../editor/apply-fix.js';
import {
  boundedSnapshotReader,
  compatibleSnapshotKey,
  sourceSnapshotMatches,
  staleSourceSnapshot,
} from './fix-source-snapshot.js';
import { diffLines, findingLabel } from '../reporting/finding-text.js';
import { applyFixSafely, needsFixReview } from './fix-safety.js';
import { projectFileAccess, UnrestoredFixError } from './project-file-access.js';
import { errorMessage } from '../system/error-code.js';
import { findRepositoryRoot } from '../formats/finding-location.js';
import { findProjectRoot } from '../nearest-project-root.js';
import { realTarget } from '../system/real-target.js';
import type { checkerHistory } from './fix-history.js';
import { createWriteTracker, withoutComments, withoutWhyComment } from './fix-presentation.js';
import type { Finding, FindingFix, FixChange, SkippedFile } from '../types.js';
import { checkerHistory as checkerHistoryFixHistory } from './fix-history.js';
import { printTerminalLine, terminalSafe } from '../system/terminal-safe.js';

type WriteTracker = ReturnType<typeof createWriteTracker>;
type FixHistory = ReturnType<typeof checkerHistory>;
type FixableFinding = Finding & { fix: FindingFix; id: string };

const hasFix = (finding: Finding): finding is FixableFinding => finding.fix !== undefined && finding.id !== undefined;

type FixFailure = {
  id: string;
  reason: string;
};

interface FixRunOptions {
  project?: string | null;
  // The scanned project and named paths; fixes may write inside their repositories. Defaults to `project`.
  roots?: readonly string[];
  checker?: string;
  comments?: boolean;
  format?: boolean;
}

interface ChosenFixOptions extends FixRunOptions {
  json?: boolean;
  skippedFiles?: readonly SkippedFile[];
}

interface AllFixOptions extends FixRunOptions {
  all?: boolean;
  withheld?: Finding[];
}

// applyFix's error when every change of a fix is already in the file.
const alreadyAppliedError = 'already applied';

type FileAccess = ReturnType<typeof projectFileAccess>;

// Finding paths are relative to the working directory. A fix can write beside its project, such as
// to a schema at a monorepo's root, so writes are limited to the repository that holds each project.
function fileAccessFor(roots: readonly string[]) {
  const repositories = roots.map((root) => findRepositoryRoot(findProjectRoot(path.resolve(root))));
  const files = projectFileAccess(repositories, process.cwd());
  const writes = new Map<string, { before: string; after: string; proof: string }>();
  function original(file: string, current: string, proof?: string): string {
    if (!proof) return current;
    const write = writes.get(realTarget(path.resolve(file)));
    return write?.proof === proof && write.after === current ? write.before : current;
  }
  return {
    forFinding(finding: Finding, fix: FindingFix): FileAccess | undefined {
      const proof = compatibleSnapshotKey(finding);
      const matches = () =>
        sourceSnapshotMatches(
          fix.sourceSnapshot,
          boundedSnapshotReader((file, maximumBytes) => {
            const text = files.readSnapshotText(file, maximumBytes);
            return text === undefined ? undefined : original(file, text, proof);
          }),
          files.resolveDirectory,
        );
      if (!matches()) return;
      if (!fix.sourceSnapshot) return files;
      return {
        ...files,
        writeFiles(updates) {
          files.writeFiles(updates, () => {
            if (!matches()) throw new Error(staleSourceSnapshot);
          });
          if (proof) {
            for (const { file, before, after } of updates) {
              if (before === undefined) continue;
              const filename = realTarget(path.resolve(file));
              writes.set(filename, { before: original(file, before, proof), after, proof });
            }
          }
        },
      };
    },
  };
}

function printFix(finding: FixableFinding, index: number, total: number): void {
  // Live-database findings name a table instead of a source position.
  const site = finding.file ? `${finding.file}:${finding.line}:${finding.column}` : finding.target;
  printTerminalLine(`\n[${index}/${total}] ${site} ${findingLabel(finding)}`);
  printTerminalLine('  ' + finding.message);
  for (const change of finding.fix.changes) {
    if (change.create) {
      printTerminalLine(`  ${change.file} (new file)`);
      for (const line of change.after.split('\n')) printTerminalLine('    + ' + line);
      continue;
    }
    printTerminalLine(`  ${change.file}:${change.line}`);
    for (const line of diffLines(change.before, change.after)) printTerminalLine(line);
  }
  if (finding.fix.note) for (const line of labelledLines('Note', finding.fix.note)) printTerminalLine(line);
}

// Records each written change for the fix history, and for the write tracker once `commit` confirms
// the write; the tracker later updates the recorded change to the text formatting leaves.
type FixCapture = ReturnType<typeof captureFor>;

function captureFor(tracker: WriteTracker, history: FixHistory) {
  const record = history?.begin();
  const written: FixChange[] = [];
  const capture = (change: FixChange) => {
    written.push(change);
    record?.(change);
  };
  capture.recover = (finding: Finding) => history?.plan(finding, written);
  capture.commit = () => {
    tracker.recordWrites(written.map((change) => ({ ...change, file: path.resolve(change.file), owner: change })));
  };
  return capture;
}

interface FixOutcome {
  error?: string;
  relocated?: RelocatedChange[];
}

// Applies a fix where earlier fixes of this run have moved its lines. A refused path, such as one
// outside the project, fails this fix only.
type TrackedFileAccess = ReturnType<typeof fileAccessFor>;

function applyTracked(
  finding: Finding,
  fix: FindingFix,
  tracker: WriteTracker,
  capture: FixCapture,
  access: TrackedFileAccess,
): FixOutcome {
  try {
    const files = access.forFinding(finding, fix);
    if (!files) return { error: staleSourceSnapshot };
    const changes = fix.changes.map((change) => {
      if (change.create || change.line !== 1 || !change.before.startsWith('\uFEFF')) return change;
      // Site hunks include the file's BOM, which the checker accessor handles separately.
      return { ...change, before: change.before.slice(1), after: change.after.replace(/^\uFEFF/, '') };
    });
    const rebased = tracker.rebase({ ...fix, changes }, (file: string) => path.resolve(file));
    const appliedChanges: FixChange[] = [];
    const result = applyFixSafely(applyFix, rebased, files, {
      capture: (change) => {
        appliedChanges.push(change);
        capture(change);
      },
    });
    return { ...result, relocated: relocatedChanges(rebased.changes, appliedChanges, fix.changes) };
  } catch (error) {
    if (error instanceof UnrestoredFixError) capture.recover(finding);
    return { error: errorMessage(error) };
  }
}

// In the text report, an edit that landed away from the reported line is shown; the JSON result has no
// relocation field.
function printRelocations(relocated: readonly RelocatedChange[] | undefined): void {
  for (const change of relocated ?? []) printTerminalLine(relocationNote(change));
}

// Two findings can propose the same rewrite with the explanation above different lines.
// Compare the entire original edit list, including locations, before rebasing any lines.
function rewriteKey(ruleId: string, fix: FindingFix): string {
  if (fix.sourceSnapshot || fix.comment) return JSON.stringify([fix.sourceSnapshot, fix.changes]);
  const changes = withoutWhyComment(fix, ruleId).changes;
  return JSON.stringify(changes.length ? changes : fix.changes);
}

function chosenFixFailure(
  finding: Finding | undefined,
  appliedChanges: Set<string>,
  tracker: WriteTracker,
  capture: FixCapture,
  files: TrackedFileAccess,
): FixOutcome {
  if (!finding) return { error: 'unknown id' };
  if (!finding.fix) return { error: 'no automatic fix; this finding needs a manual change' };
  const changes = rewriteKey(finding.ruleId, finding.fix);
  if (appliedChanges.has(changes)) return { error: alreadyAppliedError };
  const outcome = applyTracked(finding, finding.fix, tracker, capture, files);
  if (!outcome.error) {
    appliedChanges.add(changes);
    capture.commit();
  }
  return outcome;
}

type ChosenStatus = 'applied' | 'alreadyApplied' | 'failed';

// Only a change made earlier in this run counts as done; one already in the file before the run
// is stale.
function chosenStatus(reason: string | undefined, appliedBefore: number): ChosenStatus {
  if (reason === alreadyAppliedError && appliedBefore) return 'alreadyApplied';
  return reason ? 'failed' : 'applied';
}

function printChosenResult(status: ChosenStatus, id: string, reason: string | undefined): void {
  if (status === 'alreadyApplied') console.log('  Already applied by an earlier fix in this run.');
  else if (status === 'failed') printTerminalLine(`  ${id}: not applied, ${reason}.`);
  else console.log('  Applied.');
}

interface ChosenRunResults {
  applied: readonly string[];
  alreadyApplied: readonly { id: string; status: string }[];
  failed: readonly FixFailure[];
  skippedFiles?: readonly SkippedFile[];
}

function printChosenRunResults(
  { applied, alreadyApplied, failed, skippedFiles }: ChosenRunResults,
  total: number,
  json: boolean,
): void {
  if (json) {
    console.log(
      JSON.stringify({ applied, alreadyApplied, failed, ...(skippedFiles?.length && { skippedFiles }) }, null, 2),
    );
    return;
  }
  const shared = alreadyApplied.length ? `, ${alreadyApplied.length} already applied by another` : '';
  console.log(`\nApplied ${applied.length} of ${total} chosen fix(es)${shared}.`);
  if (applied.length) console.log('Review the changes and run your tests; rerun the check to confirm.');
}

// `--fix --only`: applies exactly the named fixes without asking and reports each id that could not
// be applied. The findings named already carry their fixes.
function applyChosenFixes(
  findings: Finding[],
  ids: readonly string[],
  {
    json = false,
    skippedFiles,
    checker = 'perf',
    project = process.cwd(),
    roots = [project ?? '.'],
    comments,
    format,
  }: ChosenFixOptions = {},
): number {
  const history = checkerHistoryFixHistory(project, process.cwd(), checker);
  const findingsById = new Map(findings.map((finding): [string | undefined, Finding] => [finding.id, finding]));
  const chosen = ids.map((id) => findingsById.get(id)).filter((finding): finding is Finding => finding !== undefined);
  withoutComments(chosen, comments);
  const tracker = createWriteTracker();
  const applied: string[] = [];
  const alreadyApplied: { id: string; status: string }[] = [];
  const failed: FixFailure[] = [];
  const appliedChanges = new Set<string>();
  const files = fileAccessFor(roots);
  for (const [index, id] of ids.entries()) {
    const finding = findingsById.get(id);
    const { error: reason, relocated } = chosenFixFailure(
      finding,
      appliedChanges,
      tracker,
      captureFor(tracker, history),
      files,
    );
    if (!json && finding && hasFix(finding)) printFix(finding, index + 1, ids.length);
    if (!json && !reason) printRelocations(relocated);
    const status = chosenStatus(reason, applied.length);
    if (status === 'alreadyApplied') alreadyApplied.push({ id, status: alreadyAppliedError });
    else if (reason) failed.push({ id, reason });
    else {
      applied.push(id);
      if (finding) history?.accept(finding);
    }
    if (!json) printChosenResult(status, id, reason);
  }
  if (format !== false && applied.length) tracker.format(project ?? process.cwd());
  history?.finish(alreadyApplied, failed);
  printChosenRunResults({ applied, alreadyApplied, failed, skippedFiles }, ids.length, json);
  return failed.length ? 2 : 0;
}

interface AutomaticSummary {
  readonly applied: number;
  readonly alreadyApplied: number;
  readonly failed: number;
  readonly fixable: number;
  readonly findings: readonly Finding[];
  readonly all: boolean;
  readonly deferredReview: number;
}

function printAutomaticSummary({
  applied,
  alreadyApplied,
  failed,
  fixable,
  findings,
  all,
  deferredReview,
}: AutomaticSummary): void {
  const review = all ? deferredReview + findings.filter((finding: Finding) => needsFixReview(finding.fix)).length : 0;
  const manual = findings.length - fixable - review;
  console.log(
    `\nApplied ${applied} of ${fixable} automatic fix(es)` +
      (alreadyApplied ? `, ${alreadyApplied} already applied by another` : '') +
      (failed ? `, ${failed} could not be applied` : '') +
      (review ? `; ${review} fix(es) require individual review` : '') +
      (manual ? `; ${manual} finding(s) need a manual change.` : '.'),
  );
}

async function applyInteractiveFixLoop(
  fixable: readonly FixableFinding[],
  all: boolean,
  tracker: WriteTracker,
  history: FixHistory,
  files: ReturnType<typeof fileAccessFor>,
): Promise<{ applied: Finding[]; alreadyApplied: string[]; failed: FixFailure[] }> {
  let applyRest = all;
  const applied: Finding[] = [];
  const alreadyApplied: string[] = [];
  const appliedChanges = new Set<string>();
  const failed: FixFailure[] = [];
  for (const [index, finding] of fixable.entries()) {
    printFix(finding, index + 1, fixable.length);
    const needsReview = needsFixReview(finding.fix);
    if (!applyRest || needsReview) {
      const choice = await askChoice(needsReview);
      if (choice === undefined || choice === 'q') break;
      if (choice === 'n') continue;
      if (choice === 'a') applyRest = true;
    }
    const changes = rewriteKey(finding.ruleId, finding.fix);
    if (appliedChanges.has(changes)) {
      alreadyApplied.push(finding.id);
      console.log('  Already applied by an earlier fix in this run.');
      continue;
    }
    const capture = captureFor(tracker, history);
    const result = applyTracked(finding, finding.fix, tracker, capture, files);
    if (result.error) {
      failed.push({ id: finding.id, reason: result.error });
      printTerminalLine('  Skipped: ' + result.error + '.');
    } else {
      appliedChanges.add(changes);
      applied.push(finding);
      printRelocations(result.relocated);
      capture.commit();
      history?.accept(finding);
      console.log('  Applied.');
    }
  }
  return { applied, alreadyApplied, failed };
}

async function applyFixes(
  reported: Finding[],
  {
    all = false,
    project = process.cwd(),
    roots = [project ?? '.'],
    checker = 'perf',
    withheld = [],
    comments,
    format,
  }: AllFixOptions = {},
): Promise<number> {
  // An unattended run leaves a doubtful finding's edit to `--only` or an individual approval.
  const findings = all ? holdDoubtfulFixes(reported, process.cwd()).findings : reported;
  // The scan already identified these contextual findings. An unattended run never applies their edits.
  const deferredReview = new Set(
    all && checker === 'a11y' ? findings.filter((finding) => !finding.fix && isControlledAutoplayReview(finding)) : [],
  );
  withoutComments(findings, comments);
  const tracker = createWriteTracker();
  const fixable = findings.filter(
    (finding): finding is FixableFinding => hasFix(finding) && (!all || !needsFixReview(finding.fix)),
  );
  // With nothing to apply there is no question to ask, so a clean project passes without a terminal.
  if (!all && fixable.length && !process.stdin.isTTY)
    throw new CliUsageError('--fix asks before each change; use --fix --yes without a terminal.');
  const history = checkerHistoryFixHistory(project, process.cwd(), checker);
  const files = fileAccessFor(roots);
  const { applied, alreadyApplied, failed } = await applyInteractiveFixLoop(fixable, all, tracker, history, files);
  if (format !== false && applied.length) tracker.format(project ?? process.cwd());
  history?.finish(alreadyApplied, failed, findings.concat(withheld), deferredReview);
  printAutomaticSummary({
    applied: applied.length,
    alreadyApplied: alreadyApplied.length,
    failed: failed.length,
    fixable: fixable.length,
    findings,
    all,
    deferredReview: deferredReview.size,
  });
  if (applied.length) console.log('Review the changes and run your tests; rerun the check to confirm.');
  if (failed.length) console.log('Rescan the project to review the remaining fixes.');
  return failed.length ? 2 : 0;
}

// `sec --fix --yes` never changes a validation whitelist: the request bodies it then rejects are a product decision.
function splitValidationReview(findings: Finding[], all = false): { applicable: Finding[]; withheld: Finding[] } {
  const validationReview = ({ ruleId }: Finding) => ruleId === 'nest-validation-without-whitelist';
  const withheld = all ? findings.filter(validationReview) : [];
  if (!withheld.length) return { applicable: findings, withheld };
  console.log(`${withheld.length} validation whitelist finding(s) require individual review.`);
  return { applicable: findings.filter((finding) => !validationReview(finding)), withheld };
}

// Ids named for `perf --fix --only` from a report made before reliability had its own checker.
function noteMovedReliabilityIds(ids: readonly string[]): void {
  if (!ids.length) return;
  console.error(
    `Note: ${ids.join(', ')} now belong to the reliability checker; fixing them anyway. Use \`loadwise rel --fix --only\` from now on.`,
  );
}

// Named ids still apply when other input was not checked, so only an unnamed security fix is refused.
function refuseIncompleteSecurityFix(incomplete: string): number {
  console.error(terminalSafe(`Cannot apply security fixes because ${incomplete}. No fixes applied.`));
  return 2;
}

export { applyFixes, applyChosenFixes, splitValidationReview, noteMovedReliabilityIds, refuseIncompleteSecurityFix };
