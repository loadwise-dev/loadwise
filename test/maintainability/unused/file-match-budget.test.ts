import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import {
  fileMatchImports,
  fileMatchLoad,
  fileMatchSite,
} from '../../../lib/maintainability/unused/module-usage-file-match.js';
import { assertLinearTime } from '../../shared/linear-time.js';
import type { FileMatch } from '../../../lib/maintainability/unused/module-usage-file-match.js';
import type { ModuleUsage } from '../../../lib/maintainability/types/module-usage.js';

const callerFile = 'src/index.ts';
const sixteenBranches = Array.from({ length: 16 }, (_, index) => `a${index}`).join('|');

function loadOf(pattern: string) {
  const source = ts.createSourceFile(
    callerFile,
    `require.context('./', true, ${pattern});`,
    ts.ScriptTarget.Latest,
    true,
  );
  const statement = source.statements[0];
  assert.ok(statement && ts.isExpressionStatement(statement) && ts.isCallExpression(statement.expression));
  return fileMatchLoad(statement.expression, callerFile);
}

// A pattern outside the budget is not run; its call stays a site scoped to its directory.
function isNotRun(load: ReturnType<typeof loadOf>): boolean {
  return typeof load === 'object' && load.kind === 'unmatched';
}

function importsOf(fileMatch: FileMatch, files: readonly string[], ...additional: FileMatch[]) {
  const usage: ModuleUsage = {
    imports: [],
    unresolved: [],
    reexports: [],
    executable: false,
    reportsCliFailure: false,
    exports: [],
    dynamicUnresolved: [fileMatch, ...additional].map((match, index) =>
      fileMatchSite({ line: index + 1, column: 1 }, callerFile, match),
    ),
    exportEquals: false,
  };
  return fileMatchImports(
    [callerFile, ...files.map((file) => `src/${file}`)],
    [usage, ...files.map(() => ({ ...usage, dynamicUnresolved: [] }))],
  );
}

test('common require.context patterns stay inside the backtracking budget', () => {
  const patterns = [
    '/\\.stories\\.(js|jsx|ts|tsx|mdx)$/',
    '/^\\.\\/.*\\.vue$/',
    '/\\.(test|spec)\\.[jt]sx?$/',
    '/.*\\.vue$/',
    '/components\\/.*\\/index\\.js$/',
    '/\\.(?:js|ts)x?$/',
    '/^\\.\\/[a-z]{2}\\.json$/',
  ];
  for (const pattern of patterns) assert.equal(isNotRun(loadOf(pattern)), false, pattern);
});

test('only quantifiers outside unescaped character-class delimiters count against the budget', () => {
  const pattern = String.raw`/^[\][*+?()|]+$/`;
  const load = loadOf(pattern);
  assert.ok(typeof load === 'object' && load.kind === 'context');
  assert.equal(isNotRun(loadOf(String.raw`/^\[a*b*c*$/`)), true);
  assert.equal(isNotRun(loadOf('/^[ab]a*b*c*$/')), true);
  assert.equal(isNotRun(loadOf('/^[z-a]$/')), true);
});

test('variable-length and optional quantifiers are limited, fixed repeats and group syntax are not', () => {
  const rejected = [
    '/^\\.\\/.{0,30}.{0,30}.{0,30}!$/',
    '/^\\.\\/(a|b)?(a|b)?(a|b)?(a|b)?.*.*!$/',
    '/^a?a?a?a?$/',
    '/^x*?y+?z*$/',
    '/.*.*.?.?.?Z/',
    '/a.*|^b.*c.*/',
    `/^.*.*(${sixteenBranches})(${sixteenBranches})(${sixteenBranches})x?y?z?!$/`,
  ];
  for (const pattern of rejected) assert.equal(isNotRun(loadOf(pattern)), true, pattern);
  const accepted = [
    '/^\\.\\/.{0,30}.{0,30}x$/',
    '/^\\.\\/.*.*x?y?z?$/',
    '/^(js|jsx|ts|tsx|mdx)$/',
    '/^.*.*x?/',
    '/^(?:a|b)(?<name>c)x*?y+?$/',
    '/^[a-z]{2}[0-9]{1,1}a{0,1}$/',
    '/^a{2}b{3}c{4}d{5}$/',
  ];
  for (const pattern of accepted) assert.equal(isNotRun(loadOf(pattern)), false, pattern);
});

test('adjacent bounded terms are not run against a very long path', () => {
  const load = loadOf(`/^\\.\\/${'.{0,30}'.repeat(2)}x$/`);
  assert.ok(typeof load === 'object' && load.kind === 'context');
  assertLinearTime((scale) => {
    importsOf(load, [`${'a'.repeat(Math.round(20_000 * scale))}.ts`]);
  }, 'bounded terms');
  assert.equal(importsOf(load, [`${'a'.repeat(5000)}.ts`]).length, 1);
});

test('overlapping patterns import a file once and still include files unique to later calls', () => {
  const imports = importsOf(
    { kind: 'glob', include: ['src/views/*.ts'], exclude: ['src/views/detail.ts'] },
    ['views/home.ts', 'views/detail.ts', 'other.ts'],
    { kind: 'context', directory: 'src/views', recursive: false },
  );
  assert.deepEqual(imports, [
    { to: 'src/views/home.ts', names: 'all' },
    { to: 'src/views/detail.ts', names: 'all' },
  ]);
});

test('identical pattern calls are matched once, and a lone call does not load its own file', () => {
  const fileMatch: FileMatch = { kind: 'glob', include: ['src/**/*.ts'], exclude: [] };
  const usageWith = (sites: ModuleUsage['dynamicUnresolved']): ModuleUsage => ({
    imports: [],
    unresolved: [],
    reexports: [],
    executable: false,
    reportsCliFailure: false,
    exports: [],
    dynamicUnresolved: sites,
    exportEquals: false,
  });
  const callSites = (file: string) => [1, 2].map((line) => fileMatchSite({ line, column: 1 }, file, fileMatch));
  const callers = Array.from({ length: 50 }, (_, index) => `src/caller${index}.ts`);
  const files = [...callers, 'src/view.ts', 'other/outside.ts'];
  const imports = fileMatchImports(files, [
    ...callers.map((file) => usageWith(callSites(file))),
    usageWith([]),
    usageWith([]),
  ]);
  assert.deepEqual(imports.map(({ to }) => to).sort(), [...callers, 'src/view.ts'].sort());
  const lone = fileMatchImports(
    ['src/caller0.ts', 'src/view.ts'],
    [usageWith(callSites('src/caller0.ts')), usageWith([])],
  );
  assert.deepEqual(
    lone.map(({ to }) => to),
    ['src/view.ts'],
  );
});
