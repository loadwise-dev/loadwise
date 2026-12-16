import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { maxComponentSourceBytes } from '../system/component-source.js';

/** Where a compiler diagnostic points: an offset, or a zero-based line and character. */
type DiagnosticPosition = number | { line: number; character: number };

interface LocatedFailure {
  code: number;
  position: DiagnosticPosition;
}

const javaScript = /\.[cm]?jsx?$/i;
// The compiler parses every file as strict code, so it rejects the legacy octal forms a sloppy-mode
// script may use: `0777`, `08`, and octal or `\8` escapes in a string.
const legacyOctalCodes = new Set([1121, 1487, 1488, 1489]);

function readSource(filename: string): string {
  try {
    return fs.readFileSync(filename, 'utf8');
  } catch {
    return '';
  }
}

// Clamped to the line, since a position from another compiler may count characters differently.
function offsetOf(source: ts.SourceFile, { line, character }: { line: number; character: number }): number {
  const lineStarts = source.getLineStarts();
  const lineEnd = lineStarts[line + 1] ?? source.text.length;
  return Math.min((lineStarts[line] ?? source.text.length) + character, lineEnd);
}

function isJSDocNode(node: ts.Node): boolean {
  return node.kind >= ts.SyntaxKind.FirstJSDocNode && node.kind <= ts.SyntaxKind.LastJSDocNode;
}

// The nodes and tokens that hold `offset`, outermost first. A JSDoc comment ends the walk.
function ancestorsAt(source: ts.SourceFile, offset: number): ts.Node[] {
  const ancestors: ts.Node[] = [];
  let node: ts.Node | undefined = source;
  while (node) {
    ancestors.push(node);
    if (isJSDocNode(node)) break;
    node = node
      .getChildren(source)
      .find((child) => child.pos <= offset && (offset < child.end || child.kind === ts.SyntaxKind.EndOfFileToken));
  }
  return ancestors;
}

function insideComment(source: ts.SourceFile, token: ts.Node, offset: number): boolean {
  if (isJSDocNode(token)) return true;
  if (offset >= token.getStart(source)) return false;
  const comments = ts.getLeadingCommentRanges(source.text, token.pos) ?? [];
  return comments.some(({ pos, end }) => pos <= offset && offset < end);
}

function hasUseStrictDirective(statements: readonly ts.Statement[]): boolean {
  for (const statement of statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isStringLiteral(statement.expression)) return false;
    if (statement.expression.text === 'use strict') return true;
  }
  return false;
}

function entersStrictCode(node: ts.Node): boolean {
  if (ts.isClassLike(node)) return true;
  if (ts.isSourceFile(node)) return hasUseStrictDirective(node.statements);
  return ts.isBlock(node) && ts.isFunctionLike(node.parent) && hasUseStrictDirective(node.statements);
}

function nearestPackageIsModule(filename: string): boolean {
  let folder = path.dirname(path.resolve(filename));
  for (;;) {
    const manifest = path.join(folder, 'package.json');
    if (fs.existsSync(manifest)) {
      try {
        const manifestFields: { type?: unknown } | null = JSON.parse(readSource(manifest));
        return manifestFields?.type === 'module';
      } catch {
        return false;
      }
    }
    const parent = path.dirname(folder);
    if (parent === folder) return false;
    folder = parent;
  }
}

// Node runs `.cjs` files, and `.js` files outside a `"type": "module"` package that have no
// `import` or `export`, as scripts; everything else is an ES module, which is always strict.
function isModuleCode(filename: string, source: ts.SourceFile): boolean {
  if (/\.cjs$/i.test(filename)) return false;
  if (/\.mjs$/i.test(filename)) return true;
  return ts.isExternalModule(source) || nearestPackageIsModule(filename);
}

/**
 * The syntax diagnostics that still mean a JavaScript file is invalid. The others are a malformed type
 * inside a JSDoc comment, which the native compiler reports as a syntax error, and a legacy octal form
 * in sloppy-mode code, which the compiler rejects because it treats every file as strict.
 * Other files keep every diagnostic.
 */
