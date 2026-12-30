import { fileKey } from '../system/file-key.js';
import { syntaxBatch, type SyntaxOutput } from '../system/syntax-engine.js';
import type { FixChange } from '../types.js';
import { hunksFor, lineStartsOf } from './fix-hunks.js';

/** The imports of a block of import declarations, or null when the text holds anything else. */
type ImportBlock = SyntaxOutput<'importBlock'>['edits'];
type ImportEdit = NonNullable<ImportBlock>[number];

// A fix run asks about the same changes in every trial. The answers are small; past this many they start over.
const rememberedBlocksLimit = 50_000;

// The engine's answer for each change text asked about so far.
const importBlocks = new Map<string, ImportBlock>();

function parseImportBlocks(texts: readonly string[]): void {
  const pending = [...new Set(texts)].filter((text) => !importBlocks.has(text));
  if (!pending.length) return;
  if (importBlocks.size > rememberedBlocksLimit) importBlocks.clear();
  const answers = syntaxBatch(
    'importBlock',
    pending.map((text) => ({ text })),
  );
  for (const [index, text] of pending.entries()) {
    const answer = answers[index];
    if (answer instanceof Error) throw answer;
    importBlocks.set(text, answer.edits);
  }
}

function importBlock(text: string): ImportBlock {
  if (!importBlocks.has(text)) parseImportBlocks([text]);
  return importBlocks.get(text) ?? null;
}

// Imports are added at the top of a file that exists.
function startsExistingFile(change: FixChange): boolean {
  return !change.create && change.line === 1;
}

/**
 * Parses the import blocks of the changes in one engine request. Asking about each change afterwards, alone or in
 * pairs, costs no request.
 */
function parseImportChanges(changes: readonly FixChange[]): void {
  parseImportBlocks(changes.filter(startsExistingFile).flatMap(({ before, after }) => [before, after]));
}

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
  if (!startsExistingFile(change)) return false;
  const after = importBlock(change.after);
  if (!after) return false;
  if (change.before === '') return true;
  const before = importBlock(change.before);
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
  readText: (file: string, imports: readonly FixChange[]) => string | undefined,
): FixChange[] {
  parseImportChanges(changes);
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

  const groups = Array.from(byFile.values(), (group) => ({
    group,
    file: group[0].file,
    existingText: readText(group[0].file, group) ?? '',
  }));
  // One request merges the imports of every file.
  const merges = syntaxBatch(
    'mergeImports',
    groups.map(({ group, file, existingText }) => ({
      file,
      text: existingText,
      edits: group.flatMap((change) => importBlock(change.after) ?? []),
    })),
  );
  const coalesced: FixChange[] = [...passthrough];
  for (const [index, { group, file, existingText }] of groups.entries()) {
    const merge = merges[index];
    if (merge instanceof Error) throw merge;
    // A lone block is written as it is, unless the file already imports from one of its modules or starts with a
    // header the block has to follow.
    if (group.length === 1 && !merge.matchesImport && !merge.leadingHeader) {
      coalesced.push(group[0]);
      continue;
    }
    coalesced.push(
      ...hunksFor({ filename: file, text: existingText, lineStarts: lineStartsOf(existingText) }, merge.textEdits, 0),
    );
  }
  return coalesced;
}

export { isPureImportChange, parseImportChanges };
