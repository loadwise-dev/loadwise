import * as ts from 'typescript';
import type { Node, SourceFile } from 'typescript';
import type { FixChange, LoadedFile, TextEdit } from '../types.js';
import type { CommentableEdit } from '../types/fix-hunks.js';
import type * as Typescript from 'typescript';

/** Edits that touch consecutive lines of one file, rendered as one hunk. */
interface HunkGroup {
  firstRow: number;
  lastRow: number;
  edits: CommentableEdit[];
}

function lineStartsOf(text: string): number[] {
  const starts = [0];
  for (let index = text.indexOf('\n'); index !== -1; index = text.indexOf('\n', index + 1)) starts.push(index + 1);
  return starts;
}

function lineOf(entry: Pick<LoadedFile, 'lineStarts'>, offset: number): number {
  let low = 0;
  let high = entry.lineStarts.length - 1;
  while (low < high) {
    const middle = (low + high + 1) >> 1;
    if (entry.lineStarts[middle] <= offset) low = middle;
    else high = middle - 1;
  }
  return low;
}

// The innermost node whose span starts at the reported position.
function innermostNodeAt(ts: typeof Typescript, sourceFile: SourceFile, offset: number): Node | undefined {
  let found: Node | undefined;
  (function visit(node: Node): void {
    if (node.getStart(sourceFile) <= offset && offset < node.end) {
      found = node;
      ts.forEachChild(node, visit);
    }
  })(sourceFile);
  return found;
}

function nodeAtPosition(entry: LoadedFile, offset: number): Node | undefined {
  if (!entry.sourceFile) return undefined;
  return innermostNodeAt(ts, entry.sourceFile, offset);
}

function parseErrorCount(entry: Pick<LoadedFile, 'absolute' | 'scriptKind'>, text: string): number {
  const reparsed = ts.createSourceFile(entry.absolute, text, ts.ScriptTarget.Latest, false, entry.scriptKind);
  return reparsed.parseDiagnostics?.length ?? 0;
}

function applyEdits(text: string, edits: readonly TextEdit[]): string {
  let result = text;
  const indexed = edits.map((edit: TextEdit, index: number) => ({ edit, index }));
  // Replace the old span before inserting at its start, keeping same-position insertions in input order.
  indexed.sort(
    (left, right) => right.edit.start - left.edit.start || right.edit.end - left.edit.end || right.index - left.index,
  );
  for (const { edit } of indexed) {
    result = result.slice(0, edit.start) + edit.text + result.slice(edit.end);
  }
  return result;
}

function overlapping(edits: readonly TextEdit[]): boolean {
  const sorted = [...edits].sort((left, right) => left.start - right.start || left.end - right.end);
  return sorted.some((edit, index) => index > 0 && edit.start < sorted[index - 1].end);
}

// Groups edits into hunks and renders each as the original and rewritten lines. A why-comment
// insertion (`comment: true`) joins the hunk that holds its line, or forms its own, without
// widening any hunk, so leaving the comment out gives exactly the hunks of the code edits alone.
function hunksFor(
  entry: Pick<LoadedFile, 'filename' | 'text' | 'lineStarts'>,
  edits: readonly CommentableEdit[],
  joinDistance: number,
): FixChange[] {
  const sorted = [...edits].sort((left, right) => left.start - right.start);
  const groups: HunkGroup[] = [];
  for (const edit of sorted) {
    if (edit.comment) continue;
    const firstRow = lineOf(entry, edit.start);
    // A consumed line break belongs inside the hunk, before the next row's text.
    const lastRow = lineOf(entry, edit.end);
    const group = groups.at(-1);
    if (group && firstRow - group.lastRow <= joinDistance) {
      group.edits.push(edit);
      group.lastRow = Math.max(group.lastRow, lastRow);
    } else groups.push({ firstRow, lastRow, edits: [edit] });
  }
  for (const edit of sorted.filter((candidate) => candidate.comment)) {
    const row = lineOf(entry, edit.start);
    const group = groups.find(({ firstRow, lastRow }) => firstRow <= row && row <= lastRow);
    if (group) group.edits.push(edit);
    else groups.push({ firstRow: row, lastRow: row, edits: [edit] });
  }
  groups.sort((left, right) => left.firstRow - right.firstRow);
  return groups.map(({ firstRow, lastRow, edits: groupEdits }) => {
    const start = entry.lineStarts[firstRow];
    const end = lineEnd(entry, lastRow);
    const before = entry.text.slice(start, end);
    const bom = firstRow === 0 && before.startsWith('\uFEFF') ? '\uFEFF' : '';
    const codeStart = start + bom.length;
    // Edits on either side of the BOM share a position after it is removed.
    const ordered = bom ? [...groupEdits].sort((left, right) => left.start - right.start) : groupEdits;
    const shifted = ordered.map((edit) => ({
      ...edit,
      start: Math.max(0, edit.start - codeStart),
      end: Math.max(0, edit.end - codeStart),
    }));
    const after = bom + applyEdits(before.slice(bom.length), shifted);
    return { file: entry.filename, line: firstRow + 1, before, after };
  });
}

// Offset just past the last character of the row, before its line break.
function lineEnd(entry: Pick<LoadedFile, 'lineStarts' | 'text'>, row: number): number {
  const next = entry.lineStarts[row + 1];
  if (next === undefined) return entry.text.length;
  return entry.text[next - 2] === '\r' ? next - 2 : next - 1;
}

function normalize(text: string): string {
  return text.replaceAll('\r\n', '\n');
}

function validFix(entry: LoadedFile, edits: readonly TextEdit[] | undefined): boolean {
  if (!edits?.length || overlapping(edits)) return false;
  if (edits.some((edit: TextEdit) => edit.start < 0 || edit.end > entry.text.length || edit.start > edit.end))
    return false;
  if (!entry.sourceFile) return true;
  return parseErrorCount(entry, applyEdits(entry.text, edits)) <= (entry.sourceFile.parseDiagnostics?.length ?? 0);
}

export { applyEdits, innermostNodeAt, lineStartsOf, nodeAtPosition, parseErrorCount, hunksFor, normalize, validFix };
