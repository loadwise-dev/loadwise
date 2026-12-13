import type { FixChange } from '../../shared/types.js';
import type { FileMatch } from '../unused/module-usage-file-match.js';

// What the unused-module rules know about one source file's imports and exports.

/** `'all'` for a namespace or side-effect use of a module, otherwise the names taken from it. */
export type ImportedNames = 'all' | readonly string[];

export interface ModuleImport {
  to: string;
  names: ImportedNames;
}

/** A specifier that did not resolve, which may still name a workspace package. */
export interface UnresolvedImport {
  specifier: string;
  names: ImportedNames;
  /** Project-relative paths a tsconfig `paths` alias maps the specifier to. */
  aliasTargets?: string[];
}

interface ReexportPair {
  exported: string;
  local: string;
}

/** `export * from`, `export * as name from`, or `export { a as b } from`. */
export interface ModuleReexport {
  to: string;
  star?: boolean;
  namespace?: string;
  pairs?: readonly ReexportPair[];
}

/**
 * A non-literal import or require. `directory` limits a relative load to part of the project.
 * An absolute prefix is recorded separately from a load with no known prefix.
 */
export interface DynamicLoadSite {
  line: number;
  column: number;
  directory?: string;
  absolute?: boolean;
  /** Set for a bundler pattern call, which loads every project file matching a literal pattern. */
  fileMatch?: FileMatch;
  /** Set when a literal pattern call could not be followed; `directory` then bounds the files it may load. */
  unresolvedPattern?: string;
}

export interface UncertainTypeImport {
  specifier: string;
  names: ImportedNames;
}

/** Where an entry sits in a one-line `export { a, b, c }` list, so removals of several entries can share one edit. */
export interface NamedExportListEntry {
  /** Offsets of every entry of the list within `makePrivate.before`. */
  spans: readonly (readonly [number, number])[];
  index: number;
}

export interface ExportedName {
  name: string;
  line: number;
  column: number;
  exposedBy?: readonly string[];
  makePrivate?: FixChange;
  namedList?: NamedExportListEntry;
  forwardsImportedType?: boolean;
  runtime?: boolean;
  needsCompiler?: boolean;
  usedInModule?: boolean;
}

/**
 * A declaration file's usage carries only the import side, so the export-side members are optional.
 */
export interface DeclarationUsage {
  imports: readonly ModuleImport[];
  unresolved: readonly UnresolvedImport[];
  reexports: readonly ModuleReexport[];
  uncertainTypeImports?: readonly UncertainTypeImport[];
  uncertainRuntimeImports?: readonly string[];
}

export interface ModuleUsage extends DeclarationUsage {
  executable: boolean;
  reportsCliFailure: boolean;
  exports: readonly ExportedName[];
  dynamicUnresolved: readonly DynamicLoadSite[];
  exportEquals: boolean;
  /** An exported `then` reads `this`, which an awaited `import()` binds to the whole module namespace. */
  thenReadsModule?: boolean;
}
