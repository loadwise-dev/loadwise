import * as ts from 'typescript';

import type { TextEdit } from '../types.js';

export interface ImportEdit {
  moduleSpecifier: string;
  named?: readonly string[];
  defaultName?: string;
  namespaceName?: string;
  isTypeOnly?: boolean;
}

interface ParsedImportLine {
  moduleSpecifier: string;
  named: string[];
  defaultName?: string;
  namespaceName?: string;
  isTypeOnly: boolean;
}

function parseImportStatement(statement: ts.ImportDeclaration): ParsedImportLine | undefined {
  if (!ts.isStringLiteral(statement.moduleSpecifier)) return;
  const moduleSpecifier = statement.moduleSpecifier.text;
  const clause = statement.importClause;
  // Leave declarations with attributes, comments, or a nonstandard phase intact. Only declarations represented losslessly
  // below may be formatted again.
  if (!clause || statement.attributes || statement.modifiers?.length || /\/[/*]/.test(statement.getText())) return;
  if (clause.phaseModifier !== undefined && clause.phaseModifier !== ts.SyntaxKind.TypeKeyword) return;
  const isTypeOnly = Boolean(clause.isTypeOnly);
  const defaultName = clause.name?.text;
  const named: string[] = [];
  let namespaceName: string | undefined;
  if (clause.namedBindings) {
    if (ts.isNamespaceImport(clause.namedBindings)) {
      namespaceName = clause.namedBindings.name.text;
    } else if (ts.isNamedImports(clause.namedBindings)) {
      for (const element of clause.namedBindings.elements) {
        const imported = element.propertyName
          ? `${element.propertyName.getText()} as ${element.name.text}`
          : element.name.text;
        named.push((element.isTypeOnly ? 'type ' : '') + imported);
      }
    }
  }
  return { moduleSpecifier, named, defaultName, namespaceName, isTypeOnly };
}

function formatImport(entry: ParsedImportLine): string {
  const prefix = entry.isTypeOnly ? 'import type ' : 'import ';
  const literal = /^[\w@./#:-]+$/.test(entry.moduleSpecifier)
    ? `'${entry.moduleSpecifier}'`
    : JSON.stringify(entry.moduleSpecifier);
  const parts: string[] = [];
  if (entry.defaultName) parts.push(entry.defaultName);
  if (entry.namespaceName) parts.push(`* as ${entry.namespaceName}`);
  if (entry.named.length) parts.push(`{ ${[...new Set(entry.named)].join(', ')} }`);
  if (!parts.length) return `${prefix}${literal};`;
  return `${prefix}${parts.join(', ')} from ${literal};`;
}

function acceptsImportEdit(target: ParsedImportLine, edit: ImportEdit): boolean {
  if (target.moduleSpecifier !== edit.moduleSpecifier || target.isTypeOnly !== Boolean(edit.isTypeOnly)) return false;
  if (target.defaultName && edit.defaultName && target.defaultName !== edit.defaultName) return false;
  if (target.namespaceName && edit.namespaceName && target.namespaceName !== edit.namespaceName) return false;
  const hasNamed = target.named.length || edit.named?.length;
  const hasNamespace = target.namespaceName || edit.namespaceName;
  if (hasNamed && hasNamespace) return false;
  return !(target.isTypeOnly && (target.defaultName || edit.defaultName) && (hasNamed || hasNamespace));
}

function mergeEditIntoParsed(target: ParsedImportLine, edit: ImportEdit): void {
  if (edit.defaultName && !target.defaultName) target.defaultName = edit.defaultName;
  if (edit.namespaceName && !target.namespaceName) target.namespaceName = edit.namespaceName;
  if (edit.named?.length) target.named.push(...edit.named);
}

// A comment after a statement on its line, such as a lint directive, belongs to it: insert after the comment.
export function endOfLineComments(text: string, statementEnd: number): number {
  return ts.getTrailingCommentRanges(text, statementEnd)?.at(-1)?.end ?? statementEnd;
}

export function newImportInsertion(
  text: string,
  source: ts.SourceFile,
  existingImports: readonly ts.Statement[],
  lines: readonly string[],
): TextEdit {
  const lineBreak = text.includes('\r\n') ? '\r\n' : '\n';
  const joined = lines.join(lineBreak);
  if (existingImports.length) {
    const end = endOfLineComments(text, existingImports[existingImports.length - 1].end);
    return { start: end, end, text: lineBreak + joined };
  }
  let lastDirective: ts.ExpressionStatement | undefined;
  for (const stmt of source.statements) {
    if (!ts.isExpressionStatement(stmt) || !ts.isStringLiteralLike(stmt.expression)) break;
    lastDirective = stmt;
  }
  if (lastDirective) {
    const end = endOfLineComments(text, lastDirective.end);
    return { start: end, end, text: lineBreak + joined };
  }
  const start = /^(?:\uFEFF)?(?:#![^\r\n]*(?:\r\n|\n|\r))?/.exec(text)?.[0].length ?? 0;
  return { start, end: start, text: joined + lineBreak };
}

export function importTextEdits(text: string, edits: readonly ImportEdit[], fileName: string): TextEdit[] {
  if (!edits.length) return [];
  const source = ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest, true);
  const existingImports = source.statements.filter(ts.isImportDeclaration);
  const matchedReplacements = new Map<ts.ImportDeclaration, ParsedImportLine>();
  const parsedImports = existingImports.map((declaration) => ({
    declaration,
    parsed: parseImportStatement(declaration),
  }));
  const newImports: ParsedImportLine[] = [];

  for (const edit of edits) {
    const match = parsedImports.find(({ parsed }) => parsed && acceptsImportEdit(parsed, edit));
    if (match?.parsed) {
      mergeEditIntoParsed(match.parsed, edit);
      matchedReplacements.set(match.declaration, match.parsed);
      continue;
    }
    // Import attributes affect module loading. A plain requested import cannot safely inherit or omit them.
    if (
      existingImports.some(
        (declaration) =>
          declaration.attributes &&
          ts.isStringLiteral(declaration.moduleSpecifier) &&
          declaration.moduleSpecifier.text === edit.moduleSpecifier,
      )
    )
      throw new Error(
        `Cannot combine a generated import with import attributes for ${edit.moduleSpecifier}. No fixes applied.`,
      );
    let current = newImports.find((entry) => acceptsImportEdit(entry, edit));
    if (!current) {
      current = { moduleSpecifier: edit.moduleSpecifier, named: [], isTypeOnly: Boolean(edit.isTypeOnly) };
      newImports.push(current);
    }
    mergeEditIntoParsed(current, edit);
  }

  const textEdits = [...matchedReplacements.entries()].map(([decl, parsed]) => ({
    start: decl.getStart(source),
    end: decl.getEnd(),
    text: formatImport(parsed),
  }));
  if (newImports.length) {
    textEdits.push(newImportInsertion(text, source, existingImports, newImports.map(formatImport)));
  }
  return textEdits.filter((edit) => text.slice(edit.start, edit.end) !== edit.text);
}

export function parsePureImportBlock(text: string): ImportEdit[] | undefined {
  const trimmed = text.trim();
  if (!trimmed) return undefined;
  const source = ts.createSourceFile('import-edit.ts', trimmed, ts.ScriptTarget.Latest, true);
  if (source.parseDiagnostics?.length || !source.statements.length) return undefined;
  const edits: ImportEdit[] = [];
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement)) return undefined;
    const parsed = parseImportStatement(statement);
    if (!parsed) return undefined;
    edits.push(parsed);
  }
  return edits;
}
