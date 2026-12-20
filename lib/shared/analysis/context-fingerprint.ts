// A secondary fingerprint for a flagged line: the names of the declarations around it plus the normalized tokens of
// its whole statement. Unlike the one-line hash it survives the statement being rewrapped over several lines or
// losing a semicolon, and CodeQL-style it reads a wider window than one row. It is only ever a fallback, tried after
// the one-line fingerprint fails to match, so a saved baseline entry or verdict never matches less than before.
import fs from 'node:fs';
import { createRequire } from 'node:module';
import type * as TypeScript from 'typescript';
import type { Node, SourceFile } from 'typescript';
import { createDeclarationPathReader, indexDeclarationPaths } from './declaration-path.js';
import { hashParts } from '../reporting/finding-id-hash.js';

type Compiler = typeof TypeScript;
type ContextFingerprintReader = (absoluteFile: string, line: number | undefined, column?: number) => string | undefined;

const scriptFile = /\.[cm]?[jt]sx?$/i;
const requireModule = createRequire(import.meta.url);
const fingerprintVersion = 'context-v3';

function firstNonBlankOffset(source: SourceFile, line: number): number | undefined {
  const starts = source.getLineStarts();
  if (!Number.isInteger(line) || line < 1 || line > starts.length) return undefined;
  let offset = starts[line - 1];
  while (source.text[offset] === ' ' || source.text[offset] === '\t') offset++;
  return offset;
}

function innermostStatement(compiler: Compiler, source: SourceFile, offset: number): Node | undefined {
  let found: Node | undefined;
  function visit(node: Node): void {
    if (offset < node.getStart(source) || offset >= node.end) return;
    if (compiler.isStatement(node) && !compiler.isBlock(node)) found = node;
    compiler.forEachChild(node, visit);
  }
  compiler.forEachChild(source, visit);
  return found;
}

// Outermost blocks of the statement, whose bodies are elided from the fingerprint: editing a body must not orphan the
// line that opens it, while everything around the blocks (a condition after a callback, an else clause) is kept. A
// block holding the diagnostic itself is kept, so a one-line function cannot hide an edit to the flagged expression.
function blockRanges(
  compiler: Compiler,
  source: SourceFile,
  statement: Node,
  diagnostic: number | undefined,
): Array<[number, number]> {
  const ranges: Array<[number, number]> = [];
  function visit(node: Node): void {
    const holdsDiagnostic = diagnostic !== undefined && diagnostic >= node.getStart(source) && diagnostic < node.end;
    if (compiler.isBlock(node) && !holdsDiagnostic) ranges.push([node.getStart(source), node.end]);
    else compiler.forEachChild(node, visit);
  }
  compiler.forEachChild(statement, visit);
  return ranges;
}

// Where the parser found a regular expression or the rest of a template after a substitution. A bare scanner reads
// these as division and code, which drops the spaces inside them, so a changed literal would still match.
function literalRescans(compiler: Compiler, source: SourceFile, statement: Node) {
  const regularExpressions = new Set<number>();
  const templateContinuations = new Set<number>();
  function visit(node: Node): void {
    if (compiler.isRegularExpressionLiteral(node)) regularExpressions.add(node.getStart(source));
    else if (compiler.isTemplateMiddle(node) || compiler.isTemplateTail(node))
      templateContinuations.add(node.getStart(source));
    compiler.forEachChild(node, visit);
  }
  visit(statement);
  return { regularExpressions, templateContinuations };
}

// The diagnostic's offset in the file, from its 1-based column on the flagged line.
function diagnosticOffset(source: SourceFile, line: number, column: number | undefined): number | undefined {
  if (column === undefined || !Number.isInteger(column) || column < 1) return undefined;
  const starts = source.getLineStarts();
  const lineEnd = starts[line] ?? source.text.length;
  return Math.min(starts[line - 1] + column - 1, lineEnd);
}

const closingTokens: ReadonlySet<string> = new Set([')', ']', '}', '>']);

// A comma before a closing bracket is formatting; every other comma separates operands (`[a, +b]` is not `[a + b]`).
function withoutTrailingCommas(tokens: readonly string[]): string[] {
  return tokens.filter((token, index) => token !== ',' || !closingTokens.has(tokens[index + 1] ?? ''));
}

