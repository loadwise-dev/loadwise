// Helpers for `--workspace <name>`: accept the unscoped form of a scoped package name and explain a
// selector that matches nothing.
import { didYouMean } from './system/nearest-match.js';
import { realTarget } from './system/real-target.js';
import type { WorkspaceDirectory } from './workspaces.js';

const maxListedNames = 10;

// Keep indexes local to one selection. Single selectors need no buckets.
function workspaceLookup<Workspace>(
  workspaces: readonly Workspace[],
  key: (workspace: Workspace) => string | undefined,
  multiple: boolean,
): (selector: string) => readonly Workspace[] {
  if (!multiple) return (selector) => workspaces.filter((workspace) => key(workspace) === selector);
  let index: Map<string | undefined, Workspace[]> | undefined;
  return (selector) => (index ??= Map.groupBy(workspaces, key)).get(selector) ?? [];
}

function workspaceNameLookup<Workspace extends WorkspaceDirectory>(
  workspaces: readonly Workspace[],
  multiple: boolean,
) {
  const exact = workspaceLookup(workspaces, ({ name }) => name, multiple);
  const unscoped = workspaceLookup(
    workspaces,
    ({ name }) => (name.startsWith('@') ? name.slice(name.indexOf('/') + 1) : undefined),
    multiple,
  );
  return (selector: string, hasPathMatch: boolean): readonly Workspace[] => {
    const matches = exact(selector);
    if (hasPathMatch || matches.length) return matches;
    // Multiple declarations of the same physical package do not make its short name ambiguous.
    const aliases = unscoped(selector);
    if (aliases.length < 2) return aliases;
    const target = realTarget(aliases[0].directory);
    return aliases.some((alias, index) => index > 0 && realTarget(alias.directory) !== target) ? [] : aliases;
  };
}

function unmatchedWorkspaceMessage(selector: string, workspaces: readonly WorkspaceDirectory[]): string {
  const base = `--workspace ${selector} matches no workspace package.`;
  const names = [...new Set(workspaces.map(({ name }) => name).filter(Boolean))].sort((left, right) =>
    left.localeCompare(right),
  );
  if (!names.length) return base;
  const shown = names.slice(0, maxListedNames).join(', ');
  const remaining = names.length - maxListedNames;
  const available = remaining > 0 ? `${shown} and ${remaining} more` : shown;
  return `${base} Available: ${available}.${didYouMean(selector, names)}`;
}

export { unmatchedWorkspaceMessage, workspaceNameLookup };
