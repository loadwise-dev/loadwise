import path from 'node:path';
import { collectChangedLines, fileKey } from '../../performance/cli/changed-lines.js';
import { discoverWorkspaces } from '../workspaces.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import { realTarget } from '../system/real-target.js';
import { gitOutputOrThrow } from '../system/git.js';
import type { FixChange } from '../types.js';
import type { FileUpdate } from '../types/fix-run.js';
import { hunkRange } from './fix-convergence.js';
import { lineHunks } from './fix-presentation-rows.js';
import { CliUsageError } from '../system/sentry.js';

export interface FixScope {
  directory: string;
  workspace: readonly string[];
  staged?: boolean;
  ref?: string;
}

export interface FixScopeGuard {
  allowsChange(change: FixChange): boolean;
  validateUpdates(updates: FileUpdate[]): void;
}

function scopedWorkspaceRoots({ directory, workspace }: FixScope): string[] | undefined {
  if (!workspace.length) return;
  const { packages, withoutConfig } = discoverWorkspaces(directory, workspace);
  return [...packages, ...withoutConfig].map(({ directory }) => realTarget(directory));
}

// Check changed rows, not just surviving text. A generated insertion can contain a copy of
// an untouched block that a later edit accidentally modified.
function preservesOutsideRanges(before: string, after: string, ranges: readonly [number, number][]): boolean {
  const rows = before.split('\n');
  const output = after.split('\n');
  if (ranges.length > 1) {
    const hunks = lineHunks(rows, output);
    if (hunks) {
      return hunks.every(({ start, end }) => ranges.some(([first, last]) => first - 1 <= start && end <= last));
    }
    // Beyond the diff budget only accept edits with unchanged line coordinates.
    if (rows.length !== output.length) return false;
  }
  let cursor = 0;
  for (const [start, end] of ranges) {
    for (; cursor < start - 1 && cursor < rows.length; cursor++) {
      if (rows[cursor] !== output[cursor]) return false;
    }
    cursor = Math.min(rows.length, end);
  }
  const suffixLength = rows.length - cursor;
  if (output.length - suffixLength < ranges[0][0] - 1) return false;
  for (let offset = 1; offset <= suffixLength; offset++) {
    if (rows.at(-offset) !== output.at(-offset)) return false;
  }
  return true;
}

export function fixScopeGuard(scope: FixScope): FixScopeGuard | undefined {
  const roots = scopedWorkspaceRoots(scope);
  if (!roots && !scope.staged && scope.ref === undefined) return;
  // Git reports paths relative to its working directory; fix targets use physical paths.
  const directory = realTarget(scope.directory);
  function currentRanges() {
    if (!scope.staged && scope.ref === undefined) return;
    const changed = collectChangedLines({ staged: scope.staged, ref: scope.ref, allFiles: true }, directory);
    if (scope.staged) {
      // Staged ranges use index coordinates; a partially staged working file can have different lines there.
      const unstagedArgs = ['diff', '--relative', '--name-only', '--no-renames', '-z', '--', '.'];
      const unstaged = gitOutputOrThrow(directory, unstagedArgs, { useCwd: true });
      for (const name of unstaged.split('\0').filter(Boolean)) changed.delete(fileKey(path.resolve(directory, name)));
    }
    return changed;
  }
  const ranges = currentRanges();
  function inWorkspace(file: string, selectedRoots: string[] | undefined) {
    return !selectedRoots || selectedRoots.some((root) => isPathInsideOrEqual(root, file));
  }
  return {
    allowsChange(change) {
      const file = realTarget(path.resolve(directory, change.file));
      if (!inWorkspace(file, roots)) return false;
      if (!ranges) return true;
      const [first, last] = hunkRange(change);
      return (
        !change.create && Boolean(ranges.get(fileKey(file))?.some(([start, end]) => start <= first && last <= end))
      );
    },
    validateUpdates(updates) {
      // A link can be retargeted after classification, so recheck the final write set.
      const currentRoots = scopedWorkspaceRoots(scope);
      for (const { file } of updates) {
        if (!inWorkspace(realTarget(file), currentRoots))
          throw new CliUsageError(`${file} is outside the selected workspace. No fixes applied. Rescan the workspace.`);
      }
      if (!updates.length || !ranges) return;
      const latest = currentRanges();
      for (const { file, before, after } of updates) {
        const permitted = latest?.get(fileKey(realTarget(file)));
        if (!permitted?.length || before === undefined || !preservesOutsideRanges(before, after, permitted))
          throw new CliUsageError(
            `Final edits to ${file} extend outside the verified changed lines. No fixes applied. Review the diff and rescan.`,
          );
      }
    },
  };
}
