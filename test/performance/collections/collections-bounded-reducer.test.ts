import assert from 'node:assert/strict';
import path from 'node:path';
import { test } from 'node:test';
import { lint, withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import type { ProgramAdapter } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';
import { reasonOf } from '../../types/finding-reason.js';
import { sourceFileOf } from '../../types/program-files.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { tempProject } from '../../shared/temp-project.js';

function copyingReducers(source: string) {
  return lint(source).filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
}

test('reducers over a small fixed set of own object properties do not report growing copies', () => {
  const findings = copyingReducers(`
    function options(port: number) {
      Object.entries({ host: 'localhost', port, tls: true, a: 1, b: 2, c: 3, d: 4, e: 5, f: 6 })
        .reduce<Record<string, unknown>>((result, [key, value]) => {
        if (value !== undefined) return { ...result, [key]: value };
        return result;
      }, {});
      Object.keys({ host: 'localhost', port }).reduce<string[]>((list, key) => [...list, key], []);
      Object.values({ host: 'localhost', port }).reduce<unknown[]>((list, value) => [...list, value], []);
    }
  `);
  assert.equal(findings.length, 0);
});

test('reducers still report when the object source or enumeration is not statically bounded', () => {
  const findings = copyingReducers(`
    function options(options: Record<string, number>, key: string) {
      Object.keys(options).reduce<string[]>((list, name) => [...list, name], []);
      Object.keys({ ...options }).reduce<string[]>((list, name) => [...list, name], []);
      Object.keys({ [key]: 1 }).reduce<string[]>((list, name) => [...list, name], []);
      Object.keys({ a: 1, b: 2, c: 3, d: 4, e: 5, f: 6, g: 7, h: 8, i: 9,
        j: 10, k: 11, l: 12, m: 13, n: 14, o: 15, p: 16, q: 17 })
        .reduce<string[]>((list, name) => [...list, name], []);
    }
    function custom(names: string[]) {
      const Object = { keys(_input: object) { return names; } };
      Object.keys({ a: 1 }).reduce<string[]>((list, name) => [...list, name], []);
    }
  `);
  assert.equal(findings.length, 5);
});

test('reducers still report when the same file replaces the built-in enumeration method', () => {
  const findings = copyingReducers(`
    function options(names: string[]) {
      Object.keys = () => names;
      return Object.keys({ a: 1 }).reduce<string[]>((list, name) => [...list, name], []);
    }
  `);
  assert.equal(findings.length, 1);
});

function reducerContexts(source: string, files: FileMap = {}) {
  return lint(source, files)
    .filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator')
    .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]);
}

test('reducers over a constant lookup table or a const-asserted short list are contextual', () => {
  const files = {
    'constants.ts': [
      "export const LANGUAGE_CODES = ['de', 'en', 'fr', 'es', 'it', 'nl', 'pl', 'pt', 'ja', 'ko', 'zh'] as const;",
      'export const HEADER_CONFIG: Record<string, { required: boolean }> = { a: { required: true }, b: { required: false } };',
    ].join('\n'),
  };
  const source = [
    "import { LANGUAGE_CODES, HEADER_CONFIG } from './constants';",
    'export const instances = LANGUAGE_CODES.reduce((acc, code) => ({ ...acc, [code]: code }), {});',
    'export const headers = Object.entries(HEADER_CONFIG).reduce((acc, [name, header]) => ({ ...acc, [name]: header }), {});',
  ].join('\n');
  assert.deepEqual(reducerContexts(source, files), [
    [2, true],
    [3, true],
  ]);
});

test('a configuration-like name alone does not cap an accumulator reducer', () => {
  const source = [
    'export function copy(filters: string[], input: { options: string[] }, fixed: readonly [string, string]) {',
    '  const exact = fixed.reduce<string[]>((result, entry) => [...result, entry], []);',
    '  const named = filters.reduce<string[]>((result, entry) => [...result, entry], []);',
    '  const property = input.options.reduce<string[]>((result, entry) => [...result, entry], []);',
    '  return { exact, named, property };',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [2, true],
    [3, false],
    [4, false],
  ]);
});