function statementTokens(
  compiler: Compiler,
  source: SourceFile,
  statement: Node,
  diagnostic: number | undefined,
): string[] {
  const scanner = compiler.createScanner(
    compiler.ScriptTarget.Latest,
    true,
    compiler.LanguageVariant.Standard,
    source.text,
  );
  const blocks = blockRanges(compiler, source, statement, diagnostic);
  const { regularExpressions, templateContinuations } = literalRescans(compiler, source, statement);
  const { SlashToken, SlashEqualsToken, CloseBraceToken } = compiler.SyntaxKind;
  const end = statement.end;
  scanner.setTextPos(statement.getStart(source));
  const tokens: string[] = [];
  for (
    let kind = scanner.scan();
    kind !== compiler.SyntaxKind.EndOfFileToken && scanner.getTokenStart() < end;
    kind = scanner.scan()
  ) {
    const start = scanner.getTokenStart();
    const block = blocks.find(([blockStart, blockEnd]) => start >= blockStart && start < blockEnd);
    if (block) {
      tokens.push('{}');
      scanner.setTextPos(block[1]);
      continue;
    }
    let token: TypeScript.SyntaxKind = kind;
    if ((kind === SlashToken || kind === SlashEqualsToken) && regularExpressions.has(start))
      token = scanner.reScanSlashToken();
    else if (kind === CloseBraceToken && templateContinuations.has(start)) token = scanner.reScanTemplateToken(false);
    // Only the statement's own terminator is optional; a semicolon inside it (a `for` head) is meaningful.
    if (token === compiler.SyntaxKind.SemicolonToken && scanner.getTokenEnd() >= end) continue;
    tokens.push(scanner.getTokenText());
  }
  return withoutTrailingCommas(tokens);
}

interface PlacedLine {
  source: SourceFile;
  statement: Node;
  ordinal: number;
}

function parseSource(compiler: Compiler, absoluteFile: string, text?: string): SourceFile | undefined {
  try {
    const source = compiler.createSourceFile(
      absoluteFile,
      text ?? fs.readFileSync(absoluteFile, 'utf8'),
      compiler.ScriptTarget.Latest,
      true,
    );
    if (!source.parseDiagnostics?.length) return source;
  } catch {
    return undefined;
  }
}

function statementAtLine(compiler: Compiler, source: SourceFile, line: number): Node | undefined {
  const offset = firstNonBlankOffset(source, line);
  return offset === undefined ? undefined : innermostStatement(compiler, source, offset);
}

function fingerprintAt(
  compiler: Compiler,
  { source, statement, ordinal }: PlacedLine,
  line: number,
  column: number | undefined,
  names: readonly string[],
): string {
  const tokens = statementTokens(compiler, source, statement, diagnosticOffset(source, line, column)).join(' ');
  return hashParts([fingerprintVersion, ...names, '\0', tokens, '\0', String(ordinal)]);
}

// Verdicts are matched independently. A second finding in one statement must keep
// the same ordinal as it had when its line was the only request in the report.
function createVerdictContextReader(absoluteFile: string, text: string) {
  if (!scriptFile.test(absoluteFile)) return;
  const compiler: Compiler = requireModule('typescript');
  const source = parseSource(compiler, absoluteFile, text);
  if (!source) return;
  return (line: number, column?: number) => {
    const statement = statementAtLine(compiler, source, line);
    if (!statement) return;
    const names = indexDeclarationPaths(compiler, source, new Set([line])).get(line) ?? [];
    return fingerprintAt(compiler, { source, statement, ordinal: 0 }, line, column, names);
  };
}

// Each requested line's statement and its order among the requested lines of that statement. Requested lines of one
// statement are told apart by their order, not their text: a line break or a rewrap moves the text but keeps which
// flagged line comes first.
function placeLines(compiler: Compiler, absoluteFile: string, lines: ReadonlySet<number>): Map<number, PlacedLine> {
  const placed = new Map<number, PlacedLine>();
  const source = parseSource(compiler, absoluteFile);
  if (!source) return placed;
  const ordinals = new Map<Node, number>();
  for (const line of [...lines].sort((left, right) => left - right)) {
    const statement = statementAtLine(compiler, source, line);
    if (!statement) continue;
    const ordinal = ordinals.get(statement) ?? 0;
    ordinals.set(statement, ordinal + 1);
    placed.set(line, { source, statement, ordinal });
  }
  return placed;
}

/**
 * Builds a reader for the given lines of each file. A line outside any statement, a file that is not
 * JavaScript or TypeScript, and a file with syntax errors have no context fingerprint. The reader takes the
 * diagnostic's column when known, so a block holding the diagnostic is part of the fingerprint.
 */
function createContextFingerprintReader(
  requestedLines: ReadonlyMap<string, ReadonlySet<number>>,
): ContextFingerprintReader {
  const declarationPath = createDeclarationPathReader(requestedLines);
  const compiler: Compiler = requireModule('typescript');
  const placedByFile = new Map<string, Map<number, PlacedLine>>();
  for (const [absoluteFile, lines] of requestedLines) {
    if (scriptFile.test(absoluteFile)) placedByFile.set(absoluteFile, placeLines(compiler, absoluteFile, lines));
  }
  const fingerprints = new Map<string, string>();
  return (absoluteFile, line, column) => {
    const placed = line === undefined ? undefined : placedByFile.get(absoluteFile)?.get(line);
    if (line === undefined || !placed) return undefined;
    const key = [absoluteFile, line, column].join('\0');
    const cached = fingerprints.get(key);
    if (cached !== undefined) return cached;
    const fingerprint = fingerprintAt(compiler, placed, line, column, declarationPath(absoluteFile, line));
    fingerprints.set(key, fingerprint);
    return fingerprint;
  };
}

export { createContextFingerprintReader, createVerdictContextReader };
export type { ContextFingerprintReader };
