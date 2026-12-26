import path from 'node:path';
import { fileKey } from '../system/file-key.js';
import { realTarget } from '../system/real-target.js';
import { explainPassLimit } from './fix-safety.js';
import { errorCode, errorMessage } from '../system/error-code.js';
import { CliUsageError } from '../system/sentry.js';
import { terminalSafe } from '../system/terminal-safe.js';
import { isPureImportChange, parseImportChanges } from './fix-imports.js';
import { leftoverTemporaryFiles, leftoverTemporaryNote, typeCheckSkippedNote } from './fix-run-notes.js';
import { checkStagedTypes, startTypeCheckRun } from './fix-typecheck.js';
import { halves, splitByTypeErrors } from './fix-type-split.js';
import { changeKey, matchingChange, showFormattedChanges, stageFixes, withoutByteOrderMark } from './fix-staging.js';
import type { StagedHistory } from './fix-typecheck.js';
import { projectFileAccess, writeFixUpdates } from './project-file-access.js';
import {
  boundedSnapshotReader,
  compatibleSnapshotKey,
  sourceSnapshotMatches,
  staleSourceSnapshot,
} from './fix-source-snapshot.js';
import { isProjectConfigurationFile, isProjectMembershipFile } from './fix-project-membership.js';
import type { Finding, FixChange, FixSourceSnapshot } from '../types.js';
import type { FileUpdate, FixableFinding, RefusedFinding, UpdateHunk } from '../types/fix-run.js';

const MAX_FIX_PASSES = 4;

interface AppliedFileEdits {
  before: string[];
  after: string[];
  hunks: UpdateHunk[];
}

interface Split {
  kept: FixableFinding[];
  refused: RefusedFinding[];
}

interface ChangeRange {
  file: string;
  first: number;
  last: number;
  key: string;
  change: FixChange;
}

interface ClaimedRange extends ChangeRange {
  finding: FixableFinding;
}

interface WrittenFixes {
  applied: FixableFinding[];
  refused: RefusedFinding[];
  changedFiles: number;
  updates: FileUpdate[];
}

function hasFix(finding: Finding): finding is FixableFinding {
  return Boolean(finding.fix);
}

export function hunkRange(change: FixChange): [number, number] {
  return change.create ? [1, Infinity] : [change.line, change.line + change.before.split('\n').length - 1];
}

function targetKey(directory: string, file: string): string {
  return fileKey(realTarget(path.resolve(directory, file)));
}

function splitCreateConflicts(findings: readonly FixableFinding[], directory: string): Split {
  const owners = new Map<string, { finding: FixableFinding; key: string }>();
  for (const finding of findings) {
    for (const change of finding.fix.changes) {
      if (!change.create) continue;
      const file = targetKey(directory, change.file);
      if (!owners.has(file)) owners.set(file, { finding, key: changeKey(file, change) });
    }
  }
  const kept: FixableFinding[] = [];
  const refused: RefusedFinding[] = [];
  for (const finding of findings) {
    const conflict = finding.fix.changes
      .map((change) => ({ change, file: targetKey(directory, change.file) }))
      .find(({ change, file }) => {
        const owner = owners.get(file);
        return owner && owner.finding !== finding && changeKey(file, change) !== owner.key;
      });
    const owner = conflict ? owners.get(conflict.file) : undefined;
    if (!conflict || !owner) kept.push(finding);
    else {
      refused.push({
        finding,
        reason: `#${owner.finding.id} creates ${conflict.change.file} in this run; run the fix again after it`,
      });
    }
  }
  return { kept, refused };
}

function changeRanges(finding: FixableFinding, directory: string): ChangeRange[] {
  return finding.fix.changes
    .filter((change: FixChange) => !change.create)
    .map(matchingChange)
    .map((change: FixChange): ChangeRange => {
      const file = targetKey(directory, change.file);
      const [first, last] = hunkRange(change);
      return { file, first, last, key: changeKey(file, change), change };
    });
}

