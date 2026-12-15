import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import type { Expression, Identifier, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, ProgramAdapter } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';
import { ts, withSyntax } from '../../../lib/shared/analysis/compiler.js';
import { requireNative } from '../../../lib/performance/engine/native-runtime.js';
import { adaptProgram } from '../../../lib/performance/engine/native-checker.js';
import nativeSyntax from '../../../lib/performance/engine/native-syntax.js';
import { walkNodes } from '../../../lib/reliability/walk.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import {
  declaresGetter,
  declaresIterator,
  declaresSetter,
  effectiveProperty,
  forEachExecutedNode,
  isEffectivelySet,
  isUnshadowedGlobal,
  referencesOf,
  resolveImportedBinding,
  staticFalsy,
  staticTruthy,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../../lib/shared/analysis/ast-semantics.js';
import { requireNativeSourceFile } from '../../types/native-program.js';
import { withProgram } from '../../performance/helpers.js';
import { stableConstValue } from '../../../lib/shared/analysis/stable-const-value.js';

const native = process.env.PERF_CHECK_TEST_NATIVE === '1';
const root = packagePath('test/performance/virtual-project');

const packages = {
  'node_modules/pg/index.d.ts': 'export declare class Pool {}\nexport declare class Client {}\n',
  'node_modules/openai/index.d.ts': 'export default class OpenAI {}\n',
};

function withNativeProgram<Result>(
  source: string,
  files: FileMap,
  callback: (program: ProgramAdapter, sourceFile: SourceFile) => Result,
): Result {
  const { API, ModuleKind, ModuleResolutionKind } = requireNative('typescript/sync');
  const { ScriptTarget } = requireNative('typescript/ast');
  const { createFileSystemWithLib } = requireNative('typescript/fs');
  const entries = Object.entries({ 'main.ts': source, ...files }).map(([name, contents]) => [
    path.join(root, name),
    contents,
  ]);
  const rootFiles = entries
    .filter(([name]) => !name.includes(path.sep + 'node_modules' + path.sep) && /\.[cm]?[jt]sx?$/.test(name))
    .map(([name]) => name);
  const api = new API();
  try {
    const snapshot = api.createSnapshot({
      fileSystem: createFileSystemWithLib(entries),
      createPrograms: [
        {
          rootFiles,
          compilerOptions: {
            target: ScriptTarget.ES2022,
            module: ModuleKind.NodeNext,
            moduleResolution: ModuleResolutionKind.NodeNext,
            strict: true,
            allowJs: true,
            skipLibCheck: true,
            types: [],
            lib: ['es2022'],
          },
        },
      ],
    });
    try {
      const program = snapshot.operation.createdPrograms[0];
      try {
        const adapted = adaptProgram(program, { strict: true });
        return withSyntax(nativeSyntax, () =>
          callback(adapted, requireNativeSourceFile(program, path.join(root, 'main.ts'))),
        );
      } finally {
        program.dispose();
      }
    } finally {
      snapshot.dispose();
    }
  } finally {
    api.close();
  }
}

// Runs `callback` on the engine the test run selected.
function analyze<Result>(
  source: string,
  callback: (sourceFile: SourceFile, checker: CheckerAdapter) => Result,
  files: FileMap = {},
): Result {
  const run = native ? withNativeProgram : withProgram;
  return run(source, files, (program: ProgramAdapter, sourceFile: SourceFile) =>
    callback(sourceFile, program.getTypeChecker()),
  );
}

function nodesOf<Match extends Node>(root: Node, guard: (node: Node) => node is Match): Match[] {
  const found: Match[] = [];
  walkNodes(root, (node) => {
    if (guard(node)) found.push(node);
  });
  return found;
}

function isIdentifier(node: Node): node is Identifier {
  return ts.isIdentifier(node);
}

function identifiersNamed(sourceFile: SourceFile, name: string): Identifier[] {
  return nodesOf(sourceFile, isIdentifier).filter((identifier) => identifier.text === name);
}

function lastIdentifier(sourceFile: SourceFile, name: string): Identifier {
  const found = identifiersNamed(sourceFile, name).at(-1);
  assert.ok(found, `the fixture should use ${name}`);
  return found;
}

