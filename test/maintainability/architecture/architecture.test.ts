import assert from 'node:assert/strict';
import test from 'node:test';
import { posix as path } from 'node:path';
import ts from 'typescript';
import {
  analyzeArchitecture,
  checkGraph,
  collectEdges,
} from '../../../lib/maintainability/architecture/architecture.js';
import { relatedOf } from '../../types/finding-related.js';
import type { FileMap } from '../../types/project-files.js';
import type { FolderBoundary, ModuleEdge } from '../../../lib/maintainability/types/module-graph.js';
import type { StringLiteralLike } from 'typescript';

function fixture(
  contents: FileMap,
  boundaries: readonly FolderBoundary[] = [],
  compilerOptions: ts.CompilerOptions = {},
) {
  const names = new Set(Object.keys(contents));
  const files = [...names].map((file) => ({
    file,
    compilerOptions,
    sourceFile: ts.createSourceFile('/repo/' + file, contents[file], ts.ScriptTarget.Latest, true),
  }));
  function resolve(specifier: string, absolute: string, modeNode?: StringLiteralLike) {
    assert.ok(modeNode !== undefined && ts.isStringLiteralLike(modeNode));
    const prefix = specifier.startsWith('@/')
      ? specifier.slice(2)
      : specifier.startsWith('.')
        ? path.join(path.dirname(absolute.slice('/repo/'.length)), specifier)
        : '';
    return [prefix, prefix + '.ts', prefix + '.js'].find((candidate) => names.has(candidate));
  }
  return {
    findings: analyzeArchitecture({ files, resolve, boundaries }),
    edges: files.flatMap(({ sourceFile, file }) => collectEdges(sourceFile, file, resolve, compilerOptions)),
  };
}

test('eager selector loads close cycles while conditional branch loads remain deferred', () => {
  const selectors = [
    "if (require('./b')) {}",
    "switch (require('./b')) {}",
    "const value = require('./b') || 'fallback';",
    "const value = require('./b') ? 'one' : 'two';",
    "for (const value of require('./b')) {}",
    "while (require('./b')) break;",
    "require('./b')?.start();",
  ];
  for (const source of selectors) {
    const { findings } = fixture({ 'a.js': source, 'b.js': "require('./a');" });
    assert.equal(findings[0]?.ruleId, 'dependency-cycle', source);
  }
  for (const source of [
    "if (active) require('./b');",
    "active && require('./b');",
    "selected ||= require('./b');",
    "selected &&= require('./b');",
    "selected ??= require('./b');",
    "logger?.log(require('./b'));",
    "registry?.[require('./b')];",
    "const use = () => require('./b') || null;",
  ]) {
    assert.equal(fixture({ 'a.js': source, 'b.js': "require('./a');" }).findings.length, 0, source);
  }
});

test('loads in the first do-while iteration can close a dependency cycle', () => {
  const backEdge = "require('./settings');";
  const firstIteration = fixture({
    'settings.js': "do { require('./startup'); } while (false);",
    'startup.js': backEdge,
  });
  assert.equal(firstIteration.findings[0]?.ruleId, 'dependency-cycle');

  for (const source of [
    "while (enabled) { require('./startup'); }",
    "do { if (enabled) break; require('./startup'); } while (false);",
    "do { if (enabled) break; } while (require('./startup'));",
  ]) {
    assert.deepEqual(fixture({ 'settings.js': source, 'startup.js': backEdge }).findings, [], source);
  }
});

test('top-level try blocks and immediately invoked functions read imports at load time', () => {
  for (const source of [
    "import { b } from './b';\ntry { b.start(); } catch {}",
    "import { b } from './b';\ntry {} finally { b.start(); }",
    "import { b } from './b';\nexport const config = (() => b.start())();",
    "import { b } from './b';\nexport const config = (function () { return b.start(); })();",
    "import { b } from './b';\nexport const config = (() => { for (const x of [1]) { if (x) break; } b.start(); })();",
    "import { b } from './b';\nexport const config = (() => { try { throw 0; } catch {} b.start(); })();",
  ]) {
    const { findings } = fixture({ 'a.ts': source, 'b.ts': "import { a } from './a';\nexport const b = a;" });
    assert.equal(findings[0]?.ruleId, 'dependency-cycle', source);
  }
  for (const source of [
    "import { b } from './b';\ntry {} catch { b.start(); }",
    "import { b } from './b';\nexport function run() { try { b.start(); } catch {} }",
    "import { b } from './b';\nvoid (async () => { await ready; b.start(); })();",
    "import { b } from './b';\nexport const later = () => b.start();",
    "import { b } from './b';\nexport const config = (() => { if (!enabled) return; b.start(); })();",
    "import { b } from './b';\nexport const config = (() => { return 1; b.start(); })();",
    "import { b } from './b';\ntry { throw 0; b.start(); } catch {}",
  ]) {
    const { findings } = fixture({ 'a.ts': source, 'b.ts': "import { a } from './a';\nexport const b = a;" });
    assert.equal(findings.length, 0, source);
  }
});

