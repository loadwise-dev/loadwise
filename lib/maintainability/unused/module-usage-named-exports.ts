import ts from 'typescript';
import type {
  ExportDeclaration,
  ExportSpecifier,
  Expression,
  Identifier,
  SourceFile,
  Statement,
  StringLiteralLike,
} from 'typescript';
import type { FixChange } from '../../shared/types.js';
import type { FixableFinding } from '../../shared/types/fix-run.js';
import { hasModifier } from '../quality/modifiers.js';
import type { ExportedName, NamedExportListEntry } from '../types/module-usage.js';
import { bindingNames, isLoaderShadowed } from './module-usage-dynamic.js';

type NamedExportList = ExportDeclaration & { exportClause: ts.NamedExports };

interface NamedExports {
  lists: NamedExportList[];
  names: Set<string>;
}

function isModuleExports(node: Expression): boolean {
  return (
    ts.isPropertyAccessExpression(node) &&
    node.name.text === 'exports' &&
    ts.isIdentifier(node.expression) &&
    node.expression.text === 'module' &&
    !isLoaderShadowed(node.expression)
  );
}

// Keep dynamic exports opaque. A default import of a CommonJS module receives the whole object.
export function commonJsExportNames(statement: Statement): (Identifier | StringLiteralLike)[] {
  if (!ts.isExpressionStatement(statement) || !ts.isBinaryExpression(statement.expression)) return [];
  const { left, right, operatorToken } = statement.expression;
  if (operatorToken.kind !== ts.SyntaxKind.EqualsToken || !ts.isPropertyAccessExpression(left)) return [];
  if (isModuleExports(left) && ts.isObjectLiteralExpression(right)) {
    return right.properties.flatMap(({ name }) =>
      name && (ts.isIdentifier(name) || ts.isStringLiteral(name)) ? [name] : [],
    );
  }
  const receiver = left.expression;
  const namedExports = ts.isIdentifier(receiver) && receiver.text === 'exports' && !isLoaderShadowed(receiver);
  return (namedExports || isModuleExports(receiver)) && ts.isIdentifier(left.name) ? [left.name] : [];
}

function isLocalNamedExportList(statement: Statement): statement is NamedExportList {
  if (!ts.isExportDeclaration(statement) || statement.moduleSpecifier || statement.isTypeOnly) return false;
  const clause = statement.exportClause;
  return Boolean(clause && ts.isNamedExports(clause) && clause.elements.length >= 2);
}

// Exporting an imported value can keep that import alive in TypeScript's output.
function localRuntimeBindingNames(statement: Statement): string[] {
  if (hasModifier(statement, ts.SyntaxKind.DeclareKeyword)) return [];
  if (ts.isVariableStatement(statement))
    return statement.declarationList.declarations.flatMap(({ name }) =>
      bindingNames(name).map((binding) => binding.text),
    );
  if (!ts.isClassDeclaration(statement) && !(ts.isFunctionDeclaration(statement) && statement.body)) return [];
  return statement.name ? [statement.name.text] : [];
}

function canRemoveEntry({ name, propertyName, isTypeOnly }: ExportSpecifier): boolean {
  return !propertyName && !isTypeOnly && ts.isIdentifier(name);
}

export function recordLocalNamedExports(
  statements: readonly Statement[],
  declarationByLocal: Map<string, { name: string; statement: Statement }>,
): NamedExports {
  const lists = statements.filter(isLocalNamedExportList);
  const names = new Set<string>();
  if (!lists.length) return { lists, names };
  const runtimeBindings = new Set(statements.flatMap(localRuntimeBindingNames));
  for (const statement of lists) {
    for (const entry of statement.exportClause.elements) {
      const { text } = entry.name;
      if (!canRemoveEntry(entry) || !runtimeBindings.has(text) || declarationByLocal.has(text)) continue;
      declarationByLocal.set(text, { name: text, statement });
      names.add(text);
    }
  }
  return { lists, names };
}

function removeEntry(
  sourceFile: SourceFile,
  elements: readonly ExportSpecifier[],
  index: number,
): Pick<FixChange, 'line' | 'before' | 'after'> | undefined {
  const entry = elements[index];
  const next = elements[index + 1];
  const start = next ? entry.getStart(sourceFile) : elements[index - 1].end;
  const end = next ? next.getStart(sourceFile) : entry.end;
  const separator = next
    ? sourceFile.text.slice(entry.end, end)
    : sourceFile.text.slice(start, entry.getStart(sourceFile));
  if (!/^\s*,\s*$/.test(separator)) return undefined;
  const { line } = sourceFile.getLineAndCharacterOfPosition(start);
  if (sourceFile.getLineAndCharacterOfPosition(end).line !== line) return undefined;
  const lineStart = sourceFile.getPositionOfLineAndCharacter(line, 0);
  const nextLine = sourceFile.getLineStarts()[line + 1] ?? sourceFile.text.length;
  const before = sourceFile.text.slice(lineStart, nextLine).replace(/\r?\n$|\r$/, '');
  return { line: line + 1, before, after: before.slice(0, start - lineStart) + before.slice(end - lineStart) };
}

