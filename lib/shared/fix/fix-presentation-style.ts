import { findLineIndex } from '../../performance/sql/locations.js';
import { lineStartsOf } from './fix-hunks.js';
import { scriptFile } from './fix-presentation-prettier.js';
import { splitRows } from './fix-presentation-rows.js';
import { diagnoseTexts, syntaxErrorCount } from './fix-safety.js';
import { syntaxBatch, type SyntaxOutput } from '../system/syntax-engine.js';
import type { TextEdit } from '../types.js';
import type { FileStyle, IndentedRow, StyleRegion } from '../types/fix-presentation.js';

/** What the engine reads from a file's syntax tree for its style: the statements, strings and rows inside text. */
type StyleSyntax = SyntaxOutput<'fileStyle'>;

// Without Prettier, the changed rows of a fix take the file's own style: its semicolons,
// indentation and string quotes, read from the rows no fix wrote. A style the file does not clearly
// follow stays as the fix wrote it.
const dominantShare = 0.8;
const minimumStyleSamples = 3;
// Fix builders indent nested code by this many spaces on top of the indentation they copy from the
// file.
const builtIndentWidth = 2;
const quoteCharacters = ['"', "'"];
// A statement starting with one of these would continue the one before it once that one's semicolon
// is gone.
const continuationStarts = new Set(['(', '[', '`', '+', '-', '/', '<', '.', '*']);

// The style the samples clearly follow, or undefined.
function dominantStyle<Style>(counts: ReadonlyMap<Style, number>): Style | undefined {
  const total = [...counts.values()].reduce((sum, count) => sum + count, 0);
  if (total < minimumStyleSamples) return;
  for (const [style, count] of counts) if (count / total >= dominantShare) return style;
}

function countStyle<Style>(counts: Map<Style, number>, style: Style): void {
  counts.set(style, (counts.get(style) ?? 0) + 1);
}

const indentationOf = (row: string): string => /^[ \t]*/.exec(row)?.[0] ?? '';

// A tab, the file's run of spaces per level, or undefined.
function indentationStyle(samples: readonly string[]): string | undefined {
  const counts = new Map<string, number>();
  const steps = new Map<number, number>();
  let previousWidth = 0;
  for (const indentation of samples) {
    if (/^\t+$/.test(indentation)) countStyle(counts, '\t');
    else if (/^ +$/.test(indentation)) {
      countStyle(counts, ' ');
      if (indentation.length > previousWidth) countStyle(steps, indentation.length - previousWidth);
      previousWidth = indentation.length;
    }
  }
  const style = dominantStyle(counts);
  if (style !== ' ') return style;
  const width = [...steps].sort((left, right) => right[1] - left[1])[0]?.[0];
  return width ? ' '.repeat(width) : undefined;
}

// Re-indents the changed rows of a region that a builder nested in its own two-space unit, relative
// to the region's first row, whose indentation was copied from the file.
function indentationEdits(
  region: StyleRegion,
  rows: readonly string[],
  lineStarts: readonly number[],
  editable: (row: number) => boolean,
  style: string | undefined,
): TextEdit[] {
  if (!style || style === ' '.repeat(builtIndentWidth)) return [];
  const firstRow = rows.slice(region.start, region.end).findIndex((row) => row.trim());
  if (firstRow === -1) return [];
  const base = indentationOf(rows[region.start + firstRow]);
  const nested: IndentedRow[] = [];
  for (let row = region.start; row < region.end; row++) {
    const indentation = indentationOf(rows[row]);
    if (!editable(row) || !rows[row].trim() || !indentation.startsWith(base)) continue;
    const extra = indentation.slice(base.length);
    if (/^ +$/.test(extra) && extra.length % builtIndentWidth === 0) nested.push({ row, indentation, extra });
  }
  // Nesting only in steps of twice the builder's unit may already be the file's own four spaces.
  if (!nested.some(({ extra }) => extra.length % (2 * builtIndentWidth) === builtIndentWidth)) return [];
  return nested.map(({ row, indentation, extra }) => ({
    start: lineStarts[row],
    end: lineStarts[row] + indentation.length,
    text: base + style.repeat(extra.length / builtIndentWidth),
  }));
}

// The file's own style, from the code outside `regions`.
function fileStyle(
  syntax: StyleSyntax,
  text: string,
  rows: readonly string[],
  lineStarts: readonly number[],
  outside: (row: number) => boolean,
): FileStyle {
  const rowAt = (offset: number) => findLineIndex(lineStarts, offset);
  // Rows that start inside a string, template or comment, whose leading space belongs to that text.
  const insideText = new Set(syntax.insideText);
  const nodeStartRows = new Set(syntax.nodeStartRows);
  const indentSamples: string[] = [];
  rows.forEach((row: string, index: number) => {
    if (!outside(index) || insideText.has(index) || !row.trim()) return;
    if (nodeStartRows.has(index)) indentSamples.push(indentationOf(row));
  });
  const semicolonCounts = new Map<boolean, number>();
  for (const { end } of syntax.statements) {
    if (outside(rowAt(end - 1))) countStyle(semicolonCounts, text[end - 1] === ';');
  }
  const quoteCounts = new Map<string, number>();
  for (const { start, end } of syntax.strings) {
    const raw = text.slice(start, end);
    // A string holding a quote has its quotes chosen for it.
    if (!outside(rowAt(start)) || quoteCharacters.some((quote) => raw.slice(1, -1).includes(quote))) continue;
    if (quoteCharacters.includes(raw[0])) countStyle(quoteCounts, raw[0]);
  }
  return {
    insideText,
    semicolons: dominantStyle(semicolonCounts),
    quote: dominantStyle(quoteCounts),
    indentation: indentationStyle(indentSamples),
  };
}