function initializerOf(sourceFile: SourceFile, name: string): Expression {
  const declaration = lastIdentifier(sourceFile, name).parent;
  assert.ok(ts.isVariableDeclaration(declaration) && declaration.initializer, `the fixture should declare ${name}`);
  return declaration.initializer;
}

// The initializer of `const value = ...`, the fixture's expression under test.
function valueExpression(sourceFile: SourceFile): Expression {
  return initializerOf(sourceFile, 'value');
}

function valueObject(sourceFile: SourceFile): ObjectLiteralExpression {
  const object = unwrapExpression(valueExpression(sourceFile));
  assert.ok(ts.isObjectLiteralExpression(object), 'the fixture value should be an object literal');
  return object;
}

function bindingOf(source: string, name: string) {
  return analyze(
    source,
    (sourceFile, checker) => resolveImportedBinding(lastIdentifier(sourceFile, name), checker),
    packages,
  );
}

test('resolveImportedBinding follows aliased, default and namespace imports', () => {
  const cases: [string, string, { module: string; exported: string }][] = [
    [
      "import { Pool as PgPool } from 'pg';\nexport const pool = new PgPool();",
      'PgPool',
      { module: 'pg', exported: 'Pool' },
    ],
    [
      "import { test as nodeTest } from 'node:test';\nnodeTest('runs', () => {});",
      'nodeTest',
      { module: 'test', exported: 'test' },
    ],
    [
      "import { default as OpenAI } from 'openai';\nexport const client = new OpenAI();",
      'OpenAI',
      { module: 'openai', exported: 'default' },
    ],
    [
      "import OpenAI from 'openai';\nexport const client = new OpenAI();",
      'OpenAI',
      { module: 'openai', exported: 'default' },
    ],
    ["import * as pg from 'pg';\nexport const pool = new pg.Pool();", 'pg', { module: 'pg', exported: '*' }],
    ["import pg = require('pg');\nexport const pool = new pg.Pool();", 'pg', { module: 'pg', exported: '*' }],
  ];
  for (const [source, name, expected] of cases) assert.deepEqual(bindingOf(source, name), expected, source);
});

test('resolveImportedBinding follows require bindings and const alias chains', () => {
  const pool = { module: 'pg', exported: 'Pool' };
  const cases: [string, string, { module: string; exported: string }][] = [
    ["const { Pool } = require('pg');\nexport const pool = new Pool();", 'Pool', pool],
    ["const pg = require('pg');\nexport const pool = new pg.Pool();", 'pg', { module: 'pg', exported: '*' }],
    ["const pg = require('pg');\nconst Pool = pg.Pool;\nexport const pool = new Pool();", 'Pool', pool],
    ["const Pool = require('pg').Pool;\nexport const pool = new Pool();", 'Pool', pool],
    ["using pg = require('pg');\nexport const db = pg;", 'pg', { module: 'pg', exported: '*' }],
    ["await using pg = require('pg');\nexport const db = pg;", 'pg', { module: 'pg', exported: '*' }],
    ["import { Pool } from 'pg';\nconst P = Pool;\nconst Q = (P);\nexport const pool = new Q();", 'Q', pool],
    ["import * as pg from 'pg';\nconst { Pool } = pg;\nexport const pool = new Pool();", 'Pool', pool],
    [
      "import * as pg from 'pg';\nconst { Pool: Connections } = pg;\nexport const pool = new Connections();",
      'Connections',
      pool,
    ],
    ["import * as pg from 'pg';\nconst P = pg['Pool'];\nexport const pool = new P();", 'P', pool],
    ["import * as pg from 'pg';\nconst db = pg;\nconst { Pool } = db;\nexport const pool = new Pool();", 'Pool', pool],
  ];
  for (const [source, name, expected] of cases) assert.deepEqual(bindingOf(source, name), expected, source);
});

