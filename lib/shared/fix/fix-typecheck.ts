import path from 'node:path';
import { syntaxOperation, type FileText } from '../system/syntax-engine.js';
import type { FileUpdate } from '../types/fix-run.js';

const TS_FILE_PATTERN = /\.[cm]?tsx?$/i;

interface TypeCheckRun {
  // Names one fix run, whose files on disk do not change: the engine keeps the configs, source files and programs it
  // loaded for the run's earlier trials.
  run?: string;
  // Collects, by edited file, why the type check could not fully run for it.
  unchecked?: Map<string, string>;
}

let startedRuns = 0;

/** A name for the type checks of one fix run. */
export function startTypeCheckRun(): string {
  startedRuns++;
  return `fix-run-${process.pid}-${startedRuns}`;
}

function fileTexts(texts: ReadonlyMap<string, string | undefined>): FileText[] {
  return Array.from(texts, ([file, text]) => ({ file: path.resolve(file), text: text ?? null }));
}

/**
 * Compares all semantic errors on modified files before and after candidate fixes, and
 * the import resolution codes in the files that import a modified file that lost an export. Returns
 * refusal messages for any file with newly introduced errors. A file the check could not run for is
 * added to `unchecked` with the reason.
 *
 * The engine checks with the compiler it bundles (engine/internal/syntaxops/types.go), as the scan does.
 */
export function introducedTypeErrors(
  directory: string,
  originals: ReadonlyMap<string, string | undefined>,
  updates: ReadonlyMap<string, string>,
  describeRefusal?: (file: string, diagnostic: string) => string | undefined,
  { run, unchecked }: TypeCheckRun = {},
): Map<string, string> {
  const refusals = new Map<string, string>();
  if (![...updates.keys()].some((file) => TS_FILE_PATTERN.test(file))) return refusals;
  // The engine answers with the paths it was given, so the files keep the caller's spelling.
  const requested = new Map([...updates.keys()].map((file) => [path.resolve(file), file]));
  const answer = syntaxOperation('types', {
    directory: path.resolve(directory),
    originals: fileTexts(originals),
    candidates: fileTexts(updates),
    ...(run && { run }),
  });
  for (const { file, reason } of answer.unchecked) unchecked?.set(requested.get(file) ?? file, reason);
  for (const { file: checked, diagnostic } of answer.refusals) {
    const file = requested.get(checked) ?? checked;
    refusals.set(
      file,
      describeRefusal?.(file, diagnostic) ??
        `${file}: the fix would introduce a type error (${diagnostic}), so the file was not changed`,
    );
  }
  return refusals;
}

// What the run already knows about files beyond the batch being checked.
export interface StagedHistory extends TypeCheckRun {
  virtualFiles: ReadonlyMap<string, string>;
  // Unchanged files to check even when nothing in the batch edits them.
  watchedFiles: ReadonlyMap<string, string>;
}

export function checkStagedTypes(
  directory: string,
  { updates, refusals }: { updates: readonly FileUpdate[]; refusals: Map<string, string> },
  { virtualFiles, watchedFiles, run, unchecked }: StagedHistory,
  ownFiles?: ReadonlySet<string>,
): string | undefined {
  // Compare with what earlier passes accepted, so an error they removed cannot return unnoticed.
  const originals = new Map<string, string | undefined>(virtualFiles);
  const candidates = new Map(virtualFiles);
  const currentFiles = new Set<string>();
  for (const [file, text] of watchedFiles) {
    if (!candidates.has(file)) candidates.set(file, text);
    if (!originals.has(file)) originals.set(file, text);
  }
  for (const { file, before, after } of updates) {
    if (!originals.has(file)) originals.set(file, before);
    candidates.set(file, after);
    currentFiles.add(file);
  }
  const errors = introducedTypeErrors(
    directory,
    originals,
    candidates,
    (file, diagnostic) =>
      (ownFiles ?? currentFiles).has(file) || watchedFiles.has(file)
        ? undefined
        : `${file}: these fixes would introduce a type error in an earlier staged edit (${diagnostic})`,
    { run, unchecked },
  );
  let earlierError: string | undefined;
  let sharedError: string | undefined;
  for (const [file, reason] of errors) {
    if (currentFiles.has(file)) refusals.set(file, reason);
    if (!currentFiles.has(file)) earlierError ??= reason;
    // An earlier pass also edited this file, so refusing every finding that touches it could blame the wrong one.
    else if (virtualFiles.has(file)) sharedError ??= reason;
  }
  return earlierError ?? sharedError;
}
