// The text of a source file as the language server sees it: the editor's open buffer when there is
// one, otherwise the file on disk. Diagnostics, hovers and fixes all read files through this shape.
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import { sourceHash } from '../shared/fix/fix-source-snapshot.js';
import path from 'node:path';
import type { Position, Range } from 'vscode-languageserver';
import type { SourceDocument } from './types/source-document.js';

export interface EditorDocument extends SourceDocument {
  filename: string;
  /** The open buffer's version, or null for text read from disk. */
  version: number | null;
  eol: '\n' | '\r\n';
  getText(): string;
}

interface DocumentOptions {
  languageId?: string;
  version?: number | null;
  isDirty?: boolean;
}

const languageBySuffix: Readonly<Record<string, string>> = {
  ts: 'typescript',
  mts: 'typescript',
  cts: 'typescript',
  tsx: 'typescriptreact',
  js: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  jsx: 'javascriptreact',
  py: 'python',
  go: 'go',
  java: 'java',
  cs: 'csharp',
  rs: 'rust',
  rb: 'ruby',
  php: 'php',
  kt: 'kotlin',
  kts: 'kotlin',
  c: 'c',
  h: 'c',
  cc: 'cpp',
  cpp: 'cpp',
  cxx: 'cpp',
  hpp: 'cpp',
  hh: 'cpp',
  hxx: 'cpp',
  sql: 'sql',
  json: 'json',
  prisma: 'prisma',
  html: 'html',
  htm: 'html',
  astro: 'astro',
  yaml: 'yaml',
  yml: 'yaml',
  dockerfile: 'dockerfile',
  vue: 'vue',
  svelte: 'svelte',
};

// VS Code's default word definition, so a diagnostic covers the same token in every editor.
const wordSeparators = new Set('`~!@#$%^&*()-=+[{]}\\|;:\'",.<>/?');

function isAsciiDigit(code: number): boolean {
  return code >= 48 && code <= 57;
}

function isAsciiWord(code: number): boolean {
  return isAsciiDigit(code) || (code >= 65 && code <= 90) || (code >= 97 && code <= 122) || code === 95;
}

function isWordCharacter(text: string, index: number): boolean {
  const ch = text[index];
  return !wordSeparators.has(ch) && !/\s/.test(ch);
}

function matchNumberToken(text: string, start: number): number | undefined {
  let cursor = start;
  if (text[cursor] === '-') cursor++;
  while (cursor < text.length && isAsciiDigit(text.charCodeAt(cursor))) cursor++;
  if (text[cursor] !== '.') return undefined;
  cursor++;
  const fractionStart = cursor;
  while (cursor < text.length && isAsciiDigit(text.charCodeAt(cursor))) cursor++;
  if (cursor === fractionStart) return undefined;
  while (cursor < text.length && isAsciiWord(text.charCodeAt(cursor))) cursor++;
  return cursor;
}

function languageIdOf(filename: string): string {
  if (/^dockerfile(?:\.|$)/i.test(path.basename(filename))) return 'dockerfile';
  return languageBySuffix[path.extname(filename).slice(1).toLowerCase()] ?? 'plaintext';
}

function createEditorDocument(
  filename: string,
  text: string,
  { languageId = languageIdOf(filename), version = null, isDirty = false }: DocumentOptions = {},
): EditorDocument {
  const lines = text.split(/\r?\n/);
  return {
    filename,
    languageId: languageId === 'cs' ? 'csharp' : languageId,
    version,
    isDirty,
    eol: text.includes('\r\n') ? '\r\n' : '\n',
    lineCount: lines.length,
    lineAt: (line) => ({ text: lines[line] ?? '' }),
    getText: () => text,
  };
}

const documentHashes = new WeakMap<EditorDocument, string>();

// The server reuses each immutable document snapshot across all findings for its version.
function documentHash(document: EditorDocument): string | undefined {
  const previous = documentHashes.get(document);
  if (previous !== undefined) return previous;
  const hash = sourceHash([document.getText()]);
  if (hash !== undefined) documentHashes.set(document, hash);
  return hash;
}

function lineText(document: EditorDocument, index: number): string {
  const text = document.lineAt(index).text;
  return index === 0 ? text.replace(/^\uFEFF/, '') : text;
}

