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
  let unscanned = false;
  const resolved = resolve(specifier, containingFile, literal, (location) => {
    unscanned = true;
    external ||= location === 'package';
  });
  // A project path that names an existing but unscanned file, such as built output, is not a missing import.
  const isMissing = !resolved && !(unscanned && projectSpecifierHead.test(specifier));
  return { resolved, external, isMissing };
}

export { resolveImportTarget };
