import fs from 'node:fs';
import path from 'node:path';
import { applyFix, locateChange } from '../../editor/apply-fix.js';
import { fileKey } from '../system/file-key.js';
import { realTarget } from '../system/real-target.js';
import type { FixChange } from '../types.js';
import type { FileUpdate, FixableFinding, UpdateHunk } from '../types/fix-run.js';
import { coalesceImportChanges } from './fix-imports.js';
import { formatUpdates } from './fix-presentation.js';
import { bindingError, diagnoseTexts, introducedSyntaxError, refusalReason } from './fix-safety.js';
import { normalize } from './fix-hunks.js';
import { currentText, projectFileAccess } from './project-file-access.js';

const byteOrderMark = '\uFEFF';

interface StagedFixes {
  updates: FileUpdate[];
  refusals: Map<string, string>;
  hunksByFile: Map<string, UpdateHunk[]>;
  overlapFile?: string;
}

export function withoutByteOrderMark(text: string): string {
  return text.startsWith(byteOrderMark) ? text.slice(1) : text;
}

export function matchingChange(change: FixChange): FixChange {
  if (change.create || change.line !== 1) return change;
  return { ...change, before: withoutByteOrderMark(change.before), after: withoutByteOrderMark(change.after) };
}

export const changeKey = (file: string, change: FixChange): string =>
  JSON.stringify([
    fileKey(file),
    change.line,
    normalize(change.before),
    normalize(change.after),
    Boolean(change.create),
  ]);

function collectChanges(findings: readonly FixableFinding[], directory: string): FixChange[] {
  const root = fs.realpathSync.native(directory);
  const access = projectFileAccess([directory]);
  const changes = new Map<string, FixChange>();
  for (const finding of findings) {
    for (const change of finding.fix.changes) {
      const file = realTarget(path.resolve(directory, change.file));
      const relative = path.relative(root, file);
      if (!relative || relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) {
        throw new Error(`Fix #${finding.id} targets a file outside the current project: ${change.file}`);
      }
      // Check the original path before reading the resolved target, including in previews.
      access.assertCanFix(change.file);
      const matching = matchingChange(change);
      const key = changeKey(file, matching);
      if (!changes.has(key)) changes.set(key, { ...matching, file });
    }
  }
  return [...changes.values()];
}

// Why the file's combined fixes cannot be kept: a syntax error or a binding conflict the text did not have before.
function gateRefusal({ file, before, after }: FileUpdate): string | undefined {
  const syntaxError = introducedSyntaxError(file, before, after);
  if (syntaxError) return refusalReason(file, syntaxError);
  const conflict = bindingError(file, before, after);
  if (conflict) return `${file}: the combined fixes have a binding conflict (${conflict}), so the file was not changed`;
}

export function stageFixes(
  findings: readonly FixableFinding[],
  directory: string,
  virtualFiles: ReadonlyMap<string, string>,
): StagedFixes {
  const originals = new Map<string, string | undefined>();
  const matchingText = (file: string): string | undefined => {
    if (!originals.has(file)) originals.set(file, virtualFiles.get(file) ?? currentText(file));
    const text = originals.get(file);
    return text === undefined ? text : withoutByteOrderMark(text);
  };
  const written: FileUpdate[] = [];
  const updates: FileUpdate[] = [];
  const refusals = new Map<string, string>();
  const hunksByFile = new Map<string, UpdateHunk[]>();
  const changes = coalesceImportChanges(collectChanges(findings, directory), (file, imports) => {
    const text = matchingText(file);
    if (text === undefined) return;
    // Merging rebuilds the hunks from current text. Check the original bindings before that evidence is lost.
    const lines = text.split(/\r?\n/);
    if (imports.some((change) => change.before && locateChange(lines, change, true) < 0))
      refusals.set(file, `${file}: the imports changed since the scan`);
    return text;
  });
  if (refusals.size) return { updates, refusals, hunksByFile };
  function capture(change: FixChange): void {
    const hunks = hunksByFile.get(change.file) ?? [];
    hunksByFile.set(change.file, hunks);
    hunks.push({
      key: changeKey(change.file, change),
      row: change.line - 1,
      removed: change.create ? 0 : change.before.split('\n').length,
      added: change.after.split('\n').length,
    });
  }
  const result = changes.length
    ? applyFix(
        { changes },
        {
          readFile: matchingText,
          writeFile(file: string, text: string): void {
            const before = originals.get(file);
            written.push({ file, before, after: before?.startsWith(byteOrderMark) ? byteOrderMark + text : text });
          },
        },
        { exactLocation: true, capture },
      )
    : undefined;
  // One engine request answers for every written file, where asking as each file is written would cost one each.
  diagnoseTexts(
    written.flatMap(({ file, before, after }) => [
      { file, text: before },
      { file, text: after },
    ]),
  );
  for (const update of written) {
    const refusal = gateRefusal(update);
    if (refusal) refusals.set(update.file, refusal);
    else updates.push(update);
  }
  if (result?.error && result.overlapFile) {
    refusals.set(result.overlapFile, result.error);
    return { updates, refusals, hunksByFile, overlapFile: result.overlapFile };
  }
  if (result?.error)
    throw new Error(result.error + '. No fixes applied. Run loadwise check to choose individual fixes.');
  return { updates, refusals, hunksByFile };
}

export function showFormattedChanges(
  findings: readonly FixableFinding[],
  directory: string,
  updates: FileUpdate[],
  hunksByFile: Map<string, UpdateHunk[]>,
  typeErrorFiles: (candidates: FileUpdate[]) => ReadonlySet<string>,
): void {
  const formatted = formatUpdates(
    directory,
    updates.map((update: FileUpdate) => ({ ...update, hunks: hunksByFile.get(update.file) ?? [] })),
  );
  const unformatted = new Set<string>();
  diagnoseTexts(
    updates.flatMap(({ file, before }) => [
      { file, text: before },
      { file, text: formatted.texts.get(file) },
    ]),
  );
  const candidates = updates.map((update: FileUpdate): FileUpdate => {
    const text = formatted.texts.get(update.file);
    if (text === undefined) return update;
    if (introducedSyntaxError(update.file, update.before, text)) {
      unformatted.add(update.file);
      return update;
    }
    const after = update.after.startsWith(byteOrderMark) ? byteOrderMark + withoutByteOrderMark(text) : text;
    return { ...update, after };
  });
  if (candidates.some((candidate, index) => candidate !== updates[index])) {
    for (const file of typeErrorFiles(candidates)) unformatted.add(file);
  }
  for (const [index, update] of updates.entries()) {
    if (candidates[index] === update || unformatted.has(update.file)) continue;
    update.after = candidates[index].after;
    const hunks = hunksByFile.get(update.file) ?? [];
    const resized: UpdateHunk[] = [];
    for (const hunk of hunks) {
      const formattedHunk = formatted.hunks.get(hunk.key);
      // A formatter can merge or expand adjacent hunks. Only resize hunks with the same original bounds.
      if (
        !formattedHunk?.after ||
        formattedHunk.line !== hunk.row + 1 ||
        formattedHunk.before.split('\n').length !== hunk.removed
      )
        break;
      resized.push({ ...hunk, added: formattedHunk.after.split('\n').length });
    }
    hunksByFile.set(update.file, resized.length === hunks.length ? resized : []);
  }
  for (const finding of findings) {
    for (const change of finding.fix.changes) {
      const file = realTarget(path.resolve(directory, change.file));
      if (unformatted.has(file)) continue;
      const hunk = formatted.hunks.get(changeKey(file, matchingChange(change)));
      if (hunk) Object.assign(change, hunk);
    }
  }
}
