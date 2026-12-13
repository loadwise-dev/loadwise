import type { ImpactLevel } from '../shared/types.js';

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const knownRules = new Set<string>([
  'arguments-object',
  'data-access-boundary',
  'deep-control-flow',
  'dependency-cycle',
  'deprecated-node-api',
  'double-type-assertion',
  'duplicate-implementation',
  'explicit-any',
  'file-placement',
  'focused-test-committed',
  'folder-boundary',
  'high-branch-complexity',
  'large-class',
  'large-module',
  'long-parameter-list',
  'node-callback-api',
  'python-interactive-debugger',
  'query-mutates-state',
  'redundant-promise-wrapper',
  'stray-console',
  'then-chain-in-async',
  'ts-suppression-without-reason',
  'tsconfig-strict-disabled',
  'unreferenced-file',
  'unsafe-wide-type',
  'unused-dependency',
  'unused-export',
  'unused-import',
  'unused-local-function',
  'unused-local-variable',
  'var-declaration',
]);

// Impact levels (see lib/shared/reporting/impact-levels.ts) for every rule id a maintainability finding can
// carry. README
// criteria: high is a cycle that changes load-time behaviour, medium significant maintainability
// debt, low readability.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const impactByRule: Record<string, ImpactLevel> = {
  'arguments-object': 'low',
  'data-access-boundary': 'medium',
  'deep-control-flow': 'low',
  'dependency-cycle': 'high',
  'deprecated-node-api': 'medium',
  'double-type-assertion': 'low',
  'duplicate-implementation': 'medium',
  'explicit-any': 'low',
  'file-placement': 'low',
  'focused-test-committed': 'medium',
  'folder-boundary': 'medium',
  'high-branch-complexity': 'medium',
  'large-class': 'low',
  'large-module': 'low',
  'long-parameter-list': 'low',
  'node-callback-api': 'low',
  'python-interactive-debugger': 'medium',
  'query-mutates-state': 'medium',
  'redundant-promise-wrapper': 'low',
  'stray-console': 'low',
  'syntax-error': 'medium',
  'then-chain-in-async': 'low',
  'ts-suppression-without-reason': 'low',
  'tsconfig-strict-disabled': 'medium',
  'unreferenced-file': 'low',
  'unsafe-wide-type': 'low',
  'unused-dependency': 'low',
  'unused-export': 'low',
  'unused-import': 'low',
  'unused-local-function': 'low',
  'unused-local-variable': 'low',
  'var-declaration': 'low',
};

// One-line summaries of every rule above, used where a rule needs a fixed name (SARIF
// shortDescription) rather than the per-site finding message. The README row for each rule has the
// full evidence.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const descriptionByRule: Record<string, string> = {
  'arguments-object': 'A function reads the arguments object instead of declaring a rest parameter.',
  'data-access-boundary': 'A file outside the approved paths imports a configured database driver or ORM.',
  'deep-control-flow': 'Control structures are nested four levels deep.',
  'dependency-cycle': 'An eager chain of internal imports leads back to the module it started from.',
  'deprecated-node-api': 'A deprecated Node.js API is used: new Buffer(), url.parse() or fs.exists().',
  'double-type-assertion': 'A value is cast through unknown or any to a second type, bypassing the type checker.',
  'duplicate-implementation': 'Substantial functions share the same implementation.',
  'explicit-any': 'An explicit any type turns off type checking for a value.',
  'file-placement': 'A file with a configured suffix sits outside its allowed folders.',
  'focused-test-committed':
    'A committed .only, only: true, fit or fdescribe can make the test runner skip other tests.',
  'folder-boundary': 'An import crosses a folder boundary the team declared.',
  'high-branch-complexity': 'A function scores at least 15 by default or exceeds the configured maxComplexity limit.',
  'large-class':
    'A class has more methods, accessors, constructors or function-valued fields than the configured limit.',
  'large-module': 'A file has more lines of code than the configured limit.',
  'long-parameter-list': 'A function takes more positional parameters than the configured limit.',
  'node-callback-api': 'A Node.js fs, dns, crypto or zlib API is called with a callback instead of its promise form.',
  'python-interactive-debugger': 'A Python call enters an interactive debugger in production source.',
  'query-mutates-state': 'A method marked @maintainabilityQuery writes through this.',
  'redundant-promise-wrapper': 'A new Promise only forwards another promise to resolve and reject.',
  'stray-console': 'A console call in production code bypasses the logger, so its output has no level or structure.',
  'syntax-error': 'A native parser could not read the file, so it is skipped and listed and the scan exits 2.',
  'then-chain-in-async': 'An async function awaits or returns a .then() chain instead of using await.',
  'ts-suppression-without-reason': 'A @ts-ignore, @ts-expect-error or @ts-nocheck directive has no explanation.',
  'tsconfig-strict-disabled': 'A tsconfig turns off strict type checking.',
  'unreferenced-file': 'A source file that nothing imports and that is not an entry point.',
  'unsafe-wide-type': 'A Function, Object or {} type accepts almost any value, so the compiler checks little.',
  'unused-dependency': 'An installed runtime dependency has no references in a private project.',
  'unused-export': 'An export that no scanned file imports.',
  'unused-import': 'An imported name is never used in the file.',
  'unused-local-function': 'A private function declaration has no references.',
  'unused-local-variable': 'A local variable is assigned but never read.',
  'var-declaration': 'A var declaration in a module or TypeScript file, where let or const would be block-scoped.',
};

// Results depend on imports, exports, or bodies from the whole project.
const crossFileRules = ['duplicate-implementation', 'unreferenced-file', 'unused-dependency', 'unused-export'];
const partiallyCheckedRules = ['dependency-cycle'];

export { knownRules, impactByRule, descriptionByRule, crossFileRules, partiallyCheckedRules };