test('resolveImportedBinding ignores local classes, reassignable aliases and alias cycles', () => {
  const unresolved: [string, string][] = [
    ['class Pool {}\nexport const pool = new Pool();', 'Pool'],
    ["import { Pool } from 'pg';\nlet P = Pool;\nexport const pool = new P();", 'P'],
    ["let pg = require('pg');\npg = {};\nexport const db = pg;", 'pg'],
    ["let { Pool } = require('pg');\nPool = class {};\nexport const pool = new Pool();", 'Pool'],
    ["const { ...rest } = require('pg');\nexport const db = rest;", 'rest'],
    ["const { Pool = LocalPool } = require('pg');\nexport const pool = new Pool();", 'Pool'],
    ["const pg = await require('pg');\nexport const db = pg;", 'pg'],
    ["function require(name: string) { return {}; }\nconst pg = require('pg');\nexport const db = pg;", 'pg'],
    ["export function outer(require: (name: string) => any) { const Pool = require('pg').Pool; return Pool; }", 'Pool'],
    ['// @ts-nocheck\nconst a = b;\nconst b = a;\nexport const value = a;', 'a'],
    ['// @ts-nocheck\nconst c = c;\nexport const value = c;', 'c'],
    ["import * as pg from 'pg';\nconst key = 'Pool';\nconst P = pg[key];\nexport const pool = new P();", 'P'],
  ];
  for (const [source, name] of unresolved) assert.equal(bindingOf(source, name), undefined, source);
});

test('isUnshadowedGlobal rejects shadowed process, undefined, window and Number', () => {
  const cases: [string, string, boolean][] = [
    ['process.exitCode = 1;', 'process', true],
    ['const process = { exitCode: 0 };\nprocess.exitCode = 1;', 'process', false],
    ['export const value = undefined;', 'undefined', true],
    ['const undefined = [];\nexport const value = undefined;', 'undefined', false],
    ['export const value = window.location;', 'window', true],
    ['export function read(window: { location: string }) {\n  return window.location;\n}', 'window', false],
    ["export const value = Number('1');", 'Number', true],
    ["import Number from './number.js';\nexport const value = Number('1');", 'Number', false],
    ['export const value = { undefined };', 'undefined', true],
    ['const undefined = 1;\nexport const value = { undefined };', 'undefined', false],
    ['try {\n  run();\n} catch (process) {\n  process.exit(1);\n}\ndeclare function run(): void;', 'process', false],
  ];
  for (const [source, name, expected] of cases) {
    const actual = analyze(
      source,
      (sourceFile, checker) => isUnshadowedGlobal(lastIdentifier(sourceFile, name), name, checker),
      { 'number.ts': 'export default function Number(value: string) { return value; }\n' },
    );
    assert.equal(actual, expected, source);
  }
  const otherName = analyze('export const value = process;', (sourceFile, checker) =>
    isUnshadowedGlobal(lastIdentifier(sourceFile, 'process'), 'window', checker),
  );
  assert.equal(otherName, false);
});

// The walk referencesOf replaced: every identifier under the scope, in source order, with the same symbol.
function walkedReferences(identifier: Identifier, scope: Node, checker: CheckerAdapter): Identifier[] {
  const symbol = checker.getSymbolAtLocation(identifier);
  const references: Identifier[] = [];
  (function visit(node: Node): void {
    if (
      ts.isIdentifier(node) &&
      node !== identifier &&
      node.text === identifier.text &&
      (ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node)) === symbol
    )
      references.push(node);
    ts.forEachChild(node, visit);
  })(scope);
  return references;
}

test('referencesOf finds the walked references through shadowing, shorthand properties and nested scopes', () => {
  const source = [
    'const value = 1;',
    'const holder = { value };',
    'function outer(value: number) {',
    '  const inner = () => ({ value, next: value + 1 });',
    '  return { value, inner };',
    '}',
    'export const total = value + holder.value + outer(value).value;',
  ].join('\n');
  analyze(source, (sourceFile, checker) => {
    const outer = nodesOf(sourceFile, ts.isFunctionDeclaration)[0];
    const inner = nodesOf(sourceFile, ts.isArrowFunction)[0];
    assert.ok(outer && inner);
    const values = identifiersNamed(sourceFile, 'value');
    const [moduleValue] = values;
    const positions = (identifiers: Identifier[]) => identifiers.map((identifier) => identifier.pos);
    assert.equal(referencesOf(moduleValue, sourceFile, checker).length, 3);
    for (const scope of [sourceFile, outer, inner]) {
      for (const identifier of values) {
        const found = referencesOf(identifier, scope, checker);
        const walked = walkedReferences(identifier, scope, checker);
        assert.deepEqual(positions(found), positions(walked));
        assert.ok(found.every((reference, index) => reference === walked[index]));
      }
    }
  });
});

