// Helpers for `--workspace <name>`: accept the unscoped form of a scoped package name and explain a
// selector that matches nothing.
import { didYouMean } from './system/nearest-match.js';

interface NamedWorkspace {
  name: string;
}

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

function workspaceNameLookup<Workspace extends NamedWorkspace>(workspaces: readonly Workspace[], multiple: boolean) {
  const exact = workspaceLookup(workspaces, ({ name }) => name, multiple);
  const unscoped = workspaceLookup(
    workspaces,
    ({ name }) => (name.startsWith('@') ? name.slice(name.indexOf('/') + 1) : undefined),
    multiple,
  );
  return (selector: string, hasPathMatch: boolean): readonly Workspace[] => {
    const matches = exact(selector);
    if (hasPathMatch || matches.length) return matches;
    // `web` selects `@org/web` only if no other package has that unscoped name.
    const aliases = unscoped(selector);
    return aliases.length === 1 ? aliases : [];
  };
}

function unmatchedWorkspaceMessage(selector: string, workspaces: readonly NamedWorkspace[]): string {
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

export { unmatchedWorkspaceMessage, workspaceLookup, workspaceNameLookup };