// Adds or drops the semicolon ending each changed statement. One is dropped only where the next
// code starts on a later line and could not continue the statement.
function semicolonEdits(
  text: string,
  statements: StyleSyntax['statements'],
  changedAt: (offset: number) => boolean,
  semicolons: boolean | undefined,
): TextEdit[] {
  if (semicolons === undefined) return [];
  const edits: TextEdit[] = [];
  for (const { end, closesAfter, newLineAfter, nextCharacter } of statements) {
    const hasSemicolon = text[end - 1] === ';';
    if (!changedAt(end - 1) || semicolons === hasSemicolon) continue;
    if (semicolons) {
      edits.push({ start: end, end, text: ';' });
      continue;
    }
    if (!closesAfter && (!newLineAfter || continuationStarts.has(nextCharacter))) continue;
    edits.push({ start: end - 1, end, text: '' });
  }
  return edits;
}

// Swaps the quotes of changed strings that hold no quote, so no escape changes.
function quoteEdits(
  text: string,
  strings: StyleSyntax['strings'],
  changedAt: (offset: number) => boolean,
  quote: string | undefined,
): TextEdit[] {
  if (!quote) return [];
  const edits: TextEdit[] = [];
  for (const { start, end } of strings) {
    const raw = text.slice(start, end);
    const body = raw.slice(1, -1);
    if (raw[0] === quote || !quoteCharacters.includes(raw[0]) || !changedAt(start) || !changedAt(end - 1)) continue;
    if (!quoteCharacters.some((character) => body.includes(character)))
      edits.push({ start, end, text: quote + body + quote });
  }
  return edits;
}

/** A file whose changed rows take its own style. */
interface StyledFile {
  file: string;
  text: string;
  regions: readonly StyleRegion[];
}

// The text with the changed rows of `regions` in the style `syntax` shows the file has, before it is known to parse.
function styledText({ text, regions }: StyledFile, syntax: StyleSyntax): string {
  if (syntax.syntaxErrors) return text;
  const lineStarts = lineStartsOf(text);
  const rows = splitRows(text);
  // The compiler also counts bare CR and Unicode separators. The edit regions count only LF.
  if (syntax.lineCount !== rows.length) return text;
  const regionByRow = new Map<number, StyleRegion>();
  for (const region of regions) for (let row = region.start; row < region.end; row++) regionByRow.set(row, region);
  const withoutReturn = (row: string): string => row.replace(/\r$/, '');
  const changed = (row: number): boolean => {
    const region = regionByRow.get(row);
    if (!region) return false;
    return !region.beforeRows.some((before: string) => withoutReturn(before) === withoutReturn(rows[row]));
  };
  const changedAt = (offset: number): boolean => changed(findLineIndex(lineStarts, offset));
  const style = fileStyle(syntax, text, rows, lineStarts, (row: number) => !regionByRow.has(row));
  const reindentable = (row: number): boolean => changed(row) && !style.insideText.has(row);
  const edits = [
    ...semicolonEdits(text, syntax.statements, changedAt, style.semicolons),
    ...quoteEdits(text, syntax.strings, changedAt, style.quote),
    ...regions.flatMap((region: StyleRegion) =>
      indentationEdits(region, rows, lineStarts, reindentable, style.indentation),
    ),
  ];
  let styled = text;
  for (const edit of edits.sort((left, right) => right.start - left.start || right.end - left.end)) {
    styled = styled.slice(0, edit.start) + edit.text + styled.slice(edit.end);
  }
  return styled;
}

// Each file's text with the changed rows of its `regions` in the file's own style. A row equal to one its
// change replaced is unchanged code and keeps its text. Never adds or removes a row, so row
// ownership still holds. The engine reads every file's syntax in one request, and checks the results in another.
function matchFileStyles(files: readonly StyledFile[]): string[] {
  const styleable = files.filter(({ file, regions }) => scriptFile.test(file) && regions.length);
  const syntaxes = syntaxBatch(
    'fileStyle',
    styleable.map(({ file, text }) => ({ file, text })),
  );
  const styledByFile = new Map<StyledFile, string>();
  for (const [index, styledFile] of styleable.entries()) {
    const syntax = syntaxes[index];
    if (syntax instanceof Error) throw syntax;
    styledByFile.set(styledFile, styledText(styledFile, syntax));
  }
  diagnoseTexts(Array.from(styledByFile, ([{ file }, text]) => ({ file, text })));
  return files.map((styledFile) => {
    const styled = styledByFile.get(styledFile);
    if (styled === undefined || styled === styledFile.text) return styledFile.text;
    return syntaxErrorCount(styledFile.file, styled) ? styledFile.text : styled;
  });
}

export { matchFileStyles };