test('native namespace references distinguish nested type and runtime member access', { skip: !native }, () => {
  const source = `import * as settings from './settings';
    type Options = settings.nested.Options;
    interface Config extends settings.nested.Options {}
    class Runtime extends settings.nested.Base {}`;
  analyze(source, (sourceFile) => {
    const references = identifiersNamed(sourceFile, 'settings').slice(1);
    assert.deepEqual(
      references.map((identifier) => ts.isPartOfTypeNode(identifier)),
      [true, true, false],
    );
  });
});

test('referencesOf distinguishes default values, local exports and unresolved names', () => {
  const source = 'const opts = {}; let key; ({ key = opts } = input); export { opts }; missing(); missing();';
  analyze(source, (sourceFile, checker) => {
    const [declaration, fallback, exported] = identifiersNamed(sourceFile, 'opts');
    const references = referencesOf(declaration, sourceFile, checker);
    assert.deepEqual(
      references.map((node) => node.pos),
      [fallback.pos, exported.pos],
    );
    const [missing] = identifiersNamed(sourceFile, 'missing');
    assert.equal(referencesOf(missing, sourceFile, checker).length, 0);
  });
});

test('a separately exported mutable const is not a stable private value', () => {
  analyze('const opts = {}; inspect(opts); export { opts };', (sourceFile, checker) => {
    const [, argument] = identifiersNamed(sourceFile, 'opts');
    assert.equal(stableConstValue(argument, checker), undefined);
  });
});

test('isUnshadowedGlobal tells a reused catch name from the global and a property from process', () => {
  const source = [
    'try {',
    '  run();',
    '} catch (process) {',
    '  report(process);',
    '}',
    'process.exitCode = 1;',
    'declare const state: any;',
    'state.exitCode = 1;',
    'state.process.exitCode = 1;',
    'declare function run(): void;',
    'declare function report(error: unknown): void;',
  ].join('\n');
  analyze(source, (sourceFile, checker) => {
    const uses = identifiersNamed(sourceFile, 'process').map((identifier) =>
      isUnshadowedGlobal(identifier, 'process', checker),
    );
    assert.deepEqual(uses, [false, false, true, false]);
    const exitCodeWrites = nodesOf(sourceFile, (node): node is Node => staticMemberName(node) === 'exitCode');
    const fromProcess = exitCodeWrites.filter(
      (access) =>
        ts.isPropertyAccessExpression(access) &&
        isUnshadowedGlobal(unwrapExpression(access.expression), 'process', checker),
    );
    assert.equal(exitCodeWrites.length, 3);
    assert.equal(fromProcess.length, 1);
  });
});

test('unwrapExpression strips parentheses and type wrappers but keeps await', () => {
  const wrapped = [
    'declare const x: unknown;\nexport const value = (x);',
    'declare const x: unknown;\nexport const value = ((x as string));',
    'declare const x: unknown;\nexport const value = x satisfies unknown;',
    'declare const x: string | null;\nexport const value = x!;',
    'declare const x: unknown;\nexport const value = <string>x;',
    'declare const x: unknown;\nexport const value = (<string>(x as unknown)!) satisfies string;',
  ];
  for (const source of wrapped) {
    const unwrapped = analyze(source, (sourceFile) => {
      const value = unwrapExpression(valueExpression(sourceFile));
      return ts.isIdentifier(value) ? value.text : value.kind;
    });
    assert.equal(unwrapped, 'x', source);
  }
  const awaited = analyze('declare const x: Promise<number>;\nexport const value = (await x);', (sourceFile) =>
    ts.isAwaitExpression(unwrapExpression(valueExpression(sourceFile))),
  );
  assert.equal(awaited, true);
});

