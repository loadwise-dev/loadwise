import path from 'node:path';
import { isPathInsideOrEqual } from './system/path-inside.js';
import { realTarget } from './system/real-target.js';
import { unmatchedWorkspaceMessage, workspaceNameLookup } from './workspace-selector-names.js';
import type { WorkspaceDirectory } from './workspaces.js';

const workspaceBoundaryError = 'Workspace packages must stay within the configured project.';

/** A `--workspace` selector that matches nothing: the caller's to correct, so its message can be shown to them. */
class UnmatchedWorkspaceError extends Error {}

function workspaceBoundary(root: string): (filename: string) => boolean {
  const canonicalRoot = realTarget(root);
  const results = new Map<string, boolean>();
  return (filename) => {
    const previous = results.get(filename);
    if (previous !== undefined) return previous;
    let contained = false;
    try {
      contained = isPathInsideOrEqual(canonicalRoot, realTarget(filename));
    } catch {
      // An unresolvable workspace entry cannot be classified as inside the root.
    }
    results.set(filename, contained);
    return contained;
  };
}

function isExplicitPath(selector: string): boolean {
  if (path.isAbsolute(selector) || selector === '.' || selector === '..') return true;
  return /[\\/]/.test(selector) && !/^@[^\\/]+\/[^\\/]+$/.test(selector);
}

interface ScopedWorkspaceOptions {
  caller: string;
  candidates: readonly string[];
  withinBoundary: (filename: string) => boolean;
  readWorkspace: (directory: string) => WorkspaceDirectory;
}

function scopedWorkspaceDirectories(
  root: string,
  selectors: readonly string[],
  { caller, candidates, withinBoundary, readWorkspace }: ScopedWorkspaceOptions,
): WorkspaceDirectory[] {
  const canonicalRoot = realTarget(root);
  const selected = new Map<string, WorkspaceDirectory>();
  // A declaration and an alias can point to the same package. Keep both spellings in discovery order.
  const byTarget = Map.groupBy(candidates, (candidate) => realTarget(candidate));
  const loaded = new Map<string, WorkspaceDirectory>();
  function loadWorkspace(directory: string): WorkspaceDirectory {
    const existing = loaded.get(directory);
    if (existing) return existing;
    const workspace = readWorkspace(directory);
    loaded.set(directory, workspace);
    return workspace;
  }
  let matchName: ReturnType<typeof workspaceNameLookup<WorkspaceDirectory>> | undefined;
  let names: WorkspaceDirectory[] | undefined;
  const namedWorkspaces = () =>
    (names ??= candidates.flatMap((candidate) => {
      try {
        return [loadWorkspace(candidate)];
      } catch {
        // Unreadable or malformed manifests cannot identify a workspace by name.
        return [];
      }
    }));
  for (const selector of selectors) {
    const paths = [...new Set([path.resolve(caller, selector), path.resolve(root, selector)])];
    const localPaths = paths.filter(
      (candidate) => isPathInsideOrEqual(root, candidate) || isPathInsideOrEqual(canonicalRoot, candidate),
    );
    const containedPaths = localPaths.filter(withinBoundary);
    const leavesProject = !localPaths.length || containedPaths.length !== localPaths.length;
    const explicitPath = isExplicitPath(selector);
    if (explicitPath && leavesProject) throw new Error(workspaceBoundaryError);
    const matches = containedPaths.flatMap((candidate) => byTarget.get(realTarget(candidate)) ?? []).map(loadWorkspace);
    if (!explicitPath) {
      matchName ??= workspaceNameLookup(namedWorkspaces(), selectors.length > 1);
      matches.push(...matchName(selector, matches.length > 0));
    }
    if (!matches.length) {
      if (leavesProject) throw new Error(workspaceBoundaryError);
      throw new UnmatchedWorkspaceError(unmatchedWorkspaceMessage(selector, namedWorkspaces()));
    }
    for (const workspace of matches) selected.set(workspace.directory, workspace);
  }
  return candidates.flatMap((candidate) => {
    const workspace = selected.get(candidate);
    return workspace ? [workspace] : [];
  });
}

export { scopedWorkspaceDirectories, UnmatchedWorkspaceError, workspaceBoundary, workspaceBoundaryError };