function rangesConflict(first: ChangeRange, second: ChangeRange): boolean {
  return (
    first.key !== second.key &&
    first.first <= second.last &&
    second.first <= first.last &&
    !(isPureImportChange(first.change) && isPureImportChange(second.change))
  );
}

function carriesEarlierEdit(outer: ChangeRange, inner: ChangeRange): boolean {
  if (outer.first > inner.first || outer.last < inner.last) return false;
  const before = outer.change.before.split(/\r?\n/);
  const after = outer.change.after.split(/\r?\n/);
  if (after.length <= before.length) return false;
  const hunk = { key: outer.key, row: 0, removed: before.length, added: after.length };
  const relativeInner = { ...inner.change, line: inner.first - outer.first + 1 };
  return relocateChange(relativeInner, { before, after, hunks: [hunk] }) !== undefined;
}

function wrapperPriority(ranges: readonly ChangeRange[], earlier: ReadonlyMap<string, ChangeRange[]>): number {
  if (!ranges.some((range) => range.change.after.split('\n').length > range.last - range.first + 1)) return 0;
  let widest = 0;
  for (const range of ranges) {
    for (const previous of earlier.get(range.file) ?? []) {
      if (!rangesConflict(range, previous)) continue;
      if (!carriesEarlierEdit(range, previous)) return 0;
      widest = Math.max(widest, range.last - range.first + 1);
    }
  }
  return widest;
}

// Keep scan order for conflicts unless a wrapper can carry every earlier edit it overlaps. The
// wrapper then runs first so its preserved hunks can be relocated for the next pass.
function splitOverlapConflicts(findings: readonly FixableFinding[], directory: string): Split {
  // Every pair of overlapping changes is asked whether both only add imports: parse them all in one engine request.
  parseImportChanges(findings.flatMap((finding) => finding.fix.changes.map(matchingChange)));
  const claimed = new Map<string, ClaimedRange[]>();
  const earlier = new Map<string, ChangeRange[]>();
  const refusedFindings = new Set<FixableFinding>();
  const refused: RefusedFinding[] = [];
  const claimOrder = findings
    .map((finding) => {
      const ranges = changeRanges(finding, directory);
      const priority = wrapperPriority(ranges, earlier);
      for (const range of ranges) {
        const seen = earlier.get(range.file) ?? [];
        if (!earlier.has(range.file)) earlier.set(range.file, seen);
        seen.push(range);
      }
      return { finding, ranges, priority };
    })
    .sort((left, right) => right.priority - left.priority);
  for (const { finding, ranges } of claimOrder) {
    const overlap = (range: ChangeRange): ClaimedRange | undefined =>
      claimed.get(range.file)?.find((owner) => rangesConflict(owner, range));
    const conflict = ranges.map((range) => ({ range, owner: overlap(range) })).find((entry) => entry.owner);
    if (conflict?.owner) {
      refusedFindings.add(finding);
      refused.push({
        finding,
        reason: `#${conflict.owner.finding.id} changes ${conflict.range.change.file}:${conflict.range.first} in this run; run the fix again after it`,
      });
      continue;
    }
    for (const range of ranges) {
      const owned = claimed.get(range.file) ?? [];
      claimed.set(range.file, owned);
      owned.push({ ...range, finding });
    }
  }
  return { kept: findings.filter((finding) => !refusedFindings.has(finding)), refused };
}

// The whitespace an earlier pass added in front of every non-blank line of `before` at `row`, such as a
// wrapping `try`, or undefined when the lines differ.
function addedIndent(lines: readonly string[], row: number, before: readonly string[]): string | undefined {
  if (row < 0 || row + before.length > lines.length) return undefined;
  const [first] = before;
  const line = lines[row];
  if (!line.endsWith(first)) return undefined;
  const indent = line.slice(0, line.length - first.length);
  if (!/^[ \t]*$/.test(indent) || (indent && !first.trim())) return undefined;
  const matches = before.every((expected, offset) =>
    expected || !indent ? lines[row + offset] === indent + expected : lines[row + offset].trim() === '',
  );
  return matches ? indent : undefined;
}

