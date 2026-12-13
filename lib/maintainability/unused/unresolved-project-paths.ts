// Relative and aliased imports the module resolver could not follow. Files they name lose usage
// evidence, so findings there carry a reason instead of reading as certain.
import path from 'node:path';
import type { AliasPaths } from './module-usage-file-match.js';
import type { UnresolvedImport } from '../types/module-usage.js';

export interface UnresolvedProjectPath {
  file: string;
  specifier: string;
  /** Where the missing evidence could be: a project folder, or `.` for the whole project. */
  directory: string;
}

const relativeSpecifier = /^\.\.?\//;
// `@/x` and `~/x` from tsconfig `paths` or a bundler alias, and `#x` from package.json `imports`.
const projectAlias = /^(?:[@~]\/|#)/;
// Imports a bundler handles itself, which the TypeScript resolver does not follow.
const assetSpecifier =
  /\.(?:css|scss|sass|less|styl|svg|png|jpe?g|gif|webp|avif|ico|json|vue|svelte|astro|mdx?|html|txt|woff2?|ttf|otf|eot|mp[34]|webm|wasm|ya?ml|graphql|gql|csv|xml)(?:[?#].*)?$/i;

// Nuxt and Nitro modules the framework generates, which no project file backs.
const frameworkVirtualModule = /^#(?:imports|app|components|build|internal|nitro|head|vue-router)(?:\/|$)/;

// An alias the file's tsconfig `paths` maps only affects the folders it names, such as a code-generated
// module under one package's src, rather than every package of the project.
function missingEvidenceDirectories({ specifier, aliasTargets }: UnresolvedImport, file: string): string[] {
  if (assetSpecifier.test(specifier) || frameworkVirtualModule.test(specifier)) return [];
  if (aliasTargets) return aliasTargets.map((target) => path.posix.dirname(target));
  if (projectAlias.test(specifier)) return ['.'];
  if (!relativeSpecifier.test(specifier)) return [];
  return [path.posix.dirname(path.posix.join(path.posix.dirname(file), specifier))];
}

/** Records where the file's tsconfig `paths` aliases place each unresolved aliased import. */
export function withAliasTargets(
  unresolved: UnresolvedImport[],
  aliasPaths: AliasPaths | undefined,
): UnresolvedImport[] {
  if (!aliasPaths) return unresolved;
  return unresolved.map((item) => {
    const aliasTargets = aliasPaths(item.specifier);
    return aliasTargets ? { ...item, aliasTargets } : item;
  });
}

/** The unresolved imports of one file that name project code, once per folder they may affect. */
export function unresolvedProjectPaths(
  file: string,
  unresolved: readonly UnresolvedImport[],
  isWorkspacePackage: (specifier: string) => boolean,
): UnresolvedProjectPath[] {
  const byDirectory = new Map<string, UnresolvedProjectPath>();
  for (const item of unresolved) {
    const { specifier } = item;
    for (const directory of missingEvidenceDirectories(item, file)) {
      if (byDirectory.has(directory) || isWorkspacePackage(specifier)) continue;
      byDirectory.set(directory, { file, specifier, directory });
    }
  }
  return [...byDirectory.values()];
}

export function unresolvedReason({ file, specifier }: UnresolvedProjectPath): string {
  return `The import of \`${specifier}\` in ${file} could not be resolved, so usage of files here may be missing.`;
}
