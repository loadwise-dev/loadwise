// What an import names: a scanned project file, something outside the project, or nothing the scan can see.
import { isBuiltin } from 'node:module';
import type { StringLiteralLike } from 'typescript';
import type { SpecifierResolver } from '../types/module-resolver.js';

// Not a package name: a path or alias into the project.
const projectSpecifierHead = /^(?:\.|[@~]\/|#)/;
interface ImportTarget {
  /** The scanned project file the import names. */
  resolved: string | undefined;
  /** A Node built-in, or a file in an installed package. */
  external: boolean;
  /** Nothing the scan can see backs the import, so usage of the project files it means may be missing. */
  isMissing: boolean;
}

function resolveImportTarget(
  resolve: SpecifierResolver,
  specifier: string,
  containingFile: string,
  literal: StringLiteralLike,
): ImportTarget {
  let external = isBuiltin(specifier);
  let existingProjectTarget = false;
  const resolved = resolve(specifier, containingFile, literal, (location) => {
    // Bare package names may still need the workspace resolver to locate their source.
    existingProjectTarget = location === 'project' || projectSpecifierHead.test(specifier);
    external ||= location === 'package';
  });
  const isMissing = !resolved && !existingProjectTarget;
  return { resolved, external, isMissing };
}

export { resolveImportTarget };