test('cycles contain actual edges in deterministic witness order', () => {
  const sources = {
    'a.ts': "export * from './c';",
    'b.ts': "import './a';",
    'c.ts': "import '@/b';\nimport 'outside';",
  };
  const { findings } = fixture(sources);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].ruleId, 'dependency-cycle');
  assert.match(findings[0].message, /^Dependency cycle: a\.ts → c\.ts → b\.ts → a\.ts\. /);
  assert.match(findings[0].message, /new module that imports neither/);
  assert.deepEqual(
    [findings[0], ...relatedOf(findings[0])].map(({ file, line }) => [file, line]),
    [
      ['a.ts', 1],
      ['c.ts', 1],
      ['b.ts', 1],
    ],
  );
  assert.deepEqual(fixture(Object.fromEntries(Object.entries(sources).reverse())).findings, findings);
});

test('source edges respect type-only syntax, erased imports, and verbatim module settings', () => {
  const contents = {
    'a.ts': [
      "import type {A} from './b';",
      "import {type B} from './b';",
      "export type { C } from './b';",
      "import {D} from './b';",
      'export type Only = typeof D;',
      "import {E} from './b';",
      'export class App extends E {}',
      "export {type F, value} from './b';",
      "import type Alias = require('./b');",
    ].join('\n'),
    'b.ts': 'export const value = 1;',
  };
  assert.deepEqual(
    fixture(contents)
      .edges.map((edge) => edge.line)
      .sort((left, right) => left - right),
    [6, 8],
  );
  assert.deepEqual(
    fixture(contents, [], { verbatimModuleSyntax: true })
      .edges.map((edge) => edge.line)
      .sort((left, right) => left - right),
    [2, 4, 6, 8],
  );
});

test('layer prefix is segment-aware, opt-in, and also checks deferred loads', () => {
  const contents = {
    'src/domain/a.ts': [
      "export const lazy = () => import('@/src/http/x');",
      "function fake(require: Function) { require('@/src/http/x'); }",
      "if (enabled) require('@/src/http/x');",
      "export function later() { require('@/src/http/x'); }",
      'require(dynamicName);',
    ].join('\n'),
    'src/http/x.ts': "import '@/src/domain/a';",
    'src/domain-extra/b.ts': "require('@/src/http/x');",
    'src/domain/declarations.d.ts': "export * from '@/src/http/x';",
  };
  assert.deepEqual(fixture(contents).findings, []);
  const { findings } = fixture(contents, [{ from: './src/domain/', disallow: ['src\\http'] }]);
  assert.deepEqual(
    findings.map((row) => [row.file, row.line, row.ruleId]),
    [
      ['src/domain/a.ts', 1, 'folder-boundary'],
      ['src/domain/a.ts', 3, 'folder-boundary'],
      ['src/domain/a.ts', 4, 'folder-boundary'],
    ],
  );
});

test('createRequire for this module participates in eager cycles and folder boundaries', () => {
  const source = [
    "import { createRequire as make } from 'node:module';",
    'const require = make(import.meta.url);',
    "require('../db/driver');",
    "function ignored(require) { require('../db/driver'); }",
  ].join('\n');
  const { findings } = fixture({ 'src/main.ts': source, 'db/driver.ts': "import '../src/main';" }, [
    { from: 'src', disallow: ['db'] },
  ]);
  assert.deepEqual(findings.map(({ ruleId }) => ruleId).sort(), ['dependency-cycle', 'folder-boundary']);
});

test('runtime namespaces contribute eager edges while ambient namespaces stay erased', () => {
  const report = fixture({
    'main.ts': [
      "import { run } from './api';",
      'namespace Runtime { export const value = run(); }',
      "namespace Runtime { export const store = require('./store'); }",
      "declare namespace Types { export import driver = require('./types'); }",
    ].join('\n'),
    'api.ts': "import './main'; export function run() {}",
    'store.ts': 'export const store = 1;',
    'types.ts': 'export type Item = string;',
  });
  assert.deepEqual(
    report.edges
      .filter(({ from }) => from === 'main.ts')
      .map(({ to }) => to)
      .sort(),
    ['api.ts', 'store.ts'],
  );
  assert.deepEqual(
    report.findings.map(({ ruleId }) => ruleId),
    ['dependency-cycle'],
  );
});