test('reducers over a growing list stay reported at default level beside the bounded shapes', () => {
  const files = { 'constants.ts': 'export const HEADER_CONFIG: Record<string, number> = { a: 1 };' };
  const source = [
    "import { HEADER_CONFIG } from './constants';",
    'export function grow(ids: string[]) {',
    '  Object.keys(HEADER_CONFIG).push("x");',
    '  return ids.reduce((acc, id) => ({ ...acc, [id]: true }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source, files), [[4, false]]);
});

test('reducers over the entries of a small declared object type are contextual', () => {
  const source = [
    'interface Channels { email?: boolean; sms?: boolean; push?: boolean }',
    'export function toPreferences(channels: Channels) {',
    '  return Object.entries(channels).reduce((acc, [channel, enabled]) => ({ ...acc, [channel]: { enabled } }), {});',
    '}',
    'export function toIndexed(channels: Record<string, boolean>) {',
    '  return Object.entries(channels).reduce((acc, [channel, enabled]) => ({ ...acc, [channel]: { enabled } }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [3, true],
    [6, false],
  ]);
});

test('reducers over the arguments of a param decorator are contextual', () => {
  const source = [
    'declare function createParamDecorator(factory: (data: string[] | undefined, context: unknown) => unknown): unknown;',
    'export const Pick = createParamDecorator((data, context) => {',
    '  if (!data) return undefined;',
    '  return data.reduce((prev, curr) => ({ ...prev, [curr]: curr }), {});',
    '});',
    'export function pickAll(keys: string[]) {',
    '  return keys.reduce((prev, curr) => ({ ...prev, [curr]: curr }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [4, true],
    [7, false],
  ]);
});

test('reducers in a test source are contextual while server sources stay reported', () => {
  const source =
    'export const index = (names: string[]) => names.reduce((acc, name) => ({ ...acc, [name]: name }), {});';
  const contexts = (fileName: string) =>
    withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) =>
      analyzeFile(program, sourceFileOf(program, packagePath('test/performance/virtual-project', fileName)))
        .filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator')
        .map(({ contextualReason }) => Boolean(contextualReason)),
    );
  assert.deepEqual(contexts('helpers.spec.ts'), [true]);
  assert.deepEqual(contexts('service.ts'), [false]);
});

test('a top-level reduce runs once at module load and is contextual, while the same reduce in a function still reports', () => {
  const findings = copyingReducers(`
    declare const exportedNames: string[];
    export const atLoad = exportedNames.reduce<Record<string, boolean>>((acc, name) => ({ ...acc, [name]: true }), {});
    export function perRequest(names: string[]) {
      return names.reduce<Record<string, boolean>>((acc, name) => ({ ...acc, [name]: true }), {});
    }
  `);
  const [atLoad, perRequest] = findings;
  assert.match(reasonOf(atLoad), /once when the module loads/);
  assert.equal(perRequest.contextualReason, undefined);
});

test('a reduce in a JSX component module is contextual, while the same reduce in a server module still reports', () => {
  const source =
    'export const index = (names: string[]) => names.reduce((acc, name) => ({ ...acc, [name]: name }), {});';
  const contexts = (fileName: string) =>
    withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) =>
      analyzeFile(program, sourceFileOf(program, packagePath('test/performance/virtual-project', fileName)))
        .filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator')
        .map(({ contextualReason }) => Boolean(contextualReason)),
    );
  assert.deepEqual(contexts('Panel.tsx'), [true]);
  assert.deepEqual(contexts('panel.ts'), [false]);
});

test('a reduce whose object accumulator is typed with fixed named keys is contextual, while an indexed accumulator still reports', () => {
  const source = [
    "enum Channel { Email = 'email', Sms = 'sms' }",
    'type ChannelSettings = Record<Channel, { enabled: boolean }>;',
    'export function toSettings(entries: [string, boolean][]) {',
    '  return entries.reduce((acc, [channel, enabled]) => ({ ...acc, [channel]: { enabled } }), {} as ChannelSettings);',
    '}',
    'export function toIndexed(entries: [string, boolean][]) {',
    '  return entries.reduce<Record<string, boolean>>((acc, [channel, enabled]) => ({ ...acc, [channel]: enabled }), {});',
    '}',
    'export function toUntyped(names: string[]) {',
    '  return names.reduce((acc, name) => ({ ...acc, [name]: true }), {});',
    '}',
    'export function toList(names: string[]) {',
    '  return names.reduce((acc, name) => [...acc, name], [] as string[]);',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [4, true],
    [7, false],
    [10, false],
    [13, false],
  ]);
});