/** Only unchanged lines can receive edits. A single replaced line can still show its diagnostic. */
function alignEditorLines(saved: EditorDocument, live: EditorDocument) {
  let prefix = 0;
  let savedEnd = saved.lineCount;
  let liveEnd = live.lineCount;
  while (prefix < savedEnd && prefix < liveEnd && lineText(saved, prefix) === lineText(live, prefix)) prefix++;
  while (savedEnd > 0 && liveEnd > 0 && lineText(saved, savedEnd - 1) === lineText(live, liveEnd - 1)) {
    savedEnd--;
    liveEnd--;
  }
  // At an insertion or deletion, either alignment could own the overlapping rows.
  const overlap = saved.lineCount === live.lineCount ? 0 : Math.max(0, prefix - Math.min(savedEnd, liveEnd));
  prefix -= overlap;
  savedEnd += overlap;
  liveEnd += overlap;
  const replacedLine = savedEnd === prefix + 1 && liveEnd === prefix + 1 ? savedEnd : undefined;
  let changedText: Set<string> | undefined;
  function unchangedLine(line: number): number | undefined {
    if (line < 1 || line > saved.lineCount || (line > prefix && line <= savedEnd)) return;
    // A copy added or removed in the changed block can impersonate either unchanged edge.
    if (!changedText) {
      changedText = new Set<string>();
      for (let i = prefix; i < liveEnd; i++) changedText.add(lineText(live, i));
      for (let i = prefix; i < savedEnd; i++) changedText.add(lineText(saved, i));
    }
    if (changedText.has(lineText(saved, line - 1))) return;
    return line <= prefix ? line : line + liveEnd - savedEnd;
  }
  return { source: saved, replacedLine, unchangedLine };
}

const maxEditorDocumentBytes = 4 * 1024 * 1024;
function readDiskDocument(filename: string, maxBytes = maxEditorDocumentBytes): EditorDocument | undefined {
  try {
    const text = readBoundedFixText(filename, maxBytes);
    if (text === undefined) return;
    // VS Code keeps the UTF-8 signature outside its text model and LSP character offsets.
    return createEditorDocument(filename, text.replace(/^\uFEFF/, ''));
  } catch {
    // A file deleted since the scan has no text; its findings disappear on the next scan.
    return undefined;
  }
}

function clampPosition(document: EditorDocument, position: Position): Position {
  if (position.line < 0) return { line: 0, character: 0 };
  if (position.line >= document.lineCount) {
    const lastLine = document.lineCount - 1;
    return { line: lastLine, character: document.lineAt(lastLine).text.length };
  }
  const length = document.lineAt(position.line).text.length;
  return { line: position.line, character: Math.max(0, Math.min(position.character, length)) };
}

function validateRange(document: EditorDocument, range: Range): Range {
  return { start: clampPosition(document, range.start), end: clampPosition(document, range.end) };
}

function wordRangeAt(document: EditorDocument, position: Position): Range | undefined {
  if (position.line < 0 || position.line >= document.lineCount) return;
  const text = document.lineAt(position.line).text;
  if (position.character < 0 || position.character > text.length) return;
  // A decimal can span a dot or start with a minus. Other separators let us skip earlier tokens.
  let index = position.character;
  while (index > 0 && (text[index - 1] === '-' || text[index - 1] === '.' || isWordCharacter(text, index - 1))) index--;
  while (index < text.length && index <= position.character) {
    let end = matchNumberToken(text, index);
    if (end === undefined && isWordCharacter(text, index)) {
      end = index + 1;
      while (end < text.length && isWordCharacter(text, end)) end++;
    }
    if (end === undefined) {
      index++;
      continue;
    }
    if (index <= position.character && position.character <= end) {
      return { start: { line: position.line, character: index }, end: { line: position.line, character: end } };
    }
    index = end;
  }
}

function samePosition(left: Position, right: Position): boolean {
  return left.line === right.line && left.character === right.character;
}

function comparePositions(left: Position, right: Position): number {
  return left.line - right.line || left.character - right.character;
}

function rangeContains(range: Range, position: Position): boolean {
  return comparePositions(range.start, position) <= 0 && comparePositions(position, range.end) <= 0;
}

/** Where a finding is, once it is known to point at a real line and column. */
export interface LocatedSite {
  file: string;
  line: number;
  column: number;
}

/** Whether `site` is a valid 1-based file/line/column location. */
function isLocatedSite(site: unknown): site is LocatedSite {
  if (typeof site !== 'object' || site === null) return false;
  if (!('file' in site) || !('line' in site) || !('column' in site)) return false;
  return (
    typeof site.file === 'string' &&
    site.file !== '' &&
    !site.file.includes('\0') &&
    typeof site.line === 'number' &&
    Number.isSafeInteger(site.line) &&
    site.line >= 1 &&
    typeof site.column === 'number' &&
    Number.isSafeInteger(site.column) &&
    site.column >= 1
  );
}

export {
  alignEditorLines,
  createEditorDocument,
  documentHash,
  isLocatedSite,
  rangeContains,
  readDiskDocument,
  samePosition,
  validateRange,
  wordRangeAt,
};
