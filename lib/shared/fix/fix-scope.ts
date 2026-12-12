import path from 'node:path';
import { collectChangedLines, fileKey } from '../../performance/cli/changed-lines.js';
import { discoverWorkspaces } from '../workspaces.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import { realTarget } from '../system/real-target.js';
import { gitOutputOrThrow } from '../system/git.js';
import type { FixChange } from '../types.js';
import type { FileUpdate } from '../types/fix-run.js';
import { hunkRange } from './fix-convergence.js';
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

// Every contiguous block of untouched original lines must survive in order. Anchor the first
// and last blocks to their file boundaries. This also handles edits far apart in a large file.
function preservesOutsideRanges(before: string, after: string, ranges: readonly [number, number][]): boolean {
  const rows = before.split('\n');
  const output = '\n' + after + '\n';
  let originalRow = 0;
  let outputOffset = 0;
  for (const [start, end] of ranges) {
    const nextRow = Math.min(start - 1, rows.length);
    if (originalRow < nextRow) {
      const block = '\n' + rows.slice(originalRow, nextRow).join('\n') + '\n';
      const found = output.indexOf(block, outputOffset);
      if (found < 0 || (originalRow === 0 && found !== 0)) return false;
      outputOffset = found + block.length - 1;
    }
    originalRow = Math.max(originalRow, end);
  }
  if (originalRow >= rows.length) return true;
  const suffix = '\n' + rows.slice(originalRow).join('\n') + '\n';
  return output.endsWith(suffix) && output.length - suffix.length >= outputOffset;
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