test('a reduce whose accumulator type mixes named keys with an index signature still reports', () => {
  const source = [
    'interface Totals { count: number; [key: string]: number }',
    'export function toTotals(names: string[]) {',
    '  return names.reduce((acc, name) => ({ ...acc, [name]: 1 }), { count: 0 } as Totals);',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [[3, false]]);
});

test('a reduce over the properties of a JSON Schema object is contextual, while other property maps still report', () => {
  const source = [
    'type SchemaDto = { type?: string; required?: string[]; properties?: Record<string, SchemaDto | boolean> };',
    'type Lookup = { properties?: Record<string, number> };',
    'export function defaults(schema: SchemaDto | boolean) {',
    "  const properties = typeof schema === 'object' ? (schema.properties ?? {}) : {};",
    '  return Object.keys(properties).reduce((acc, key) => ({ ...acc, [key]: null }), {});',
    '}',
    'export function direct(schema: SchemaDto) {',
    '  return Object.entries(schema.properties ?? {}).reduce((acc, [key]) => ({ ...acc, [key]: null }), {});',
    '}',
    'export function indexed(lookup: Lookup) {',
    '  return Object.keys(lookup.properties ?? {}).reduce((acc, key) => ({ ...acc, [key]: null }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [5, true],
    [8, true],
    [11, false],
  ]);
});

test('a reducer over a parameter is contextual only when every project caller passes a short array literal', () => {
  const files = {
    'callers.ts': [
      "import { optionKeys, pickKeys } from './main';",
      "export const posts = optionKeys({}, ['include', 'fields', 'formats']);",
      "export const pages = optionKeys({}, ['include']);",
      "export const fixed = pickKeys(['a', 'b']);",
      'export function fromRequest(names: string[]) { return pickKeys(names); }',
    ].join('\n'),
  };
  const source = [
    'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
    '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});',
    '}',
    'export function pickKeys(names: string[]) {',
    '  return names.reduce((memo, name) => ({ ...memo, [name]: true }), {});',
    '}',
    'export function uncalledKeys(names: string[]) {',
    '  return names.reduce((memo, name) => ({ ...memo, [name]: true }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source, files), [
    [2, true],
    [5, false],
    [8, false],
  ]);
  const renamed = {
    ...files,
    'renamed.ts': [
      "import { optionKeys as keysOf } from './main';",
      'export function fromRequest(names: string[]) { return keysOf({}, names); }',
    ].join('\n'),
  };
  assert.deepEqual(reducerContexts(source, renamed), [
    [2, false],
    [5, false],
    [8, false],
  ]);
});

test('a direct alias of a reducer function keeps it default, while a call result is not a rename', () => {
  const source = [
    'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
    '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});',
    '}',
  ].join('\n');
  const callers = {
    'callers.ts': [
      "import { optionKeys } from './main';",
      "export const posts = optionKeys({}, ['include', 'fields']);",
      "const pages = optionKeys({}, ['include']);",
      'const continued = optionKeys',
      "  ({}, ['fields']);",
      'const isFunction = optionKeys',
      '  instanceof Function;',
      'const hasKey = optionKeys',
      '  in {};',
      'const ratio = optionKeys',
      '  / 2;',
      'export { pages, continued, isFunction, hasKey, ratio };',
    ].join('\n'),
  };
  assert.deepEqual(reducerContexts(source, callers), [[2, true]]);
  const aliases = [
    'const other = optionKeys;',
    'let other = optionKeys',
    'var other = optionKeys;',
    'const other: typeof optionKeys = optionKeys;',
    'const other = optionKeys // shorter name',
    'const other = optionKeys /* shorter name */;',
    'const unrelated = 1, other = optionKeys;',
  ];
  for (const alias of aliases) {
    const aliased = {
      ...callers,
      'aliased.ts': [
        "import { optionKeys } from './main';",
        alias,
        'export function fromRequest(names: string[]) { return other({}, names); }',
      ].join('\n'),
    };
    assert.deepEqual(reducerContexts(source, aliased), [[2, false]], alias);
  }
});

test('a reducer in a method whose string-literal name holds regex metacharacters is still analyzed', () => {
  const source = [
    'export class Keys {',
    "  'pick[keys'(names: string[]) {",
    '    return names.reduce((memo, name) => ({ ...memo, [name]: true }), {});',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [[3, false]]);
});

