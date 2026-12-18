import path from 'node:path';
import type { CompilerOptions } from 'typescript';
import type { NativeBinding, NativeDiagnostic } from '../types/native-typescript.js';
import { isGeneratedConfigPath } from '../../shared/workspaces.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

// Config handling for the native compiler: which diagnostics stop a scan, and how TypeScript 7 rejects
// options that earlier compilers accepted.
const noInputsCode = 18003;
const emptyFilesListCode = 18002;

// TypeScript's "Cannot find type definition file for '{0}'." diagnostic.
const missingTypeLibraryCode = 2688;
// TypeScript's "File '{0}' not found." diagnostic.
const missingFileCode = 6053;
// TypeScript's "Cannot read file '{0}'." diagnostic.
const unreadableFileCode = 5083;

// The package a missing `extends` names; relative and absolute paths are the project's own
// mistakes.
function missingPackageBase(diagnostic: NativeDiagnostic): string | undefined {
  const missing = /'([^']+)'/.exec(diagnostic.text)?.[1];
  if (diagnostic.code === unreadableFileCode) {
    return missing !== undefined && isGeneratedConfigPath(missing) ? missing : undefined;
  }
  if (diagnostic.code !== missingFileCode) return undefined;
  return missing !== undefined && !/^(?:\.|\/|[a-z]:)/i.test(missing) ? missing : undefined;
}

// TypeScript 7 removed `baseUrl`, so its mapping moves into `paths`, as in the TypeScript 7
// migration. The parser has already resolved `baseUrl` against the config that declared it, even
// through `extends`, and earlier compilers resolve every `paths` target against it; absolute
// targets keep that meaning wherever `paths` was declared. Bare imports that match no pattern still
// looked in `baseUrl`, which a catch-all pattern keeps, since the longest matching pattern wins.
// The config on disk is left untouched.
function withoutBaseUrl(options: CompilerOptions): CompilerOptions {
  if (options.baseUrl === undefined) return options;
  const { baseUrl, ...rest } = options;
  const fromBaseUrl = (target: string) => normalizeSlashes(path.resolve(String(baseUrl), target));
  const paths: Record<string, string[]> = { '*': [fromBaseUrl('*')] };
  for (const [pattern, targets] of Object.entries(options.paths ?? {})) paths[pattern] = targets.map(fromBaseUrl);
  return { ...rest, paths };
}

// TypeScript 7 rejects these options only to force their removal; dropping a value that is off, or
// that only shaped emit, leaves the types the rules read unchanged. `esModuleInterop` and
// `allowSyntheticDefaultImports` off only turn default imports of CommonJS modules from errors into
// the module type, which TypeScript 7 always does.
const removedWhenOff: (keyof CompilerOptions)[] = ['esModuleInterop', 'allowSyntheticDefaultImports', 'alwaysStrict'];
const removedWhenSet: (keyof CompilerOptions)[] = ['downlevelIteration', 'outFile'];
// Rejected as unknown options. `keyofStringsOnly` is absent because it changes the type of `keyof`.
const unknownOptionsWithoutEffect = new Set([
  'importsNotUsedAsValues',
  'preserveValueImports',
  'suppressImplicitAnyIndexErrors',
  'suppressExcessPropertyErrors',
  'noStrictGenericChecks',
  'noImplicitUseStrict',
  'charset',
  'out',
]);
const unknownOptionCode = 5023;
// TypeScript's ES5 target, which the TypeScript 7 enum no longer lists.
const es5Target = 1;
const es2015Target = 2;

function isIgnorableUnknownOption(diagnostic: NativeDiagnostic): boolean {
  if (diagnostic.code !== unknownOptionCode) return false;
  const option = /'([^']+)'/.exec(diagnostic.text)?.[1];
  return option !== undefined && unknownOptionsWithoutEffect.has(option);
}

// Whether a config diagnostic stops the scan. TS18003 (no inputs) and TS18002 (empty files list) are tolerated
// when the final source count decides it.
function isBlockingConfigError(
  diagnostic: NativeDiagnostic,
  { toleratesNoInputs, toleratesEmptyFilesList }: { toleratesNoInputs?: boolean; toleratesEmptyFilesList?: boolean },
): boolean {
  if (isIgnorableUnknownOption(diagnostic)) return false;
  if (diagnostic.code === noInputsCode) return !toleratesNoInputs;
  if (diagnostic.code === emptyFilesListCode) return !toleratesEmptyFilesList;
  return true;
}

// `node10` ignores package `exports`, as do the other choices TypeScript 7 offers except `bundler`,
// which keeps node10's extensionless and directory-index imports and accepts `module` commonjs,
// preserve and es2015+, so a commonjs project keeps its `module`. `nodenext` would also demand
// `module: nodenext` and import extensions.
// AMD, UMD and System are swapped for ESNext only beside an explicit node10, whose resolution they do not change;
// without it they implied `classic`, which stays rejected. ES5 only moves to ES2015 when `lib` is
// explicit, because the target otherwise picks the default libraries that the rules' types come
// from.
function withoutRemovedOptions(
  options: CompilerOptions,
  { ModuleKind, ModuleResolutionKind }: Pick<NativeBinding, 'ModuleKind' | 'ModuleResolutionKind'>,
): CompilerOptions {
  const result = { ...options };
  for (const name of removedWhenOff) if (result[name] === false) delete result[name];
  for (const name of removedWhenSet) delete result[name];
  if (result.moduleResolution === ModuleResolutionKind.Node10) {
    result.moduleResolution = ModuleResolutionKind.Bundler;
    const needsModernModule =
      result.module !== undefined && [ModuleKind.AMD, ModuleKind.UMD, ModuleKind.System].includes(result.module);
    if (needsModernModule) result.module = ModuleKind.ESNext;
  }
  if (result.target === es5Target && result.lib !== undefined) result.target = es2015Target;
  return result;
}

export { isBlockingConfigError, missingPackageBase, missingTypeLibraryCode, withoutBaseUrl, withoutRemovedOptions };
