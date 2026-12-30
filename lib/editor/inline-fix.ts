import { CompletionItemKind } from 'vscode-languageserver';
import { documentHash, type EditorDocument } from './editor-document.js';
import { fileKey } from './workspace-paths.js';
import type { CompletionItem, InlineCompletionItem, Position, Range } from 'vscode-languageserver';
import type { PublishedFinding, WorkspaceFix } from './diagnostics.js';

type InlineFix = InlineCompletionItem & { insertText: string; range: Range };

function exactInlineFix(
  fix: WorkspaceFix | undefined,
  document: EditorDocument,
  position: Position,
  original: string,
): InlineFix | undefined {
  if (!fix || fix.requiresReview || fix.requiresExplicitSelection || fix.sourceSnapshot || fix.changes.length !== 1)
    return;
  const [change] = fix.changes;
  if (change.create || change.line !== position.line + 1 || change.before !== original) return;
  const key = fileKey(change.filename);
  if (key !== fileKey(document.filename)) return;
  if (fix.savedHashes && fix.savedHashes[key] !== documentHash(document)) return;
  const insertText = change.after.replaceAll(/\r?\n/gu, document.eol);
  if (!insertText || insertText === original) return;
  return {
    insertText,
    filterText: original,
    range: { start: { line: position.line, character: 0 }, end: { line: position.line, character: original.length } },
  };
}

function inlineFix(
  document: EditorDocument,
  entries: readonly PublishedFinding[],
  position: Position,
): InlineFix | undefined {
  if (document.isDirty || position.line < 0 || position.line >= document.lineCount) return;
  const original = document.lineAt(position.line).text;
  if (!original.trim() || position.character < original.length - original.trimStart().length) return;
  if (position.character > original.length) return;
  let result: InlineFix | undefined;
  for (const entry of entries) {
    if (entry.diagnostic.range.start.line !== position.line || entry.anchor.line !== position.line + 1) continue;
    const candidate = exactInlineFix(entry.anchor.fix, document, position, original);
    if (!candidate) continue;
    if (result && result.insertText !== candidate.insertText) return;
    result = candidate;
  }
  return result;
}

function suggestFix(fix: InlineFix): CompletionItem {
  return {
    label: 'Apply Loadwise fix',
    kind: CompletionItemKind.Text,
    filterText: fix.filterText,
    sortText: '~loadwise',
    textEdit: { range: fix.range, newText: fix.insertText },
  };
}

export { inlineFix, suggestFix };