test('a reducer over a parameter is contextual when all callers in a sibling jsconfig use CommonJS require with short lists', async (context) => {
  const tsconfig = JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'commonjs', types: [] },
    include: ['utils/**/*.ts'],
  });
  const jsconfig = JSON.stringify({
    compilerOptions: { checkJs: true, module: 'commonjs', target: 'ES2022', moduleResolution: 'node' },
    include: ['endpoints/**/*.js'],
  });
  const cacheKeys = [
    'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
    '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});',
    '}',
  ].join('\n');
  const pagesJs = [
    "const { optionKeys } = require('../utils/cache-keys');",
    "export function read(frame) { return optionKeys(frame, ['include', 'fields', 'formats']); }",
  ].join('\n');
  const postsJs = [
    "const { optionKeys } = require('../utils/cache-keys');",
    "export function browse(frame) { return optionKeys(frame, ['include', 'filter', 'fields', 'formats']); }",
  ].join('\n');
  const isNative = process.env.PERF_CHECK_TEST_NATIVE === '1';
  const scan = isNative
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;

  const cleanRoot = tempProject(context, {
    'tsconfig.json': tsconfig,
    'jsconfig.json': jsconfig,
    'utils/cache-keys.ts': cacheKeys,
    'endpoints/pages.js': pagesJs,
    'endpoints/posts.js': postsJs,
  });
  const cleanResult = scan({ project: [path.join(cleanRoot, 'tsconfig.json')], files: [] });
  assert.ok('findings' in cleanResult);
  const cleanFinding = cleanResult.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(cleanFinding);
  assert.ok(
    cleanFinding.contextualReason,
    'expected contextual finding when sibling jsconfig callers pass short lists',
  );

  const unboundedRoot = tempProject(context, {
    'tsconfig.json': tsconfig,
    'jsconfig.json': jsconfig,
    'utils/cache-keys.ts': cacheKeys,
    'endpoints/pages.js': pagesJs,
    'endpoints/posts.js': [
      "const { optionKeys } = require('../utils/cache-keys');",
      'export function browse(frame, names) { return optionKeys(frame, names); }',
    ].join('\n'),
  });
  const unboundedResult = scan({ project: [path.join(unboundedRoot, 'tsconfig.json')], files: [] });
  assert.ok('findings' in unboundedResult);
  const unboundedFinding = unboundedResult.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(unboundedFinding);
  assert.equal(
    Boolean(unboundedFinding.contextualReason),
    false,
    'expected default finding when sibling jsconfig caller passes unbounded variable',
  );

  const renamedRoot = tempProject(context, {
    'tsconfig.json': tsconfig,
    'jsconfig.json': jsconfig,
    'utils/cache-keys.ts': cacheKeys,
    'endpoints/pages.js': pagesJs,
    'endpoints/posts.js': [
      "const { optionKeys: keysOf } = require('../utils/cache-keys');",
      'export function browse(frame, names) { return keysOf(frame, names); }',
    ].join('\n'),
  });
  const renamedResult = scan({ project: [path.join(renamedRoot, 'tsconfig.json')], files: [] });
  assert.ok('findings' in renamedResult);
  const renamedFinding = renamedResult.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(renamedFinding);
  assert.equal(
    Boolean(renamedFinding.contextualReason),
    false,
    'expected default finding when sibling jsconfig caller renames via CommonJS destructuring',
  );

  const quotedRenameRoot = tempProject(context, {
    'tsconfig.json': tsconfig,
    'jsconfig.json': jsconfig,
    'utils/cache-keys.ts': cacheKeys,
    'endpoints/pages.js': pagesJs,
    'endpoints/posts.js': [
      "const { 'optionKeys': keysOf } = require('../utils/cache-keys');",
      'export function browse(frame, names) { return keysOf(frame, names); }',
    ].join('\n'),
  });
  const quotedRenameResult = scan({ project: [path.join(quotedRenameRoot, 'tsconfig.json')], files: [] });
  assert.ok('findings' in quotedRenameResult);
  const quotedRenameFinding = quotedRenameResult.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(quotedRenameFinding);
  assert.equal(
    Boolean(quotedRenameFinding.contextualReason),
    false,
    'expected default finding when a sibling jsconfig caller renames through a quoted destructuring key',
  );
});