test('staticPropertyName reads identifier, quoted, numeric and literal computed keys', () => {
  const source = [
    'declare const key: string;',
    'export const value = {',
    '  plain: 1,',
    "  'connectionTimeoutMillis': 2,",
    "  ['only']: 3,",
    '  [`template`]: 4,',
    '  1_000: 5,',
    '  0x10: 6,',
    '  1e3: 7,',
    '  [42]: 8,',
    '  [-0]: 8,',
    '  [-0x10]: 8,',
    '  [0x20n]: 8,',
    '  [-0b10n]: 8,',
    "  [('wrapped')]: 9,",
    '  [key]: 10,',
    '};',
    'export class Holder {',
    '  #secret = 1;',
    '}',
  ].join('\n');
  const names = analyze(source, (sourceFile) => {
    const object = valueExpression(sourceFile);
    assert.ok(ts.isObjectLiteralExpression(object));
    const keys = object.properties.map((property) => staticPropertyName(property.name));
    const holder = sourceFile.statements.find(ts.isClassDeclaration);
    assert.ok(holder);
    return [...keys, staticPropertyName(holder.members[0].name), staticPropertyName(undefined)];
  });
  assert.deepEqual(names, [
    'plain',
    'connectionTimeoutMillis',
    'only',
    'template',
    '1000',
    '16',
    '1000',
    '42',
    '0',
    '-16',
    '32',
    '-2',
    'wrapped',
    undefined,
    undefined,
    undefined,
  ]);
});

test('staticMemberName reads dot and literal bracket access only', () => {
  const source = [
    'declare const location: { hash: string };',
    'declare const it: { only(): void };',
    'declare const list: string[];',
    'declare const key: string;',
    'declare const record: Record<string, string>;',
    "export const value = [location['hash'], location.hash, it['only'], record[`x`], list[0], record[('p')], record[key], location];",
    'export class Holder {',
    '  #secret = 1;',
    '  read() {',
    '    return this.#secret;',
    '  }',
    '}',
  ].join('\n');
  const names = analyze(source, (sourceFile) => {
    const array = valueExpression(sourceFile);
    assert.ok(ts.isArrayLiteralExpression(array));
    const privateAccess = nodesOf(sourceFile, (node): node is Node => ts.isPropertyAccessExpression(node)).at(-1);
    assert.ok(privateAccess);
    return [...array.elements.map((element) => staticMemberName(element)), staticMemberName(privateAccess)];
  });
  assert.deepEqual(names, ['hash', 'hash', 'only', 'x', '0', 'p', undefined, undefined, undefined]);
});

function executedCalls(source: string, rootName: string): string[] {
  return analyze(source, (sourceFile) => {
    const declaration = lastIdentifier(sourceFile, rootName).parent;
    const calls: string[] = [];
    forEachExecutedNode(declaration, (node) => {
      if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) calls.push(node.expression.text);
    });
    return calls;
  });
}

test('forEachExecutedNode walks eager class expressions and nongenerator IIFEs', () => {
  const source = [
    'declare function call(name: string): void;',
    'declare function mixin(base: new () => object): new () => object;',
    'class Base {}',
    'export function outer() {',
    '  before();',
    '  function nested() { insideDeclaration(); }',
    '  const arrow = () => insideArrow();',
    '  const expression = function () { insideExpression(); };',
    '  (function () { insideIife(); })();',
    '  (() => insideArrowIife())();',
    '  ((async () => { await insideAsyncIife(); }))();',
    '  (function* (parameter = insideGeneratorDefault()) { insideGenerator(); })();',
    '  (async function* () { insideAsyncGenerator(); })();',
    '  class Local extends mixin(Base) {',
    '    [fieldName()] = insideField();',
    '    accessor instance = insideAccessor();',
    '    static field = insideStaticField();',
    '    static accessor eager = insideStaticAccessor();',
    '    static { insideStatic(); }',
    '    constructor() { super(); insideConstructor(); }',
    '    [methodName()](parameter = insideDefault()) { insideMethod(); }',
    '  }',
    '  const object = { [objectMethodName()]() { insideObjectMethod(); }, get value() { return insideGetter(); } };',
    '  after();',
    '}',
  ].join('\n');
  assert.deepEqual(executedCalls(source, 'outer'), [
    'before',
    'insideIife',
    'insideArrowIife',
    'insideAsyncIife',
    'insideGeneratorDefault',
    'mixin',
    'fieldName',
    'insideStaticField',
    'insideStaticAccessor',
    'insideStatic',
    'methodName',
    'objectMethodName',
    'after',
  ]);
});

