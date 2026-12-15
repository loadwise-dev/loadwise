import type { FindingFix, FixChange } from '../shared/types.js';
// Applies a site fix to file text. A fix stores the exact original lines, so it is applied only
// where those lines still exist; an edit made since the scan moves or removes them and the fix then
// refuses instead of guessing.

// How far from the reported line the original lines may have moved because of edits elsewhere in
// the file.
const maxLineDrift = 200;
const alreadyApplied = 'already applied';
const overlappingChanges = 'overlapping changes';

/** Either the new text or the reason the fix was refused. */
export type TextResult = { text: string; error?: undefined } | { text?: undefined; error: string };

/** Either the files that were written or the reason the fix was refused. */
export type ApplyResult =
  { files: string[]; error?: undefined } | { files?: undefined; error: string; overlapFile?: string };

interface ApplyOptions {
  /** Refuse unless every change is at its reported line. */
  exactLocation?: boolean;
  /** Receives each change as it was applied, with the lines it really replaced. */
  capture?: (change: FixChange) => void;
}

/**
 * The file accessors `applyFix` works through; `readFile` throws ENOENT or returns undefined for a
 * missing file.
 */
export interface FileAccess {
  readFile(file: string): string | undefined;
  writeFile(file: string, text: string): void;
}

interface NamedImport {
  head: string;
  namesText: string;
  tail: string;
  module: string;
  names: string[];
}

type MergedImport =
  { applied: true; row?: undefined; line?: undefined } | { applied?: undefined; row: number; line: string };

interface LocatedChange {
  row: number;
  removed: number;
  added: string[];
}

function splitLines(text: string): string[] {
  return text.split(/\r?\n/);
}

function splitLinesWithEndings(text: string): Array<{ content: string; eol: string }> {
  const result: Array<{ content: string; eol: string }> = [];
  let start = 0;
  for (let index = 0; index < text.length; index++) {
    if (text[index] !== '\n') continue;
    const end = index > start && text[index - 1] === '\r' ? index - 1 : index;
    result.push({ content: text.slice(start, end), eol: text.slice(end, index + 1) });
    start = index + 1;
  }
  result.push({ content: text.slice(start), eol: '' });
  return result;
}

// Prefer the reported row. When `exactLocation` is false, a unique nearby match identifies a shifted edit.
function locateChange(lines: readonly string[], change: FixChange, exactLocation = false): number {
  const expected = splitLines(change.before);
  const reported = change.line - 1;
  const matchesAt = (row: number) => expected.every((line, offset) => lines[row + offset] === line);
  if (matchesAt(reported)) return reported;
  if (exactLocation) return -1;
  const last = Math.min(lines.length - expected.length, reported + maxLineDrift);
  let match = -1;
  for (let row = Math.max(0, reported - maxLineDrift); row <= last; row++) {
    if (!matchesAt(row)) continue;
    if (match !== -1) return -1;
    match = row;
  }
  return match;
}

/** An applied change that landed on a different line than the fix reported. */
export interface RelocatedChange {
  file: string;
  reportedLine: number;
  line: number;
  text: string;
}

// The applied changes that did not land where the fix reported them, paired by file and original
// text. The command line text report shows these (not `--json`, and not the scoped path) so a repeated
// statement such as `await flush();` cannot be edited at another place without the reader seeing it.
// `reported` holds the lines as they are in the
// file now; `asReported`, when given, is the same changes in the same order with the lines the
// report showed, which is what the note names.
function relocatedChanges(
  reported: readonly FixChange[],
  applied: readonly FixChange[],
  asReported: readonly FixChange[] = reported,
): RelocatedChange[] {
  const sameSpot = (left: FixChange, right: FixChange) =>
    left.file === right.file && left.line === right.line && left.before === right.before;
  const unmatchedReported = reported
    .map((change, index) => ({ change, shownLine: asReported[index].line }))
    .filter(({ change }) => !change.create);
  const relocated: RelocatedChange[] = [];
  function pair(change: FixChange, exact: boolean): boolean {
    const index = unmatchedReported.findIndex(({ change: original }) =>
      exact ? sameSpot(original, change) : original.file === change.file && original.before === change.before,
    );
    if (index === -1) return false;
    const [original] = unmatchedReported.splice(index, 1);
    if (original.shownLine !== change.line)
      relocated.push({ file: change.file, reportedLine: original.shownLine, line: change.line, text: change.before });
    return true;
  }
  // Reserve exact rebased matches first so repeated statements retain their original line numbers.
  const unmatchedApplied = applied.filter((change) => !pair(change, true));
  for (const change of unmatchedApplied) pair(change, false);
  return relocated;
}