test('a jsconfig without allowJs still supplies its JavaScript callers', async (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'commonjs', types: [] },
      include: ['utils/**/*.ts'],
    }),
    'jsconfig.json': JSON.stringify({ compilerOptions: { module: 'commonjs' }, include: ['endpoints/**/*.js'] }),
    'utils/cache-keys.ts': [
      'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
      '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});',
      '}',
    ].join('\n'),
    'endpoints/pages.js': [
      "const { optionKeys } = require('../utils/cache-keys');",
      "export function read(frame) { return optionKeys(frame, ['include', 'fields']); }",
    ].join('\n'),
  });
  const isNative = process.env.PERF_CHECK_TEST_NATIVE === '1';
  const scan = isNative
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;
  const result = scan({ project: [path.join(root, 'tsconfig.json')], files: [] });
  assert.ok('findings' in result);
  const finding = result.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(finding);
  assert.ok(finding.contextualReason, 'expected the jsconfig short-list caller to make the finding contextual');
});

test('a sibling jsconfig caller hidden by an alias or an export list keeps a reducer default', async (context) => {
  const tsconfig = JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'commonjs', types: [] },
    include: ['utils/**/*.ts'],
  });
  const jsconfig = (extra: Record<string, unknown> = {}) =>
    JSON.stringify({
      compilerOptions: { checkJs: true, module: 'commonjs', target: 'ES2022', moduleResolution: 'node', ...extra },
      include: ['endpoints/**/*.js'],
    });
  const reducer = '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});';
  const exportedKeys = [
    'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
    reducer,
    '}',
  ].join('\n');
  const pagesJs = [
    "const { optionKeys } = require('../utils/cache-keys');",
    "export function read(frame) { return optionKeys(frame, ['include', 'fields', 'formats']); }",
  ].join('\n');
  const variants = [
    {
      label: 'a computed destructuring key',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs:
        "const { ['optionKeys']: keysOf } = require('../utils/cache-keys');\nexport function browse(frame, names) { return keysOf(frame, names); }",
    },
    {
      label: 'a required property stored in a local',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs:
        "const keysOf = require('../utils/cache-keys').optionKeys;\nexport function browse(frame, names) { return keysOf(frame, names); }",
    },
    {
      // `noResolve` leaves the require untyped, so only the file path ties the caller to the declaration.
      label: 'an export list with an untyped require',
      cacheKeys: [
        'function optionKeys(frame: Record<string, unknown>, options: string[]) {',
        reducer,
        '}',
        'export { optionKeys };',
      ].join('\n'),
      jsconfig: jsconfig({ noResolve: true }),
      postsJs:
        "const { optionKeys } = require('../utils/cache-keys');\nexport function browse(frame, names) { return optionKeys(frame, names); }",
    },
    {
      label: 'a multiline required property alias',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        'const keysOf =',
        "  require('../utils/cache-keys')",
        '    .optionKeys;',
        'export function browse(frame, names) { return keysOf(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a bracket required property alias',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        "const keysOf = require('../utils/cache-keys')['optionKeys'];",
        'export function browse(frame, names) { return keysOf(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a variable computed destructuring key',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        "const key = 'optionKeys';",
        "const { [key]: keysOf } = require('../utils/cache-keys');",
        'export function browse(frame, names) { return keysOf(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a destructured local require',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig({ noResolve: true }),
      postsJs: [
        "const utils = require('../utils/cache-keys');",
        'const { optionKeys } = utils;',
        'export function browse(frame, names) { return optionKeys(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a bare package require',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        "const { optionKeys } = require('cache-keys');",
        'export function browse(frame, names) { return optionKeys(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a same-named required property',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig({ noResolve: true }),
      postsJs: [
        "const optionKeys = require('../utils/cache-keys').optionKeys;",
        'export function browse(frame, names) { return optionKeys(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'an optional call',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        "const { optionKeys } = require('../utils/cache-keys');",
        'export function browse(frame, names) { return optionKeys?.(frame, names); }',
      ].join('\n'),
    },
  ];
  const isNative = process.env.PERF_CHECK_TEST_NATIVE === '1';
  const scan = isNative
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;
  for (const variant of variants) {
    const root = tempProject(context, {
      'tsconfig.json': tsconfig,
      'jsconfig.json': variant.jsconfig,
      'utils/cache-keys.ts': variant.cacheKeys,
      'endpoints/pages.js': pagesJs,
      'endpoints/posts.js': variant.postsJs,
    });
    const result = scan({ project: [path.join(root, 'tsconfig.json')], files: [] });
    assert.ok('findings' in result);
    const finding = result.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
    assert.ok(finding, variant.label);
    assert.equal(Boolean(finding.contextualReason), false, `expected default finding for ${variant.label}`);
  }
});