test('top-level CommonJS cycles include literal requires and ignore shadowed requires', () => {
  const contents = {
    'a.js': "require('./b');",
    'b.js': "require('./a');",
    'c.js': "const require = () => {}; require('./a');",
  };
  assert.equal(fixture(contents).findings.length, 1);
  assert.deepEqual(
    fixture(contents).edges.map((edge) => edge.from),
    ['a.js', 'b.js'],
  );
});

test('a type-only use, object member name or shadowed value does not keep an unused import at runtime', () => {
  const code = [
    "import {Shape} from './b';",
    'type Container = {value: Shape};',
    'export const read = (Shape: string) => Shape;',
    "export const property = { Shape: 'demo' };",
    'export function key(value: {Shape:string}) { return value.Shape; }',
  ].join('\n');
  assert.deepEqual(fixture({ 'a.ts': code, 'b.ts': "import './a';" }).findings, []);
  assert.equal(fixture({ 'a.ts': code + '\nexport const value = Shape;', 'b.ts': "import './a';" }).findings.length, 1);
});

test('large language-independent graphs avoid recursion and return one witness per component', () => {
  const files = Array.from({ length: 12000 }, (_, index) => 'lib/' + index + '.py');
  const lastFile = files.at(-1);
  const secondLastFile = files.at(-2);
  assert.ok(lastFile && secondLastFile);
  const edges: ModuleEdge[] = files.slice(1).map((to, index) => ({ from: files[index], to, line: 2, column: 3 }));
  edges.push({ from: lastFile, to: secondLastFile, line: 3, column: 1 });
  edges.push({ from: files[0], to: files[0], line: 1, column: 1 });
  edges.push({ from: lastFile, to: files[0], line: 4, column: 1, kind: 'deferred' });
  const findings = checkGraph({ files, edges });
  assert.equal(findings.length, 2);
  assert.ok(findings.some((row) => relatedOf(row).length === 0));
  assert.ok(findings.some((row) => relatedOf(row).length === 1));
  assert.deepEqual(checkGraph({ files: [...files].reverse(), edges: [...edges].reverse() }), findings);
});

test('only fully evidenced Nest forwardRef cycles receive context', () => {
  const nestModule = (name: string, other: string) =>
    [
      "import {Module as NestModule, forwardRef as later} from '@nestjs/common';",
      `import {${other}} from './${other}';`,
      `@NestModule({imports: [later(() => ${other})]}) export class ${name} {}`,
    ].join('\n');
  const modules = { 'A.ts': nestModule('A', 'B'), 'B.ts': nestModule('B', 'A') };
  for (const options of [{}, { verbatimModuleSyntax: true }]) {
    const { findings } = fixture(modules, [], options);
    assert.equal(findings.length, 1);
    assert.match(String(findings[0].contextualReason), /Nest/);
    assert.equal(relatedOf(findings[0]).length, 1);
  }
  for (const extra of [
    "import './B';",
    'export const eager = B;',
    'class Eager extends B {}',
    '@B() class Decorated {}',
    'class WithMetadata { @Inject() field!: B }',
    "import './C';",
  ]) {
    const { findings } = fixture({ ...modules, 'A.ts': modules['A.ts'] + '\n' + extra, 'C.ts': "import './A';" }, [], {
      emitDecoratorMetadata: true,
    });
    assert.equal(findings.length, 1, extra);
    assert.equal(findings[0].contextualReason, undefined, extra);
  }
  const lookalike = modules['B.ts'].replace('@nestjs/common', 'other-library');
  assert.ok(fixture({ ...modules, 'B.ts': lookalike }).findings.every((row) => row.contextualReason === undefined));
  const edges = [
    { from: 'A.ts', to: 'B.ts', line: 2, column: 1 },
    { from: 'B.ts', to: 'A.ts', line: 2, column: 1 },
  ];
  assert.equal(checkGraph({ files: Object.keys(modules), edges })[0].contextualReason, undefined);
});

test('computed methods and decorated setter types are eager', () => {
  for (const member of ['[key]() {}', 'get [key]() {return 1;}', '@decorator set prop(value:key) {}']) {
    const result = fixture(
      {
        'a.ts': "import {key} from './b';export class A {" + member + '}',
        'b.ts': "import {A} from './a'; export const key=A;",
      },
      [],
      { emitDecoratorMetadata: true, experimentalDecorators: true },
    );
    assert.equal(result.findings[0]?.ruleId, 'dependency-cycle', member);
  }
});