test('forEachExecutedNode skips what an unawaited async IIFE runs after suspending', () => {
  const source = [
    'export async function outer() {',
    '  (async () => { before(); await operand(); after(); (() => nested())(); })();',
    '  (async () => { assigned(await argument()); })();',
    '  (async () => { for await (const item of iterable()) each(item); })();',
    '  (async () => { if (flag) { await taken(); skipped(); } else { other(); await later(); skipped(); } skipped(); })();',
    '  await (async () => { await first(); awaited(); })();',
    '  (async () => { await (async () => { await inner(); detached(); })(); })();',
    '  (async () => { const later = async () => { await uncalled(); }; stillImmediate(); })();',
    '  last();',
    '}',
  ].join('\n');
  assert.deepEqual(executedCalls(source, 'outer'), [
    'before',
    'operand',
    'argument',
    'iterable',
    'taken',
    'other',
    'later',
    'first',
    'awaited',
    'inner',
    'stillImmediate',
    'last',
  ]);
});

test('forEachExecutedNode visits legacy parameter decorators without executing uncalled defaults', () => {
  const source = [
    'export function outer() {',
    '  class Local { method(@decorate() parameter = insideDefault()) { insideMethod(); } }',
    '}',
  ].join('\n');
  assert.deepEqual(executedCalls(source, 'outer'), ['decorate']);
});

test('forEachExecutedNode enters wrapped IIFEs and directly constructed expressions', () => {
  const source = [
    'export function outer() {',
    '  ((() => wrapped()) as () => void)();',
    '  ((function () { asserted(); })!)();',
    '  ((() => satisfied()) satisfies () => void)();',
    '  new (function () { functionConstructor(); });',
    '  new (class {',
    '    field = instanceField();',
    '    accessor value = instanceAccessor();',
    '    constructor() { classConstructor(); }',
    '    method() { deferredMethod(); }',
    '  })();',
    '}',
  ].join('\n');
  assert.deepEqual(executedCalls(source, 'outer'), [
    'wrapped',
    'asserted',
    'satisfied',
    'functionConstructor',
    'instanceField',
    'instanceAccessor',
    'classConstructor',
  ]);
});

test('forEachExecutedNode skips defaults only when arguments are definitely supplied', () => {
  const source = [
    'export function outer() {',
    '  ((parameter = skipped()) => eagerBody())(0);',
    '  ((parameter = suppliedUndefined()) => {})((void 0));',
    '  ((parameter = unknownArgument()) => {})(candidate);',
    '  ((first = spreadFirst(), second = spreadSecond()) => {})(...values, 0);',
    '  (({ field = nestedDefault() } = skippedObject()) => {})({});',
    '}',
  ].join('\n');
  assert.deepEqual(executedCalls(source, 'outer'), [
    'eagerBody',
    'suppliedUndefined',
    'unknownArgument',
    'spreadFirst',
    'spreadSecond',
    'nestedDefault',
  ]);
});

test('forEachExecutedNode visits nested function nodes without their bodies and always enters the root', () => {
  const source = [
    'export const run = (parameter = rootDefault()) => {',
    '  first();',
    '  const later = () => second();',
    '  return later;',
    '};',
    'declare function first(): void;',
    'declare function second(): void;',
  ].join('\n');
  const visited = analyze(source, (sourceFile) => {
    const arrow = initializerOf(sourceFile, 'run');
    const kinds: string[] = [];
    forEachExecutedNode(arrow, (node) => {
      if (ts.isArrowFunction(node)) kinds.push('arrow');
      if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) kinds.push(node.expression.text);
    });
    return kinds;
  });
  assert.deepEqual(visited, ['arrow', 'rootDefault', 'first', 'arrow']);
});