function editsOf(update: FileUpdate, hunks: readonly UpdateHunk[]): AppliedFileEdits | undefined {
  if (update.before === undefined) return undefined;
  const before = withoutByteOrderMark(update.before).split(/\r?\n/);
  const after = withoutByteOrderMark(update.after).split(/\r?\n/);
  const ordered = hunks.toSorted((left, right) => left.row - right.row);
  let next = 0;
  let shift = 0;
  // Formatting can extend beyond a captured hunk. Only use the row shifts if the intervening text still lines up.
  function gapMatches(end: number): boolean {
    for (let row = next; row < end; row++) {
      if (before[row] !== after[row + shift]) return false;
    }
    return true;
  }
  for (const hunk of ordered) {
    if (!gapMatches(hunk.row)) return undefined;
    next = hunk.row + hunk.removed;
    shift += hunk.added - hunk.removed;
  }
  if (before.length + shift !== after.length || !gapMatches(before.length)) return undefined;
  return { before, after, hunks: ordered };
}

function relocateChange(change: FixChange, edits: AppliedFileEdits): FixChange | undefined {
  const originalRow = change.line - 1;
  const before = change.before.split(/\r?\n/);
  const end = originalRow + before.length;
  if (addedIndent(edits.before, originalRow, before) !== '') return undefined;

  let shift = 0;
  for (const hunk of edits.hunks) {
    if (hunk.row >= end) break;
    const hunkEnd = hunk.row + hunk.removed;
    if (hunkEnd <= originalRow) {
      shift += hunk.added - hunk.removed;
      continue;
    }
    if (originalRow < hunk.row || end > hunkEnd) return undefined;
    return relocateInsideHunk(change, edits, before, hunk, shift);
  }
  return shift ? { ...change, line: change.line + shift } : change;
}

function relocateInsideHunk(
  change: FixChange,
  edits: AppliedFileEdits,
  before: readonly string[],
  hunk: UpdateHunk,
  shift: number,
): FixChange | undefined {
  for (let row = hunk.row; row + before.length <= hunk.row + hunk.removed; row++) {
    if (row !== change.line - 1 && addedIndent(edits.before, row, before) !== undefined) return undefined;
  }
  const first = hunk.row + shift;
  let match: { row: number; indent: string } | undefined;
  for (let row = first; row + before.length <= first + hunk.added; row++) {
    const indent = addedIndent(edits.after, row, before);
    if (indent === undefined) continue;
    if (match) return undefined;
    match = { row, indent };
  }
  if (!match) return undefined;
  const { row, indent } = match;
  if (!indent) return row + 1 === change.line ? change : { ...change, line: row + 1 };
  // Indenting a template literal would change its value.
  if (change.before.includes('`') || change.after.includes('`')) return undefined;
  const withIndent = (text: string): string =>
    text
      .split(/\r?\n/)
      .map((line) => (line ? indent + line : line))
      .join('\n');
  return {
    ...change,
    line: row + 1,
    before: edits.after.slice(row, row + before.length).join('\n'),
    after: withIndent(change.after),
  };
}

function relocateFindingChanges(
  finding: FixableFinding,
  directory: string,
  priorEdits: ReadonlyMap<string, AppliedFileEdits | undefined>,
): FixableFinding | undefined {
  const relocatedChanges: FixChange[] = [];
  for (const change of finding.fix.changes) {
    const file = targetKey(directory, change.file);
    if (!priorEdits.has(file)) {
      relocatedChanges.push(change);
      continue;
    }
    const edits = priorEdits.get(file);
    if (change.create || !edits) return undefined;
    const moved = relocateChange(matchingChange(change), edits);
    if (!moved) return undefined;
    relocatedChanges.push(moved);
  }
  return { ...finding, fix: { ...finding.fix, changes: relocatedChanges } };
}