export function recordLocalNamedExportFixes(
  sourceFile: SourceFile,
  file: string,
  { lists, names }: NamedExports,
  usedInModule: ReadonlySet<string>,
  exports: ExportedName[],
): void {
  // Removing names leaves the export declaration in place as a module marker.
  for (const {
    exportClause: { elements },
  } of lists) {
    for (const [index, entry] of elements.entries()) {
      if (!canRemoveEntry(entry) || !names.has(entry.name.text) || !usedInModule.has(entry.name.text)) continue;
      const edit = removeEntry(sourceFile, elements, index);
      const exported = exports.find(({ name }) => name === entry.name.text);
      if (!edit || !exported) continue;
      exported.runtime = true;
      exported.makePrivate = { file, ...edit };
      const namedList = listEntry(sourceFile, elements, index, edit.line);
      if (namedList) exported.namedList = namedList;
    }
  }
}

export function isExplicitExportRemoval({ ruleId, fix }: FixableFinding): boolean {
  return ruleId === 'unused-export' && Boolean(fix.requiresExplicitSelection);
}

// Interactive approvals arrive after the scan, sometimes across a process boundary. Match
// each approved edit to a single list entry before combining any removals.
export async function combineApprovedBindings(approved: readonly FixableFinding[]): Promise<void> {
  const groups = new Map<string, { ruleId: string; changes: FixChange[] }>();
  for (const finding of approved) {
    const { ruleId } = finding;
    if (ruleId !== 'unused-import' && !isExplicitExportRemoval(finding)) continue;
    if (finding.fix.changes.length !== 1) continue;
    const [change] = finding.fix.changes;
    const key = JSON.stringify([ruleId, change.file, change.line, change.before]);
    const group = groups.get(key) ?? { ruleId, changes: [] };
    group.changes.push(change);
    groups.set(key, group);
  }
  for (const { ruleId, changes: group } of groups.values()) {
    if (group.length < 2) continue;
    if (ruleId === 'unused-import') {
      const { combineImportRemovals } = await import('../site-fixes/unused-bindings.js');
      combineImportRemovals(group);
      continue;
    }
    const { before } = group[0];
    const source = ts.createSourceFile('exports.ts', before, ts.ScriptTarget.Latest, true);
    const lists = source.statements.filter(isLocalNamedExportList);
    if (lists.length !== 1) continue;
    const { elements } = lists[0].exportClause;
    const list = listEntry(source, elements, 0, 1);
    if (!list) continue;
    const edits = new Set(group.map((change) => change.after));
    const removed = new Set<number>();
    for (const [index, element] of elements.entries()) {
      const edit = canRemoveEntry(element) && removeEntry(source, elements, index);
      if (edit && edits.has(edit.after)) removed.add(index);
    }
    if (removed.size !== group.length) continue;
    const after = withoutListEntries(before, list.spans, removed);
    if (after !== undefined) for (const change of group) change.after = after;
  }
}

// Offsets of every entry within the line, when the whole list sits on the line of the edit.
function listEntry(
  sourceFile: SourceFile,
  elements: readonly ExportSpecifier[],
  index: number,
  line: number,
): NamedExportListEntry | undefined {
  const row = line - 1;
  const rowOf = (position: number) => sourceFile.getLineAndCharacterOfPosition(position).line;
  if (rowOf(elements[0].getStart(sourceFile)) !== row || rowOf(elements[elements.length - 1].end) !== row) return;
  const lineStart = sourceFile.getPositionOfLineAndCharacter(row, 0);
  const spans = elements.map((element): [number, number] => [
    element.getStart(sourceFile) - lineStart,
    element.end - lineStart,
  ]);
  return { spans, index };
}

/**
 * The line with every chosen entry removed, or undefined when a separator is not a plain comma.
 * A run of removed entries takes the comma after it, or the comma before it at the end of the list.
 */
export function withoutListEntries(
  text: string,
  spans: readonly (readonly [number, number])[],
  removed: ReadonlySet<number>,
): string | undefined {
  for (let index = 0; index + 1 < spans.length; index++) {
    if (!/^\s*,\s*$/.test(text.slice(spans[index][1], spans[index + 1][0]))) return undefined;
  }
  if (removed.size === spans.length) {
    const suffix = text.slice(spans[spans.length - 1][1]);
    const scanner = ts.createScanner(ts.ScriptTarget.Latest, true, ts.LanguageVariant.Standard, suffix);
    const token = scanner.scan();
    const trailingComma = token === ts.SyntaxKind.CommaToken;
    // Keep comments around the list while removing any trailing comma with its entries.
    const close = trailingComma
      ? suffix.slice(0, scanner.getTokenStart()) + suffix.slice(scanner.getTokenEnd())
      : suffix;
    // An empty list requires the trailing comma and closing brace to be in the editable line.
    if ((trailingComma ? scanner.scan() : token) !== ts.SyntaxKind.CloseBraceToken) return undefined;
    return text.slice(0, spans[0][0]) + close;
  }
  let after = text;
  let remaining = spans.length;
  while (remaining > 0) {
    const last = --remaining;
    if (!removed.has(last)) continue;
    let first = last;
    while (removed.has(first - 1)) first--;
    const next = spans[last + 1];
    const [start, end] = next ? [spans[first][0], next[0]] : [spans[first - 1][1], spans[last][1]];
    after = after.slice(0, start) + after.slice(end);
    remaining = first;
  }
  return after;
}