test('forEachExecutedNode walks a 20,000-term operator chain without overflowing', () => {
  const terms = Array.from({ length: 20_000 }, (_, index) => String(index));
  const count = analyze(`export const value = ${terms.join(' + ')};`, (sourceFile) => {
    let literals = 0;
    forEachExecutedNode(sourceFile, (node) => {
      if (ts.isNumericLiteral(node)) literals++;
    });
    return literals;
  });
  assert.equal(count, 20_000);
});

test('throwing unary plus on bigint has no static truth value', () => {
  for (const expression of ['+0n', '+(1n)']) {
    analyze(`export const value = ${expression};`, (sourceFile, checker) => {
      const value = valueExpression(sourceFile);
      assert.equal(staticFalsy(value, checker), false);
      assert.equal(staticTruthy(value, checker), false);
    });
  }
  for (const expression of ['+1', '-1n']) {
    assert.ok(
      analyze(`export const value = ${expression};`, (sourceFile, checker) =>
        staticTruthy(valueExpression(sourceFile), checker),
      ),
    );
  }
});

test('staticFalsy recognises the falsy literals and an unshadowed undefined', () => {
  const cases: [string, boolean][] = [
    ['0', true],
    ['0x0', true],
    ['0.0', true],
    ['0n', true],
    ['-0n', true],
    ['-0', true],
    ['+0', true],
    ['NaN', true],
    ['undefined', true],
    ['void 0', true],
    ['void call()', true],
    ['false', true],
    ["''", true],
    ['``', true],
    ['null', true],
    ['(0 as number)', true],
    ['undefined!', true],
    ['1', false],
    ["'0'", false],
    ['1n', false],
    ['-1n', false],
    ['true', false],
    ['`${0}`', false],
    ['call()', false],
  ];
  for (const [expression, expected] of cases) {
    const source = `declare function call(): unknown;\nexport const value = ${expression};`;
    const actual = analyze(source, (sourceFile, checker) => staticFalsy(valueExpression(sourceFile), checker));
    assert.equal(actual, expected, expression);
  }
  const shadowed = analyze('const undefined = 1;\nexport const value = undefined;', (sourceFile, checker) =>
    staticFalsy(valueExpression(sourceFile), checker),
  );
  assert.equal(shadowed, false);
  const shadowedNaN = analyze('const NaN = 1;\nexport const value = NaN;', (sourceFile, checker) =>
    staticFalsy(valueExpression(sourceFile), checker),
  );
  assert.equal(shadowedNaN, false);
});

function settings(source: string, key: string): [boolean | undefined, string | undefined] {
  return analyze(`declare const base: object;\ndeclare const dynamic: string;\n${source}`, (sourceFile, checker) => {
    const object = valueObject(sourceFile);
    const property = effectiveProperty(object, key);
    const deciding =
      property === undefined || property === 'unknown'
        ? property
        : ts.isPropertyAssignment(property)
          ? unwrapExpression(property.initializer).kind === ts.SyntaxKind.NumericLiteral
            ? 'number'
            : 'other'
          : 'other';
    return [isEffectivelySet(object, key, checker), deciding];
  });
}

