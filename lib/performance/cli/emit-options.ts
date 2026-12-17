import type { CompilerOptions } from 'typescript';

// Loadwise never emits, so these options only add emit-time checks (a file outside `rootDir`,
// declaration output without `declaration`, ...) that would stop a scan. None of them changes the
// types the rules read.
const emitOnlyOptions = [
  'rootDir',
  'outDir',
  'outFile',
  'declaration',
  'declarationDir',
  'declarationMap',
  'emitDeclarationOnly',
  'isolatedDeclarations',
  'composite',
  'incremental',
  'tsBuildInfoFile',
  'sourceMap',
  'inlineSourceMap',
  'inlineSources',
  'sourceRoot',
  'mapRoot',
  'noEmitOnError',
] as const satisfies readonly (keyof CompilerOptions)[];

// TypeScript 6 removed these TypeScript 5 options and stops the whole program over them, even under
// `ignoreDeprecations`. They only silence errors or shape emit, so dropping them leaves the types the
// rules read unchanged. `keyofStringsOnly` stays: it changes the type of `keyof`.
const removedOptionsWithoutEffect = [
  'importsNotUsedAsValues',
  'preserveValueImports',
  'suppressImplicitAnyIndexErrors',
  'suppressExcessPropertyErrors',
  'noStrictGenericChecks',
  'noImplicitUseStrict',
  'charset',
  'out',
];

function withoutEmitOptions(options: CompilerOptions): CompilerOptions {
  const result = { ...options };
  for (const name of emitOnlyOptions) delete result[name];
  for (const name of removedOptionsWithoutEffect) delete result[name];
  return result;
}

export { withoutEmitOptions };
