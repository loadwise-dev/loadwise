import type { SourceFile } from 'typescript';
import ts from 'typescript';
import { walkNodes } from './walk.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

// Third-party code and sample material that the project does not own, so its style is not the
// project's to fix.
const VENDORED_OR_SAMPLE_PATH =
  /(?:(?:^|\/)(?:assets|__fixtures__|__testfixtures__|fixtures?|docs?|documentation|examples?|\.github)\/)|(?:\.(?:input|output)\.[cm]?[jt]sx?$)/i;
const VENDORED_PATH = /(?:^|\/)(?:vendors?|third[-_]party)\//i;
const LARGE_FILE_CHARACTERS = 200_000;
const LARGE_LICENSED_FILE_CHARACTERS = 50_000;
const LICENSE_HEADER_CHARACTERS = 2048;
const LIBRARY_LICENSE_MARKER = /@license|@preserve/;
const ESLINT_DIRECTIVE = /^\s*(eslint|oxlint)-(disable-next-line|disable-line|disable|enable)\b(.*)$/s;

const NO_CONSOLE_RULES = ['no-console'];
const NO_UNUSED_RULES = [
  'no-unused-vars',
  '@typescript-eslint/no-unused-vars',
  'unused-imports/no-unused-imports',
  'unused-imports/no-unused-vars',
];

function isVendoredOrSamplePath(file: string): boolean {
  return isVendoredSourcePath(file) || VENDORED_OR_SAMPLE_PATH.test(normalizeSlashes(file));
}

export function isVendoredSourcePath(file: string): boolean {
  return VENDORED_PATH.test(normalizeSlashes(file));
}

// A bundled third-party library is not minified, so its size and license banner give it away.
function isBundledLibrary(sourceFile: SourceFile): boolean {
  const { text } = sourceFile;
  if (text.length > LARGE_FILE_CHARACTERS) return true;
  return (
    text.length > LARGE_LICENSED_FILE_CHARACTERS &&
    LIBRARY_LICENSE_MARKER.test(text.slice(0, LICENSE_HEADER_CHARACTERS))
  );
}

export function isAttributedBundle(source: SourceFile, file: string): boolean {
  if (!/\.[cm]?js$/i.test(file) || source.text.length <= LARGE_LICENSED_FILE_CHARACTERS) return false;
  const normalized = normalizeSlashes(file);
  if (!/(?:^|\/)(?:assets|debug|dist|vendor)\//i.test(normalized)) return false;
  const header = source.text.slice(0, LICENSE_HEADER_CHARACTERS);
  const banner = ts
    .getLeadingCommentRanges(header, 0)
    ?.find((range) => range.kind === ts.SyntaxKind.MultiLineCommentTrivia);
  if (!banner) return false;
  const notice = header.slice(banner.pos, banner.end);
  if (LIBRARY_LICENSE_MARKER.test(notice) && /@link\s+https?:\/\//.test(notice))
    return (
      /\bcopyright\b/i.test(notice) &&
      /\bv?\d+\.\d+\.\d+\b/.test(notice) &&
      header.includes('module.exports') &&
      header.includes('define.amd')
    );
  return (
    /(?:^|\/)assets\//i.test(normalized) &&
    /@author\b[^\n]*https?:\/\//.test(notice) &&
    /\b(?:REVISION|VERSION)\s*:\s*['"]\d/.test(header)
  );
}

export function commentRangesOf(sourceFile: SourceFile): ts.CommentRange[] {
  const seenPositions = new Set<number>();
  const ranges = new Map<number, ts.CommentRange>();
  function collectAt(position: number): void {
    if (seenPositions.has(position)) return;
    seenPositions.add(position);
    // A directive after code on the same line (`setup(); // @ts-ignore`) is a trailing comment of the previous token.
    const found = [
      ...(ts.getLeadingCommentRanges(sourceFile.text, position) ?? []),
      ...(ts.getTrailingCommentRanges(sourceFile.text, position) ?? []),
    ];
    for (const range of found) ranges.set(range.pos, range);
  }
  walkNodes(sourceFile, (node) => {
    collectAt(node.pos);
    // A block's closing brace has no child node whose position would expose the last statement's trivia.
    if (ts.isStatement(node)) collectAt(node.end);
  });
  return [...ranges.values()].sort((left, right) => left.pos - right.pos);
}

function directiveCovers(ruleList: string, rules: readonly string[]): boolean {
  const listed = ruleList
    .split('--')[0]
    .split(',')
    .map((rule) => rule.trim())
    .filter(Boolean);
  return listed.length === 0 || listed.some((rule) => rules.includes(rule));
}

/**
 * Lines (1-based) on which ESLint directives switch off any of `rules`. A bare `eslint-disable`
 * covers every rule, and a block disable lasts until a matching `eslint-enable`.
 */
function eslintDisabledLines(
  sourceFile: SourceFile,
  rules: readonly string[],
  includeOxlint = false,
): (line: number) => boolean {
  const { text } = sourceFile;
  if (!text.includes('eslint-') && !(includeOxlint && text.includes('oxlint-'))) return () => false;
  const singleLines = new Set<number>();
  const ranges: { start: number; end: number }[] = [];
  let openStart: number | undefined;
  const closeOpenRange = (end: number): void => {
    if (openStart !== undefined) ranges.push({ start: openStart, end });
    openStart = undefined;
  };
  for (const comment of commentRangesOf(sourceFile)) {
    const end = comment.kind === ts.SyntaxKind.MultiLineCommentTrivia ? comment.end - 2 : comment.end;
    const match = ESLINT_DIRECTIVE.exec(text.slice(comment.pos + 2, end));
    if (!match || (!includeOxlint && match[1] === 'oxlint')) continue;
    const [, , kind, ruleList] = match;
    if (
      match[1] === 'eslint' &&
      comment.kind === ts.SyntaxKind.SingleLineCommentTrivia &&
      (kind === 'disable' || kind === 'enable')
    )
      continue;
    if (!directiveCovers(ruleList, rules)) continue;
    const line =
      sourceFile.getLineAndCharacterOfPosition(kind === 'disable-next-line' ? comment.end : comment.pos).line + 1;
    if (kind === 'disable-next-line') singleLines.add(line + 1);
    else if (kind === 'disable-line') singleLines.add(line);
    else if (kind === 'disable') openStart ??= line;
    else closeOpenRange(line);
  }
  closeOpenRange(Number.POSITIVE_INFINITY);
  return (line) => singleLines.has(line) || ranges.some((range) => range.start <= line && line <= range.end);
}

export { NO_CONSOLE_RULES, NO_UNUSED_RULES, eslintDisabledLines, isBundledLibrary, isVendoredOrSamplePath };