function remainingSyntaxFailures<Failure>(
  filename: string,
  failures: readonly Failure[],
  locate: (failure: Failure) => LocatedFailure,
  text?: string,
): Failure[] {
  if (!failures.length || !javaScript.test(filename)) return [...failures];
  const source = ts.createSourceFile(filename, text ?? readSource(filename), ts.ScriptTarget.Latest, true);
  let moduleCode: boolean | undefined;
  return failures.filter((failure) => {
    const { code, position } = locate(failure);
    const offset = typeof position === 'number' ? position : offsetOf(source, position);
    const ancestors = ancestorsAt(source, offset);
    const token = ancestors[ancestors.length - 1];
    if (insideComment(source, token, offset)) return false;
    if (!legacyOctalCodes.has(code) || !(ts.isStringLiteral(token) || ts.isNumericLiteral(token))) return true;
    moduleCode ??= isModuleCode(filename, source);
    return moduleCode || ancestors.some(entersStrictCode);
  });
}

function locateDiagnostic({ code, start }: ts.Diagnostic): LocatedFailure {
  return { code, position: start ?? 0 };
}

const expectedToken = 1005;
const matchingDelimiter = 1007;

// In a shorthand binding such as { return }, TypeScript recovers a property
// with an empty local name and only reports a missing colon at the next token.
function missingBindingAlias(source: ts.SourceFile, start: number): boolean {
  if (source.text[start] !== '}' && source.text[start] !== ',') return false;
  let previous = start - 1;
  while (previous >= 0 && /\s/.test(source.text[previous])) previous--;
  if (previous < 0) return false;
  const element = ancestorsAt(source, previous).findLast((node) => ts.isBindingElement(node));
  if (!element?.propertyName || !ts.isIdentifier(element.propertyName) || element.name.pos !== element.name.end)
    return false;
  const keyword = ts.identifierToKeywordKind(element.propertyName);
  return (
    keyword !== undefined && keyword >= ts.SyntaxKind.FirstReservedWord && keyword <= ts.SyntaxKind.LastReservedWord
  );
}

function syntaxFailureMessage(
  source: ts.SourceFile,
  diagnostic: ts.Diagnostic,
  reason = `${ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n')} (TS${diagnostic.code})`,
): string {
  const opener = diagnostic.relatedInformation?.find((info) => info.code === matchingDelimiter && info.file === source);
  if (opener?.start !== undefined) {
    const { line, character } = source.getLineAndCharacterOfPosition(opener.start);
    return `${reason} Check the opening delimiter at ${line + 1}:${character + 1}.`;
  }
  if (
    diagnostic.code === expectedToken &&
    diagnostic.start !== undefined &&
    missingBindingAlias(source, diagnostic.start)
  )
    return reason + ' Bind the reserved property name to a different local name using a colon.';
  return reason;
}

// Native diagnostics use their own node and token kinds. Keep the native wording
// and append hints only when the bundled parser agrees on the error and location.
function nativeSyntaxFailureMessage(
  source: ts.SourceFile,
  diagnostic: { code: number; startPosition: ts.LineAndCharacter },
  formatted: string,
): string {
  if (diagnostic.code !== expectedToken || Buffer.byteLength(source.text) > maxComponentSourceBytes) return formatted;
  const parsed = ts.createSourceFile(source.fileName, source.text, ts.ScriptTarget.Latest, true);
  const match = parsed.parseDiagnostics?.find(({ code, start }) => {
    if (code !== diagnostic.code || start === undefined) return false;
    const { line, character } = parsed.getLineAndCharacterOfPosition(start);
    return line === diagnostic.startPosition.line && character === diagnostic.startPosition.character;
  });
  return match ? syntaxFailureMessage(parsed, match, formatted) : formatted;
}

export { locateDiagnostic, nativeSyntaxFailureMessage, remainingSyntaxFailures, syntaxFailureMessage };