function relocationNote({ file, reportedLine, line, text }: RelocatedChange): string {
  return `  Note: edited ${file}:${line} instead of the reported line ${reportedLine}: ${text.split('\n')[0].trim()}`;
}

// Two findings can share one change, such as the same missing index or the same batched helper. An
// insertion keeps the original lines, so the rewritten block around them means this change is
// already in the file.
function isChangeApplied(lines: readonly string[], row: number, change: FixChange): boolean {
  const beforeLength = splitLines(change.before).length;
  const after = splitLines(change.after);
  for (let start = Math.max(0, row + beforeLength - after.length); start <= row; start++) {
    if (after.every((line, offset) => lines[start + offset] === line)) return true;
  }
  return false;
}

// `import { a, b } from 'module';` on one line: the text before the names, the names, and the rest.
const namedImportPattern = /^(\s*import\s+(?:type\s+)?\{)([^}]*)(\}\s*from\s*(['"])([^'"]+)\4.*)$/;

function parseNamedImport(line: string): NamedImport | undefined {
  const match = namedImportPattern.exec(line);
  if (!match) return;
  const names = match[2]
    .split(',')
    .map((name) => name.trim())
    .filter(Boolean);
  return { head: match[1], namesText: match[2], tail: match[3], module: match[5], names };
}

// Compare local bindings, not imported names. Comments and modifiers need a full parser.
function distinctImportBindings(names: readonly string[]): boolean {
  const bindings = new Set<string>();
  for (const name of names) {
    const local = /^(?:[a-zA-Z_$][\w$]*\s+as\s+)?([a-zA-Z_$][\w$]*)$/.exec(name)?.[1];
    if (!local || bindings.has(local)) return false;
    bindings.add(local);
  }
  return true;
}

function appendImportNames(current: NamedImport, added: string[]): string {
  const trimmed = current.namesText.trimEnd();
  const trailing = current.namesText.slice(trimmed.length);
  return current.head + trimmed.replace(/,$/, '') + ', ' + added.join(', ') + trailing + current.tail;
}

/** Combine independently planned additions to the same unchanged, single-line named import. */
export function combineNamedImportAdditions(before: string, first: string, second: string): string | undefined {
  const original = parseNamedImport(before);
  const current = parseNamedImport(first);
  const next = parseNamedImport(second);
  if (!original || !current || !next || /[\r\n]/.test(before + first + second)) return;
  for (const proposed of [current, next]) {
    if (original.head !== proposed.head || original.tail !== proposed.tail) return;
    if (proposed.names.length <= original.names.length) return;
    if (!original.names.every((name, index) => proposed.names[index] === name)) return;
    if (!distinctImportBindings(proposed.names)) return;
  }
  const added = next.names.filter((name) => !current.names.includes(name));
  if (!added.length) return first;
  if (!distinctImportBindings([...current.names, ...added])) return;
  return appendImportNames(current, added);
}

// Several fixes in one file often add names to the same import line. Once one has, the line no
// longer matches the others' original text, so a one-line named-import change is merged into that
// module's current import instead. Returns the row and merged line, { applied: true } when every
// name is already imported, or undefined.
function mergeNamedImport(lines: readonly string[], change: FixChange): MergedImport | undefined {
  const [before, after] = [change.before, change.after].map(splitLines);
  if (before.length !== 1 || after.length !== 1) return;
  const original = parseNamedImport(before[0]);
  const wanted = parseNamedImport(after[0]);
  if (!original || !wanted || original.head !== wanted.head || original.tail !== wanted.tail) return;
  // A stale import can absorb additions only. Merging a removal would silently keep the removed binding.
  const wantedNames = new Set(wanted.names);
  if (wantedNames.size <= original.names.length || !original.names.every((name) => wantedNames.has(name))) return;
  for (const [row, line] of lines.entries()) {
    const current = parseNamedImport(line);
    if (current?.module !== wanted.module || current.head.trim() !== wanted.head.trim()) continue;
    if (!original.names.every((name) => current.names.includes(name))) continue;
    const added = wanted.names.filter((name) => !current.names.includes(name));
    if (!added.length) return { applied: true };
    if (!distinctImportBindings([...current.names, ...added])) return;
    if (!current.names.length) return { row, line: current.head + wanted.namesText + current.tail };
    return { row, line: appendImportNames(current, added) };
  }
}

function collectImportChange(
  lines: readonly string[],
  change: FixChange,
  mergedImports: Map<number, string>,
): string | undefined {
  const merged = mergeNamedImport(lines, change);
  if (!merged) return `the code at line ${change.line} changed since the scan`;
  if (merged.applied) return;
  const previous = mergedImports.get(merged.row);
  const combined = previous ? combineNamedImportAdditions(lines[merged.row], previous, merged.line) : merged.line;
  if (combined === undefined) return overlappingChanges;
  mergedImports.set(merged.row, combined);
}

export type LineEntry = { content: string; eol: string };

// The lines that replace `removed` lines at `row`, keeping each line's own terminator where it can.
function buildReplacement(
  lineEntries: readonly LineEntry[],
  row: number,
  removed: number,
  added: readonly string[],
  fallbackEol: string,
): LineEntry[] {
  const removedEntries = lineEntries.slice(row, row + removed);
  const defaultEol =
    removedEntries.find((entry) => entry.eol)?.eol ||
    lineEntries[row - 1]?.eol ||
    lineEntries[row + removed]?.eol ||
    fallbackEol;
  // Unchanged lines keep their own ending wherever they land; only the rest take it by position.
  const matchedRemoved = new Map<number, number>();
  let nextRemoved = 0;
  for (const [index, content] of added.entries()) {
    const found = removedEntries.findIndex((entry, at) => at >= nextRemoved && entry.content === content);
    if (found === -1) continue;
    matchedRemoved.set(index, found);
    nextRemoved = found + 1;
  }
  const matchedRows = new Set(matchedRemoved.values());
  const replacement = added.map((content, index): { content: string; eol: string | undefined } => {
    if (!removed) return { content, eol: defaultEol };
    const matchedRow = matchedRemoved.get(index);
    if (matchedRow !== undefined) return { content, eol: removedEntries[matchedRow].eol };
    if (index === added.length - 1) return { content, eol: removedEntries[removed - 1].eol };
    if (index < removed - 1 && !matchedRows.has(index)) return { content, eol: removedEntries[index].eol };
    return { content, eol: undefined };
  });
  // An inserted line takes the terminator of its neighbour in the replacement, not a distant one.
  for (const [index, entry] of replacement.entries()) {
    if (entry.eol !== undefined) continue;
    entry.eol =
      replacement[index - 1]?.eol || replacement.slice(index + 1).find((later) => later.eol)?.eol || defaultEol;
  }
  // Only the file's last line may lack a terminator; one kept mid-replacement would join its neighbour.
  for (const entry of replacement.slice(0, -1)) entry.eol ||= defaultEol;
  // A block that ends at an unterminated EOF keeps its last line unterminated, even if that line was retained from earlier.
  if (removed && !removedEntries[removed - 1].eol && row + removed === lineEntries.length && replacement.length) {
    replacement[replacement.length - 1].eol = '';
  }
  return replacement.map(({ content, eol }) => ({ content, eol: eol ?? defaultEol }));
}

// Returns the new text, or { error } when the code no longer matches the scan.
function applyChangesToText(
  text: string,
  changes: readonly FixChange[],
  { exactLocation = false, capture }: ApplyOptions = {},
): TextResult {
  const fallbackEol = text.includes('\r\n') ? '\r\n' : '\n';
  const lineEntries = splitLinesWithEndings(text);
  const lines = lineEntries.map((entry) => entry.content);
  const located: LocatedChange[] = [];
  const mergedImports = new Map<number, string>();
  for (const change of changes) {
    const row = locateChange(lines, change, exactLocation);
    if (exactLocation && row !== change.line - 1)
      return { error: `the code at line ${change.line} changed since the scan` };
    if (row === -1) {
      const error = collectImportChange(lines, change, mergedImports);
      if (error) return { error };
      continue;
    }
    if (isChangeApplied(lines, row, change)) {
      if (exactLocation) return { error: `the change at line ${change.line} is already in the file` };
      continue;
    }
    located.push({ row, removed: splitLines(change.before).length, added: splitLines(change.after) });
  }
  for (const [row, line] of mergedImports) located.push({ row, removed: 1, added: [line] });
  if (!located.length) return { error: alreadyApplied };
  located.sort((left, right) => right.row - left.row);
  for (let index = 1; index < located.length; index++) {
    if (located[index].row + located[index].removed > located[index - 1].row) return { error: overlappingChanges };
  }
  for (const { row, removed, added } of located) {
    const removedEntries = lineEntries.slice(row, row + removed);
    const replacement = buildReplacement(lineEntries, row, removed, added, fallbackEol);
    lineEntries.splice(row, removed, ...replacement);
    const original = removedEntries.map((entry) => entry.content);
    capture?.({ file: changes[0].file, line: row + 1, before: original.join('\n'), after: added.join('\n') });
  }
  return { text: lineEntries.map((entry) => entry.content + entry.eol).join('') };
}

// A change with `create: true` holds a whole new file. It refuses to overwrite a different existing
// file, and an identical one means the fix was already applied.
function createdFileText(change: FixChange, currentText: string | undefined): TextResult {
  if (currentText === undefined) return { text: change.after };
  if (splitLines(currentText).join('\n') === splitLines(change.after).join('\n')) return { error: alreadyApplied };
  return { error: 'the file already exists with different content' };
}

function isMissingFileError(error: unknown): boolean {
  return typeof error === 'object' && error !== null && 'code' in error && error.code === 'ENOENT';
}

function readIfExists(readFile: FileAccess['readFile'], file: string): string | undefined {
  try {
    return readFile(file);
  } catch (error) {
    if (isMissingFileError(error)) return undefined;
    throw error;
  }
}

// Groups a fix's changes by file and applies them through the given file accessors. `readFile`
// throws an ENOENT error (or returns undefined) for a missing file; `writeFile` creates the parent
// folders of a new file.
function applyFix(
  fix: Pick<FindingFix, 'changes'>,
  { readFile, writeFile }: FileAccess,
  options?: ApplyOptions,
): ApplyResult {
  const byFile = new Map<string, FixChange[]>();
  for (const change of fix.changes) {
    const fileChanges = byFile.get(change.file);
    if (fileChanges) fileChanges.push(change);
    else byFile.set(change.file, [change]);
  }
  const updates: [string, string][] = [];
  for (const [file, changes] of byFile) {
    const created = changes.some((change) => change.create);
    if (created && changes.length > 1) return { error: `${file}: a new file cannot take other changes` };
    const currentText = readIfExists(readFile, file);
    let result: TextResult;
    if (created) result = createdFileText(changes[0], currentText);
    else if (currentText === undefined) return { error: `${file}: the file no longer exists` };
    else result = applyChangesToText(currentText, changes, options);
    // A file another fix already changed the same way, such as a shared batch helper, needs no
    // write.
    if (result.error === alreadyApplied && !options?.exactLocation) continue;
    if (result.text === undefined) {
      const error = `${file}: ${result.error}`;
      return result.error === overlappingChanges ? { error, overlapFile: file } : { error };
    }
    if (created) options?.capture?.(changes[0]);
    updates.push([file, result.text]);
  }
  if (!updates.length) return { error: alreadyApplied };
  // Every file is checked before any is written, so a stale fix never leaves a half-applied change.
  for (const [file, text] of updates) writeFile(file, text);
  return { files: updates.map(([file]) => file) };
}

export {
  applyChangesToText,
  applyFix,
  buildReplacement,
  isChangeApplied,
  locateChange,
  relocatedChanges,
  relocationNote,
  splitLinesWithEndings,
};
