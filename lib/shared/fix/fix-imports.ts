import * as ts from 'typescript';
import { fileKey } from '../system/file-key.js';
import type { FixChange } from '../types.js';
import { hunksFor, lineStartsOf } from './fix-hunks.js';
import { importTextEdits, parsePureImportBlock, type ImportEdit } from './import-text-edits.js';

function importBindingKeys(edits: readonly ImportEdit[]): Set<string> {
  const keys = new Set<string>();
  for (const edit of edits) {
    const scope = `${edit.isTypeOnly ? 'type:' : ''}${edit.moduleSpecifier}`;
    keys.add(`${scope}|module`);
    if (edit.defaultName) keys.add(`${scope}|default:${edit.defaultName}`);
    if (edit.namespaceName) keys.add(`${scope}|namespace:${edit.namespaceName}`);
    for (const name of edit.named ?? []) keys.add(`${scope}|named:${name}`);
  }
  return keys;
}

// A change that drops or narrows an import must not be merged back into the existing import, which
// would undo it; only changes that keep every binding of `before` and add more are coalesced.
function isPureImportChange(change: FixChange): boolean {
  if (change.create || change.line !== 1) return false;
  const after = parsePureImportBlock(change.after);
  if (!after) return false;
  if (change.before === '') return true;
  const before = parsePureImportBlock(change.before);
  if (!before) return false;
  const keptKeys = importBindingKeys(after);
  const originalKeys = importBindingKeys(before);
  return [...originalKeys].every((key) => keptKeys.has(key)) && keptKeys.size > originalKeys.size;
}

/**
 * Coalesces multiple line-1 pure-import `FixChange`s targeting the same file into a single
 * non-colliding `FixChange` using AST-level import merging.
 */
export function coalesceImportChanges(
  changes: readonly FixChange[],
  readText: (file: string) => string | undefined,
): FixChange[] {
  const byFile = new Map<string, FixChange[]>();
  const passthrough: FixChange[] = [];

  for (const change of changes) {
    if (isPureImportChange(change)) {
      const key = fileKey(change.file);
      const list = byFile.get(key) ?? [];
      list.push(change);
      byFile.set(key, list);
      continue;
    }
    passthrough.push(change);
  }

  const coalesced: FixChange[] = [...passthrough];
  for (const group of byFile.values()) {
    const { file } = group[0];
    const existingText = readText(file) ?? '';
    const edits = group.flatMap((change) => parsePureImportBlock(change.after) ?? []);
    if (group.length === 1) {
      const source = ts.createSourceFile(file, existingText, ts.ScriptTarget.Latest, true);
      const specifiers = new Set(edits.map((edit) => edit.moduleSpecifier));
      const hasMatchingImport = source.statements.some(
        (stmt) =>
          ts.isImportDeclaration(stmt) &&
          ts.isStringLiteral(stmt.moduleSpecifier) &&
          specifiers.has(stmt.moduleSpecifier.text),
      );
      const hasLeadingHeader =
        existingText.startsWith('#!') ||
        Boolean(
          source.statements[0] &&
          ts.isExpressionStatement(source.statements[0]) &&
          ts.isStringLiteralLike(source.statements[0].expression),
        );
      if (!hasMatchingImport && !hasLeadingHeader) {
        coalesced.push(group[0]);
        continue;
      }
    }
    const textEdits = importTextEdits(existingText, edits, file);
    coalesced.push(
      ...hunksFor({ filename: file, text: existingText, lineStarts: lineStartsOf(existingText) }, textEdits, 0),
    );
  }
  return coalesced;
}

export { isPureImportChange };
