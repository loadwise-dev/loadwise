// Applies a site fix to file text. A fix stores the exact original lines, so it is applied only
// where those lines still exist; an edit made since the scan moves or removes them and the fix then
// refuses instead of guessing.

import { buildReplacement, isChangeApplied, locateChange, splitLinesWithEndings } from '../../editor/apply-fix.js';
import { sourceSnapshotMatches, staleSourceSnapshot } from '../../shared/fix/fix-source-snapshot.js';
import type { ApplyResult, TextResult } from '../../editor/apply-fix.js';
import type { FindingFix, FixChange } from '../../shared/types.js';
import type { FileAccessors, CaptureChange } from '../types/fix-files.js';

function splitLines(text: string): string[] {
  return text.split(/\r?\n/);
}

// Findings of one import share one rewrite, so once it is written the others' original lines are
// gone. The changes written to each file, valid while the file still holds the text written, tell
// that apart from a real edit made since the scan. Kept per run by the caller, so nothing outlives it.
type WrittenByFile = Map<string, { text: string; identities: Set<string>; snapshotHash?: string }>;

const changeIdentity = (change: FixChange): string => JSON.stringify([change.file, change.before, change.after]);

function writtenThisRun(writtenByFile: WrittenByFile, file: string, text: string, change: FixChange): boolean {
  const written = writtenByFile.get(file);
  return written?.text === text && written.identities.has(changeIdentity(change));
}

function rememberWritten(
  writtenByFile: WrittenByFile,
  file: string,
  text: string,
  changes: readonly FixChange[],
  snapshotHash: string | undefined,
): void {
  const identities = new Set(changes.map(changeIdentity));
  const previous = writtenByFile.get(file);
  for (const identity of previous?.identities ?? []) identities.add(identity);
  writtenByFile.set(file, { text, identities, snapshotHash });
}

// A rewrite whose result is already at the reported place, or that this run wrote, is not stale.
function isAlreadyInFile(
  text: string,
  lines: readonly string[],
  change: FixChange,
  writtenByFile: WrittenByFile,
): boolean {
  if (writtenThisRun(writtenByFile, change.file, text, change)) return true;
  if (change.after.trim() === '') return false;
  return locateChange([...lines], { ...change, before: change.after }) !== -1;
}

// Returns the new text, or { error } when the code no longer matches the scan. Unlike the editor's
// applyChangesToText, every change must apply: one already in the file refuses the whole file, and
// every line keeps its own line break, so a mixed-ending file is not rewritten as a whole.
function applyAllChangesToText(
  text: string,
  changes: readonly FixChange[],
  capture?: CaptureChange,
  writtenByFile: WrittenByFile = new Map(),
): TextResult {
  const fallbackEol = text.includes('\r\n') ? '\r\n' : '\n';
  const lineEntries = splitLinesWithEndings(text);
  const lines = lineEntries.map((entry) => entry.content);
  const located: { row: number; removed: number; added: string[] }[] = [];
  for (const change of changes) {
    const row = locateChange(lines, change);
    if (row === -1) {
      if (isAlreadyInFile(text, lines, change, writtenByFile)) return { error: 'already applied' };
      return { error: `the code at line ${change.line} changed since the scan` };
    }
    const after = splitLines(change.after);
    // An added import keeps the original lines, so look for the rewritten block before applying it
    // again.
    if (isChangeApplied(lines, row, change)) return { error: 'already applied' };
    located.push({ row, removed: splitLines(change.before).length, added: after });
  }
  located.sort((left, right) => right.row - left.row);
  for (let index = 1; index < located.length; index++) {
    if (located[index].row + located[index].removed > located[index - 1].row) return { error: 'overlapping changes' };
  }
  for (const { row, removed, added } of located) {
    const replacement = buildReplacement(lineEntries, row, removed, added, fallbackEol);
    const original = lineEntries.splice(row, removed, ...replacement).map((entry) => entry.content);
    capture?.({ file: changes[0].file, line: row + 1, before: original.join('\n'), after: added.join('\n') });
  }
  return { text: lineEntries.map((entry) => entry.content + entry.eol).join('') };
}

// Groups a fix's changes by file and applies them through the given file accessors.
function applyFix(
  fix: Pick<FindingFix, 'changes' | 'sourceSnapshot'>,
  { readFile, writeFile }: FileAccessors,
  capture?: CaptureChange,
  writtenByFile: WrittenByFile = new Map(),
): ApplyResult {
  const current = new Map<string, string>();
  const readCurrent = (file: string): string => {
    const saved = current.get(file);
    if (saved !== undefined) return saved;
    const text = readFile(file);
    current.set(file, text);
    return text;
  };
  const snapshot = fix.sourceSnapshot;
  const guardedFile = snapshot?.files.length === 1 ? snapshot.files[0] : undefined;
  const snapshotFile = fix.changes.every(({ file }) => file === guardedFile) ? guardedFile : undefined;
  const previous = snapshotFile && writtenByFile.get(snapshotFile);
  // Independent edits from the same snapshot can share updates this run wrote. A different
  // previous edit or intervening change invalidates the source proof.
  const continuesSnapshot =
    snapshot &&
    snapshotFile &&
    previous &&
    previous.snapshotHash === snapshot.hash &&
    previous.text === readCurrent(snapshotFile);
  if (!continuesSnapshot && !sourceSnapshotMatches(snapshot, readCurrent)) return { error: staleSourceSnapshot };

  const byFile = new Map<string, FixChange[]>();
  for (const change of fix.changes) {
    const changesOfFile = byFile.get(change.file) ?? [];
    changesOfFile.push(change);
    byFile.set(change.file, changesOfFile);
  }
  const updates: [string, string][] = [];
  const captured: FixChange[] = [];
  const collect: CaptureChange | undefined = capture ? (change) => captured.push(change) : undefined;
  for (const [file, changes] of byFile) {
    const result = applyAllChangesToText(readCurrent(file), changes, collect, writtenByFile);
    if (result.error !== undefined) return { error: `${file}: ${result.error}` };
    updates.push([file, result.text]);
  }
  // Every file is checked before any is written, so a stale fix never leaves a half-applied change.
  for (const [file, text] of updates) {
    writeFile(file, text);
    rememberWritten(
      writtenByFile,
      file,
      text,
      byFile.get(file) ?? [],
      snapshotFile === file ? snapshot?.hash : undefined,
    );
  }
  if (capture) for (const change of captured) capture(change);
  return { files: updates.map(([file]) => file) };
}

export type { WrittenByFile };
export { applyAllChangesToText, applyFix };