function relocateDeferred(
  deferred: readonly RefusedFinding[],
  directory: string,
  virtualFiles: ReadonlyMap<string, string>,
  priorEdits: ReadonlyMap<string, AppliedFileEdits | undefined>,
): { retryable: FixableFinding[]; unresolvable: RefusedFinding[] } {
  const retryable: FixableFinding[] = [];
  const unresolvable: RefusedFinding[] = [];
  for (const item of deferred) {
    const relocated = hasFix(item.finding) ? relocateFindingChanges(item.finding, directory, priorEdits) : undefined;
    const reason = relocated ? trialRefusal([relocated], directory, virtualFiles, item.reason) : item.reason;
    if (relocated && reason === undefined) retryable.push(relocated);
    else unresolvable.push({ finding: item.finding, reason: reason ?? item.reason });
  }
  return { retryable, unresolvable };
}

// A file is refused as a whole, so one fix that breaks its syntax would refuse every other fix in it. Each finding on a
// refused file is staged alone and only those that fail alone are refused; the rest are staged again. Fixes that fail
// only together, such as a binding conflict, keep the refusal for the whole file.
function splitRefusedFiles(
  findings: readonly FixableFinding[],
  directory: string,
  { refusals: fileRefusals, overlapFile }: ReturnType<typeof stageFixes>,
  virtualFiles: ReadonlyMap<string, string>,
): Split {
  const refusals = new Map([...fileRefusals].map(([file, reason]) => [fileKey(file), reason]));
  const blockedReason = (finding: FixableFinding): string | undefined =>
    finding.fix.changes
      .map((change) => refusals.get(targetKey(directory, change.file)))
      .find((reason) => reason !== undefined);
  const blocked = findings.flatMap((finding) => {
    const fileReason = blockedReason(finding);
    return fileReason === undefined ? [] : [{ finding, reason: fileReason }];
  });
  // Import merging can move a hunk onto another edit after range checks. Retry only the affected
  // file's findings in scan order so an overlap does not discard independent edits on that file.
  const accepted: FixableFinding[] = [];
  let refused: RefusedFinding[] = [];
  if (blocked.length > 1) {
    for (const { finding, reason: fileReason } of blocked) {
      const reason = trialRefusal([...accepted, finding], directory, virtualFiles, fileReason);
      if (reason !== undefined) refused.push({ finding, reason });
      else if (overlapFile) accepted.push(finding);
    }
  }
  if (!refused.length) refused = blocked;
  const refusedFindings = new Set(refused.map(({ finding }) => finding));
  return { kept: findings.filter((finding) => !refusedFindings.has(finding)), refused };
}

// A deferred fix that no longer applies to the text earlier passes produced is left for the next run,
// rather than stopping every other fix. A syntax-refused one is reported now, so it cannot use up a pass.
function trialRefusal(
  findings: readonly FixableFinding[],
  directory: string,
  virtualFiles: ReadonlyMap<string, string>,
  deferredReason: string,
): string | undefined {
  try {
    return stageFixes(findings, directory, virtualFiles).refusals.values().next().value;
  } catch (error) {
    if (errorCode(error)) throw error;
    return deferredReason;
  }
}

interface SinglePassInput {
  pending: readonly FixableFinding[];
  directory: string;
  format: boolean;
  verifyTypes: boolean;
  virtualFiles: Map<string, string>;
  diskOriginals: Map<string, string | undefined>;
  uncheckedFiles: Map<string, string>;
  // One per fix run, so a type-check trial reuses the parsed config, file caches and program of the one before.
  typeCheckRun: string;
}

function recordStagedUpdates(
  updates: readonly FileUpdate[],
  diskOriginals: Map<string, string | undefined>,
  virtualFiles: Map<string, string>,
): void {
  for (const update of updates) {
    if (!diskOriginals.has(update.file)) diskOriginals.set(update.file, update.before);
    virtualFiles.set(update.file, update.after);
  }
}

