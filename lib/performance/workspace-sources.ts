import path from 'node:path';
import ts from 'typescript';
import type { CompilerHost, CompilerOptions } from 'typescript';
import { workspaceSourceEntry } from '../shared/workspaces.js';
import { packageNameOf } from '../shared/system/text-helpers.js';

export type WorkspaceEntryFinder = (directory: string, subpath: string) => string | undefined;

// A workspace entry is looked up for every unresolved import of the package, and each lookup probes
// many candidate files.
function cacheWorkspaceEntries(): WorkspaceEntryFinder {
  const entries = new Map<string, string | undefined>();
  return (directory: string, subpath: string) => {
    const key = `${directory}\0${subpath}`;
    if (!entries.has(key)) entries.set(key, workspaceSourceEntry(directory, subpath));
    return entries.get(key);
  };
}

// Imports of a sibling workspace package whose built entry is missing (or that is not linked into
// node_modules) fall back to its source, so rules still see the types it exports. Packages outside
// the repository are never guessed.
function resolveWorkspaceSources(
  host: CompilerHost,
  settings: CompilerOptions,
  workspacePackages: ReadonlyMap<string, string>,
  findWorkspaceEntry: WorkspaceEntryFinder,
) {
  const cache = ts.createModuleResolutionCache(host.getCurrentDirectory(), host.getCanonicalFileName, settings);
  host.resolveModuleNameLiterals = (literals, containingFile, redirectedReference, options, containingSource) =>
    literals.map((literal) => {
      const mode = ts.getModeForUsageLocation(containingSource, literal, options);
      const resolution = ts.resolveModuleName(
        literal.text,
        containingFile,
        options,
        host,
        cache,
        redirectedReference,
        mode,
      );
      if (resolution.resolvedModule || /^[./]/.test(literal.text) || path.isAbsolute(literal.text)) return resolution;
      const name = packageNameOf(literal.text);
      const directory = workspacePackages.get(name);
      const resolvedFileName = directory && findWorkspaceEntry(directory, literal.text.slice(name.length + 1));
      if (!resolvedFileName) return resolution;
      return {
        resolvedModule: {
          resolvedFileName,
          extension: ts.extensionFromPath(resolvedFileName),
          isExternalLibraryImport: false,
        },
      };
    });
}

export { cacheWorkspaceEntries, resolveWorkspaceSources };
