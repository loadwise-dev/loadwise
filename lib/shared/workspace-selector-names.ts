// Helpers for `--workspace <name>`: accept the unscoped form of a scoped package name and explain a
// selector that matches nothing.
import { didYouMean } from './system/nearest-match.js';

interface NamedWorkspace {
  name: string;
}

const maxListedNames = 10;

// `web` selects `@org/web` when it is the only package with that unscoped name.
function matchUnscopedName<Workspace extends NamedWorkspace>(
  workspaces: readonly Workspace[],
  selector: string,
): Workspace[] {
  const scopedMatches = workspaces.filter(
    ({ name }) => name.startsWith('@') && name.slice(name.indexOf('/') + 1) === selector,
  );
  return scopedMatches.length === 1 ? scopedMatches : [];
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

export { matchUnscopedName, unmatchedWorkspaceMessage };