// Earlier-file diagnostics have no current file to attribute them to. Check each addition against
// the accepted subset so independent fixes survive and an unsafe combination cannot pass. A refused
// part is halved until the fix that causes the error is alone.
function splitEarlierTypeError(
  findings: readonly FixableFinding[],
  { directory, virtualFiles, uncheckedFiles, typeCheckRun }: SinglePassInput,
  earlierError: string,
  watchedFiles: ReadonlyMap<string, string>,
): Split {
  const kept: FixableFinding[] = [];
  const refused: RefusedFinding[] = [];
  const history: StagedHistory = {
    virtualFiles,
    watchedFiles,
    run: typeCheckRun,
    unchecked: uncheckedFiles,
  };
  const waiting = halves(findings);
  for (let part = waiting.shift(); part; part = waiting.shift()) {
    const candidate = [...kept, ...part];
    let reason: string | undefined;
    try {
      const staged = stageFixes(candidate, directory, virtualFiles);
      const ownFiles = new Set(
        part.flatMap(({ fix }) => fix.changes.map((change) => realTarget(path.resolve(directory, change.file)))),
      );
      reason = checkStagedTypes(directory, staged, history, ownFiles) ?? staged.refusals.values().next().value;
    } catch (error) {
      if (errorCode(error)) throw error;
      reason = errorMessage(error);
    }
    if (!reason) kept.push(...part);
    else if (part.length === 1) refused.push({ finding: part[0], reason });
    else waiting.unshift(...halves(part));
  }
  // Without an attributed refusal, avoid retrying the same failing batch.
  return refused.length
    ? { kept, refused }
    : { kept: [], refused: findings.map((finding) => ({ finding, reason: earlierError })) };
}

// The refused files stay watched, so an error that a fix elsewhere causes in one of them is not lost with its own fixes.
function splitTypeRefusals(
  findings: readonly FixableFinding[],
  input: SinglePassInput,
  refusals: ReadonlyMap<string, string>,
  watchedFiles: ReadonlyMap<string, string>,
): Split {
  const { directory, virtualFiles, uncheckedFiles, typeCheckRun } = input;
  const history: StagedHistory = { virtualFiles, watchedFiles, run: typeCheckRun, unchecked: uncheckedFiles };
  const byFileKey = (reasons: ReadonlyMap<string, string>) =>
    new Map([...reasons].map(([file, reason]) => [fileKey(file), reason]));
  const split = splitByTypeErrors(findings, byFileKey(refusals), {
    filesOf: (finding) => finding.fix.changes.map((change) => targetKey(directory, change.file)),
    check: (candidates) => {
      try {
        const staged = stageFixes(candidates, directory, virtualFiles);
        if (staged.refusals.size || checkStagedTypes(directory, staged, history)) return undefined;
        return byFileKey(staged.refusals);
      } catch (error) {
        if (errorCode(error)) throw error;
        // Some fixes can only be staged together, such as imports merged with those of another fix.
        return undefined;
      }
    },
  });
  const [firstReason] = refusals.values();
  return split ?? splitEarlierTypeError(findings, input, firstReason, watchedFiles);
}

function watchFirstEdits(
  updates: readonly FileUpdate[],
  virtualFiles: ReadonlyMap<string, string>,
  watchedFiles: Map<string, string>,
): void {
  for (const { file, before } of updates) {
    if (before !== undefined && !virtualFiles.has(file)) watchedFiles.set(file, before);
  }
}