test('isEffectivelySet lets the last write win across properties and spreads', () => {
  const cases: [string, boolean | undefined, string | undefined][] = [
    ['export const value = { timeout: 5000 };', true, 'number'],
    ['export const value = { timeout: 0 };', false, 'number'],
    ['export const value = { timeout: undefined };', false, 'other'],
    ['export const value = { timeout: void 0 };', false, 'other'],
    ["export const value = { 'timeout': 1_000 };", true, 'number'],
    ["export const value = { ['timeout']: 1 };", true, 'number'],
    ['export const value = { max: 1 };', false, undefined],
    ['export const value = { timeout: 5000, timeout: 0 };', false, 'number'],
    ['export const value = { timeout: 0, timeout: 5000 };', true, 'number'],
    ['export const value = { ...base, timeout: 0 };', false, 'number'],
    ['export const value = { timeout: 0, ...base };', undefined, 'unknown'],
    ['export const value = { timeout: 5000, ...{ timeout: undefined } };', false, 'other'],
    ['export const value = { timeout: 0, ...({ timeout: 5000 }) };', true, 'number'],
    ['export const value = { timeout: 5000, ...{ max: 1 } };', true, 'number'],
    ['export const value = { timeout: 0, [dynamic]: 1 };', undefined, 'unknown'],
    ['export const value = { [dynamic]: 1, timeout: 0 };', false, 'number'],
    ['const timeout = 0;\nexport const value = { timeout };', true, 'other'],
    ['export const value = { timeout() { return 0; } };', true, 'other'],
    ['export const value = { set timeout(milliseconds: number) {} };', false, 'other'],
    ['export const value = { get timeout() { return 0; } };', false, 'other'],
    ['export const value = { get timeout() {} };', false, 'other'],
    ['export const value = { get timeout() { return dynamic; } };', true, 'other'],
    ['export const value = { get timeout() { return 1; }, set timeout(milliseconds: number) {} };', true, 'other'],
    ['export const value = { timeout: 1, set timeout(milliseconds: number) {} };', false, 'other'],
    [
      'export const value = { ...{ get timeout() { return 1; } }, set timeout(milliseconds: number) {} };',
      false,
      'other',
    ],
  ];
  for (const [source, expected, deciding] of cases)
    assert.deepEqual(settings(source, 'timeout'), [expected, deciding], source);
});

test('isEffectivelySet recognizes global undefined in a shorthand property', () => {
  assert.deepEqual(settings('export const value = { undefined };', 'undefined'), [false, 'other']);
  assert.deepEqual(settings('const undefined = 1;\nexport const value = { undefined };', 'undefined'), [true, 'other']);
});

test('isEffectivelySet searches a spread object literal in its own last-wins order', () => {
  const cases: [string, boolean | undefined][] = [
    ['export const value = { timeout: 1, ...{ timeout: 5000, timeout: 0 } };', false],
    ['export const value = { timeout: 0, ...{ ...{ timeout: 5000 }, max: 1 } };', true],
    ['export const value = { timeout: 5000, ...{ timeout: 0, ...base } };', undefined],
  ];
  for (const [source, expected] of cases) {
    const actual = analyze(`declare const base: object;\n${source}`, (sourceFile, checker) =>
      isEffectivelySet(valueObject(sourceFile), 'timeout', checker),
    );
    assert.equal(actual, expected, source);
  }
});

test('effectiveProperty treats the prototype setter as a non-property', () => {
  assert.deepEqual(settings("export const value = { '__proto__': {} };", '__proto__'), [false, undefined]);
  assert.deepEqual(settings('export const value = { ...{ __proto__: {} } };', '__proto__'), [false, undefined]);
  assert.deepEqual(settings("export const value = { ...{ ['__proto__']: 1 }, __proto__: null };", '__proto__'), [
    true,
    'number',
  ]);
  assert.deepEqual(settings('const __proto__ = 1;\nexport const value = { __proto__ };', '__proto__'), [true, 'other']);
  assert.deepEqual(settings('export const value = { __proto__() {} };', '__proto__'), [true, 'other']);
});

test('declaresGetter, declaresSetter and declaresIterator follow an explicit __proto__ literal', () => {
  const expected: [string, boolean, boolean, boolean][] = [
    ['export const value = { get timeout() { return 1; } };', true, false, false],
    ['export const value = { set timeout(milliseconds: number) {} };', false, true, false],
    ['export const value = { __proto__: { get timeout() { return 1; } } };', true, false, false],
    ['export const value = { __proto__: { set timeout(milliseconds: number) {} } };', false, true, false],
    [
      'export const value = { __proto__: { [Symbol.iterator]() { return [][Symbol.iterator](); } } };',
      false,
      false,
      true,
    ],
    ["export const value = { ['__proto__']: { get timeout() { return 1; } } };", false, false, false],
    ['export const value = { __proto__: null };', false, false, false],
  ];
  for (const [source, getter, setter, iterator] of expected) {
    const found = analyze(source, (sourceFile, checker) => {
      const object = valueObject(sourceFile);
      return [declaresGetter(object), declaresSetter(object), declaresIterator(object, checker)];
    });
    assert.deepEqual(found, [getter, setter, iterator], source);
  }
});
