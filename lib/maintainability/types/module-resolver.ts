import type { CompilerOptions, StringLiteralLike } from 'typescript';

export interface MissingBaseNote {
  base: string;
  message: string;
}

/**
 * Where an existing file the scan does not include lies: `package` for an installed package outside the project,
 * `project` for a project file the scan leaves out, such as build output, a declaration file or an exclusion.
 */
export type UnscannedLocation = 'package' | 'project';

/**
 * Resolves an import specifier to a project-relative file, or undefined when it leaves the scanned
 * files. `onUnscannedTarget` is called when the specifier resolved to an existing file that is not scanned.
 */
export interface SpecifierResolver {
  (
    specifier: string,
    containingFileAbsolute: string,
    usageNode?: StringLiteralLike,
    onUnscannedTarget?: (location: UnscannedLocation) => void,
  ): string | undefined;
}

/** A resolver that can also say which compiler options apply to a project file. */
export interface ModuleResolver extends SpecifierResolver {
  optionsFor(filename: string): CompilerOptions | undefined;
}