function runSinglePass(input: SinglePassInput): {
  applied: FixableFinding[];
  refused: RefusedFinding[];
  deferred: RefusedFinding[];
  priorEdits: Map<string, AppliedFileEdits | undefined>;
} {
  const { pending, directory, format, verifyTypes, virtualFiles, diskOriginals, uncheckedFiles, typeCheckRun } = input;
  const conflicts = splitCreateConflicts(pending, directory);
  const overlaps = splitOverlapConflicts(conflicts.kept, directory);
  let remaining = overlaps.kept;
  const refused: RefusedFinding[] = [];
  // The unchanged text of the files a rejected batch first edited, so that splitting it cannot lose sight of an
  // error one fix causes in a file only another fix edits.
  const watchedFiles = new Map<string, string>();
  const history: StagedHistory = { virtualFiles, watchedFiles, run: typeCheckRun, unchecked: uncheckedFiles };

  for (;;) {
    const staged = stageFixes(remaining, directory, virtualFiles);
    const { updates, refusals, hunksByFile } = staged;
    // Fixes that cannot be staged leave first, so that every refusal after this is a type error.
    if (refusals.size) {
      const split = splitRefusedFiles(remaining, directory, staged, virtualFiles);
      refused.push(...split.refused);
      remaining = split.kept;
      continue;
    }
    const earlierError = verifyTypes && updates.length ? checkStagedTypes(directory, staged, history) : undefined;
    if (refusals.size || earlierError) {
      watchFirstEdits(updates, virtualFiles, watchedFiles);
      const split = earlierError
        ? splitEarlierTypeError(remaining, input, earlierError, watchedFiles)
        : splitTypeRefusals(remaining, input, refusals, watchedFiles);
      refused.push(...split.refused);
      remaining = split.kept;
      continue;
    }
    // The formatted text is what gets written, so it has to pass the type gate too.
    const typeErrorFiles = (candidates: FileUpdate[]): ReadonlySet<string> => {
      if (!verifyTypes) return new Set();
      const formatted = { updates: candidates, refusals: new Map<string, string>() };
      const error = checkStagedTypes(directory, formatted, history);
      if (formatted.refusals.size) return new Set(formatted.refusals.keys());
      return new Set(error ? candidates.map(({ file }) => file) : []);
    };
    if (format) showFormattedChanges(remaining, directory, updates, hunksByFile, typeErrorFiles);
    recordStagedUpdates(updates, diskOriginals, virtualFiles);
    const deferred = [...conflicts.refused, ...overlaps.refused];
    const priorEdits = new Map<string, AppliedFileEdits | undefined>();
    if (deferred.length) {
      for (const update of updates)
        priorEdits.set(fileKey(update.file), editsOf(update, hunksByFile.get(update.file) ?? []));
    }
    return { applied: remaining, refused, deferred, priorEdits };
  }
}

function affectsSnapshot(change: FixChange, snapshot: FixSourceSnapshot, directory: string): boolean {
  const absolute = (file: string) => targetKey(directory, file);
  const file = absolute(change.file);
  if (snapshot.files.some((source) => absolute(source) === file)) return true;
  if (!snapshot.membership) return false;
  const relative = path.relative(absolute(snapshot.membership.root), file);
  if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) return false;
  return isProjectConfigurationFile(file) || (change.create === true && isProjectMembershipFile(file));
}

function validateSourceSnapshots(findings: readonly FixableFinding[], directory: string): void {
  const reviews = findings.filter(({ fix }) => fix.sourceSnapshot !== undefined);
  if (!reviews.length) return;
  const { readSnapshotText, resolveDirectory } = projectFileAccess([directory], directory);
  const checked = new Set<string>();
  const checkedProofs = new Set<string>();
  for (const finding of reviews) {
    const snapshot = finding.fix.sourceSnapshot;
    if (!snapshot) continue;
    const proof = compatibleSnapshotKey(finding);
    // Compatible edits with the same proof exclude exactly the same peers from conflict checks.
    if (proof && checkedProofs.has(proof)) continue;
    const key = proof ?? JSON.stringify(snapshot);
    if (
      !checked.has(key) &&
      !sourceSnapshotMatches(snapshot, boundedSnapshotReader(readSnapshotText), resolveDirectory)
    )
      throw new CliUsageError(`#${finding.id}: ${staleSourceSnapshot}. No files changed.`);
    checked.add(key);
    const conflicts = findings.some(
      (other) =>
        other !== finding &&
        (!proof || compatibleSnapshotKey(other) !== proof) &&
        other.fix.changes.some((change) => affectsSnapshot(change, snapshot, directory)),
    );
    if (conflicts)
      throw new CliUsageError(
        `#${finding.id}: another selected edit changes its project sources. No files changed. Select one edit and rescan.`,
      );
    if (proof) checkedProofs.add(proof);
  }
}

export function writeFixes(
  findings: readonly FixableFinding[],
  directory: string,
  {
    format,
    verifyTypes = true,
    dryRun = false,
    requireAll = false,
    validateUpdates,
    commitUpdates = (_applied, updates, beforeWrite) => writeFixUpdates(updates, undefined, beforeWrite),
  }: {
    format: boolean;
    verifyTypes?: boolean;
    dryRun?: boolean;
    requireAll?: boolean;
    validateUpdates?: (updates: FileUpdate[]) => void;
    commitUpdates?: (applied: FixableFinding[], updates: FileUpdate[], beforeWrite: () => void) => void;
  },
): WrittenFixes {
  const virtualFiles = new Map<string, string>();
  const diskOriginals = new Map<string, string | undefined>();
  const allApplied: FixableFinding[] = [];
  const allRefused: RefusedFinding[] = [];
  const uncheckedFiles = new Map<string, string>();
  const typeCheckRun = startTypeCheckRun();
  let pending: FixableFinding[] = [...findings];

  for (let pass = 1; pass <= MAX_FIX_PASSES && pending.length; pass++) {
    const passResult = runSinglePass({
      pending,
      directory,
      format: format && !dryRun,
      verifyTypes,
      virtualFiles,
      diskOriginals,
      uncheckedFiles,
      typeCheckRun,
    });
    allApplied.push(...passResult.applied);
    allRefused.push(...passResult.refused);
    if (!passResult.deferred.length) break;
    if (pass === MAX_FIX_PASSES) {
      allRefused.push(...explainPassLimit(passResult.deferred, MAX_FIX_PASSES));
      break;
    }
    const { retryable, unresolvable } = relocateDeferred(
      passResult.deferred,
      directory,
      virtualFiles,
      passResult.priorEdits,
    );
    allRefused.push(...unresolvable);
    if (!retryable.length) break;
    pending = retryable;
  }

  if (requireAll && allRefused.length) {
    const reasons = allRefused.map(({ finding, reason }) => `#${finding.id}: ${reason}`);
    throw new CliUsageError('Selected fixes could not all be applied. No files changed. ' + reasons.join('\n'));
  }
  const finalUpdates: FileUpdate[] = [];
  for (const [file, before] of diskOriginals) {
    const after = virtualFiles.get(file);
    if (after !== undefined && after !== before) finalUpdates.push({ file, before, after });
  }
  validateUpdates?.(finalUpdates);
  // Trials also check edits that were later refused, which the note must not name.
  const finalReasons = new Set(finalUpdates.flatMap(({ file }) => uncheckedFiles.get(file) ?? []));
  const skippedNote = verifyTypes && finalUpdates.length ? typeCheckSkippedNote(finalReasons) : undefined;
  if (skippedNote) console.error(terminalSafe(skippedNote));
  if (finalUpdates.length && !dryRun) {
    const leftoverNote = leftoverTemporaryNote(leftoverTemporaryFiles(finalUpdates.map(({ file }) => file)));
    if (leftoverNote) console.error(terminalSafe(leftoverNote));
  }
  if (finalUpdates.length) {
    if (dryRun) validateSourceSnapshots(allApplied, directory);
    else
      commitUpdates(allApplied, finalUpdates, () => {
        validateSourceSnapshots(allApplied, directory);
        // The index or selected ref can change while the replacement files are staged.
        validateUpdates?.(finalUpdates);
      });
  }
  return { applied: allApplied, refused: allRefused, changedFiles: finalUpdates.length, updates: finalUpdates };
}
