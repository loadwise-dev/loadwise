import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import type { TestContext } from 'node:test';
import type { Finding } from '../../../lib/shared/types.js';
import { proveBarrelSubpaths, readSource } from '../../../lib/performance/frontend/barrel-subpaths.js';
import { tempProject } from '../../shared/temp-project.js';
import { withReviewFirstOptIn } from '../../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const cli = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const tsconfig = JSON.stringify({
  compilerOptions: { module: 'NodeNext', moduleResolution: 'NodeNext', strict: true, experimentalDecorators: true },
  include: ['*.ts', '*.tsx'],
});
const packageJson = '{"type":"module"}';

function run(root: string, args: readonly string[], env: NodeJS.ProcessEnv = {}) {
  return spawnSync(process.execPath, [cli, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_NO_CACHE: '1', ...env },
  });
}

function performanceFindings(root: string): Finding[] {
  const result = run(root, ['perf', '-p', 'tsconfig.json', '--json', '--include-contextual']);
  const report: { findings: Finding[] } = JSON.parse(result.stdout);
  // Listed contextual findings never count toward the exit code.
  const counted = report.findings.some((finding) => !finding.contextualReason);
  assert.equal(result.status, counted ? 1 : 0, result.stderr);
  return report.findings;
}

function previewAndApply(root: string, findings: readonly Finding[], contextual = false) {
  const ids = findings
    .map((finding) => {
      assert.ok(finding.id);
      return finding.id;
    })
    .join(',');
  const originals = new Map(
    findings
      .flatMap(({ fix }) => fix?.changes ?? [])
      .map(({ file }) => [file, fs.readFileSync(path.resolve(root, file), 'utf8')]),
  );
  if (!contextual) {
    const preview = run(root, ['fix', '--dry-run', '--id', ids, '--only', 'perf', '--json']);
    assert.equal(preview.status, 0, preview.stderr || preview.stdout);
    assert.ok(preview.stdout.includes(ids.split(',')[0]));
    const bulk = run(root, ['fix', '--apply', '--only', 'perf', '--json']);
    assert.equal(bulk.status, 0, bulk.stderr || bulk.stdout);
  }
  for (const [file, before] of originals) assert.equal(fs.readFileSync(path.resolve(root, file), 'utf8'), before);
  const result = run(root, [
    'perf',
    '-p',
    'tsconfig.json',
    '--fix',
    '--only',
    ids,
    '--json',
    '--include-contextual',
    '--no-format',
  ]);
  assert.equal(result.status, 0, result.stderr || result.stdout);
  for (const [file, before] of originals) assert.notEqual(fs.readFileSync(path.resolve(root, file), 'utf8'), before);
}

const barrel = 'frontend-barrel-heavy-import';

function barrelProject(
  context: TestContext,
  { sideEffects = false, initialization = false, exportThrottle = true, differentBarrelType = false } = {},
) {
  const source =
    'import { debounce as delay, /* keep this note */ throttle as limit, type Timing as Options, type "Other-Timing" as OtherOptions } from "lodash";\nexport { delay, limit };\nexport type { Options, OtherOptions };\n';
  const root = optedInProject(context, {
    'package.json': packageJson,
    'tsconfig.json': tsconfig,
    'widget.tsx': source,
    'node_modules/lodash/package.json': JSON.stringify({
      name: 'lodash',
      version: '1.0.0',
      type: 'module',
      sideEffects,
      exports: {
        '.': './index.js',
        './debounce': './debounce.js',
        ...(exportThrottle && { './throttle': './throttle.js' }),
      },
    }),
    'node_modules/lodash/index.js':
      (initialization ? 'console.log("observable");\n' : '') +
      'export { default as debounce } from "./debounce.js";\nexport { default as throttle } from "./throttle.js";\n',
    'node_modules/lodash/index.d.ts':
      (differentBarrelType
        ? 'export declare function debounce(): 1;\n'
        : 'export { default as debounce } from "./debounce.js";\n') +
      'export { default as throttle } from "./throttle.js";\nexport interface Timing { target: number }\nexport { type Timing as "Other-Timing" };',
    'node_modules/lodash/debounce.js': 'export default function debounce() { return 1; }',
    'node_modules/lodash/debounce.d.ts': 'export default function debounce(): number;',
    'node_modules/lodash/throttle.js': 'export default function throttle() { return 2; }',
    'node_modules/lodash/throttle.d.ts': 'export default function throttle(): number;',
  });
  return { root, file: path.join(root, 'widget.tsx'), source };
}

test('barrel previews preserve aliases, type-only specifiers and comments on verified paths', (context) => {
  const { root, file, source } = barrelProject(context);
  const finding = performanceFindings(root).find(({ ruleId }) => ruleId === barrel);
  assert.ok(finding?.fix?.requiresReview);
  const after = finding.fix.changes.map((change) => change.after).join('\n');
  assert.match(after, /import delay from "lodash\/debounce";/);
  assert.match(after, /import limit from "lodash\/throttle";/);
  assert.match(after, /import type \{ Timing as Options \} from "lodash";/);
  assert.match(after, /import type \{ "Other-Timing" as OtherOptions \} from "lodash";/);
  assert.match(after, /\/\* keep this note \*\//);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
  previewAndApply(root, [finding], true);
});

test('barrel previews defer if either subpath fails resolution or the barrel initializes state', (context) => {
  for (const options of [{ exportThrottle: false }, { sideEffects: true }, { initialization: true }]) {
    const { root } = barrelProject(context, options);
    const finding = performanceFindings(root).find(({ ruleId }) => ruleId === barrel);
    assert.ok(finding);
    assert.equal(finding.fix, undefined);
  }
});

test('barrel previews defer when identical runtime exports expose different declarations', (context) => {
  const { root } = barrelProject(context, { differentBarrelType: true });
  const finding = performanceFindings(root).find(({ ruleId }) => ruleId === barrel);
  assert.ok(finding);
  assert.equal(finding.fix, undefined);
});

test('barrel preview skips resolution for runtime re-exports of unrelated names', (context) => {
  const { root, file, source } = barrelProject(context);
  const barrelFile = path.join(root, 'node_modules', 'lodash', 'index.js');
  fs.writeFileSync(
    barrelFile,
    'export { default as otherName } from "./unrelated-runtime.js";\n' + fs.readFileSync(barrelFile, 'utf8'),
  );
  const runtimeProbe = context.mock.method(ts.sys, 'fileExists');
  const [declaration] = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true).statements;
  assert.ok(ts.isImportDeclaration(declaration));
  assert.deepEqual(proveBarrelSubpaths(declaration, { module: ts.ModuleKind.NodeNext }), {
    debounce: 'lodash/debounce',
    throttle: 'lodash/throttle',
  });
  assert.equal(
    runtimeProbe.mock.calls.some(({ arguments: args }) => path.basename(args[0]).startsWith('unrelated-runtime.')),
    false,
  );
});

test('barrel preview respects explicit runtime exports and defers ambiguous stars', (context) => {
  const source = 'import { format as formatDate, parse as parseDate } from "date-fns";\n';
  const root = optedInProject(context, {
    'package.json': packageJson,
    'widget.tsx': source,
    'node_modules/date-fns/package.json': JSON.stringify({
      name: 'date-fns',
      version: '1.0.0',
      type: 'module',
      sideEffects: false,
      exports: { '.': './index.js', './format': './format.js', './parse': './parse.js' },
    }),
    'node_modules/date-fns/index.d.ts': 'export { format } from "./format.js";\nexport { parse } from "./parse.js";\n',
    'node_modules/date-fns/format.d.ts': 'export declare function format(): number;\n',
    'node_modules/date-fns/format.js': 'export function format() { return 1; }\n',
    'node_modules/date-fns/alternate.js': 'export function format() { return 2; }\n',
    'node_modules/date-fns/parse.d.ts': 'export declare function parse(): number;\n',
    'node_modules/date-fns/parse.js': 'export function parse() { return 3; }\n',
  });
  const [declaration] = ts.createSourceFile(
    path.join(root, 'widget.tsx'),
    source,
    ts.ScriptTarget.Latest,
    true,
  ).statements;
  assert.ok(ts.isImportDeclaration(declaration));
  const options = { module: ts.ModuleKind.NodeNext };
  const barrelFile = path.join(root, 'node_modules', 'date-fns', 'index.js');
  const expected = { format: 'date-fns/format', parse: 'date-fns/parse' };
  for (const [exports, destinations] of [
    ['export * from "./format.js";', expected],
    ['export * from "./alternate.js"; export { format } from "./format.js";', expected],
    ['export * from "./format.js"; export { format } from "./alternate.js";', undefined],
    ['export * from "./format.js"; export * from "./alternate.js";', undefined],
  ] as const) {
    fs.writeFileSync(barrelFile, exports + '\nexport { parse } from "./parse.js";\n');
    assert.deepEqual(proveBarrelSubpaths(declaration, options), destinations, exports);
  }
});

test('barrel preview checks the emitted import condition under Preserve and Bundler', (context) => {
  const source = 'import { format as formatDate } from "date-fns";\n';
  const packageFolder = 'node_modules/date-fns';
  const root = optedInProject(context, {
    'package.json': packageJson,
    'widget.tsx': source,
    [`${packageFolder}/index.js`]: 'export { format } from "date-fns/internal-format";\n',
    [`${packageFolder}/index.d.ts`]: 'export { format } from "./format.js";\n',
    [`${packageFolder}/format.js`]: 'export function format() { return 1; }\n',
    [`${packageFolder}/format.d.ts`]: 'export declare function format(): number;\n',
    [`${packageFolder}/alternate.js`]: 'export function format() { return 2; }\n',
  });
  const file = path.join(root, 'widget.tsx');
  const [declaration] = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true).statements;
  assert.ok(ts.isImportDeclaration(declaration));
  const options = { module: ts.ModuleKind.Preserve, moduleResolution: ts.ModuleResolutionKind.Bundler };
  const manifest = path.join(root, packageFolder, 'package.json');
  const useImportTarget = (target: string) =>
    fs.writeFileSync(
      manifest,
      JSON.stringify({
        name: 'date-fns',
        sideEffects: false,
        exports: {
          '.': './index.js',
          './format': './format.js',
          './internal-format': { import: target, require: './format.js' },
        },
      }),
    );
  useImportTarget('./alternate.js');
  assert.equal(proveBarrelSubpaths(declaration, options), undefined);
  useImportTarget('./format.js');
  assert.deepEqual(proveBarrelSubpaths(declaration, options), { format: 'date-fns/format' });
});

test('list tracking previews use explicit item IDs and preserve existing directives', (context) => {
  const root = optedInProject(context, {
    'package.json': packageJson,
    'tsconfig.json': tsconfig,
    'component.ts': [
      "import { Component } from '@angular/core';",
      `@Component({ template: '<li *ngFor="let row of rows; index as i" [id]="row.uid">{{row.text}}</li>' })`,
      'export class Widget { readonly rows: readonly { readonly uid: string; text: string }[] = []; }',
    ].join('\n'),
    'node_modules/@angular/core/index.d.ts': 'export declare function Component(metadata: object): ClassDecorator;',
    'View.vue': [
      '<template>',
      '<div v-for="(row, index) in rows" :id="row.uid" v-show="show">{{ row.text }}</div>',
      '<div v-for="row in rows" :id="row.uid + row.kind">{{ row.text }}</div>',
      '<div v-for="row in rows" :key="row.uid" :id="row.uid">{{ row.text }}</div>',
      '</template>',
    ].join('\n'),
    'external.ts': [
      "import { Component } from '@angular/core';",
      "@Component({ templateUrl: './external.html' })",
      'export class External { items: { id: number }[] = []; }',
      "@Component({ templateUrl: './external.html' })",
      'export class AnotherOwner { items: { id: number }[] = []; }',
    ].join('\n'),
    'external.html':
      '<li *ngFor="let item of items;" [attr.id]="item.id">{{item.id}}</li>\n@for (item of items; track item.id) { <p>{{item.id}}</p> }\n',
  });
  const findings = performanceFindings(root);
  const angular = findings.find(
    ({ ruleId, file }) => ruleId === 'angular-ngfor-missing-trackby' && file === 'component.ts',
  );
  assert.ok(angular?.fix?.requiresReview);
  assert.match(angular.fix.changes.map(({ after }) => after).join('\n'), /index as i; trackBy: \w+/);
  assert.match(angular.fix.changes.map(({ after }) => after).join('\n'), /return item\.uid/);
  const vue = findings.filter(({ ruleId }) => ruleId === 'vue-v-for-missing-key');
  assert.equal(vue.length, 2);
  assert.ok(vue[0].fix?.requiresReview);
  assert.match(
    vue[0].fix.changes[0].after,
    /v-for="\(row, index\) in rows" :key="row.uid" :id="row.uid" v-show="show"/,
  );
  assert.equal(vue[1].fix, undefined);
  const external = findings.filter(
    ({ ruleId, file }) => ruleId === 'angular-ngfor-missing-trackby' && file === 'external.ts',
  );
  assert.equal(external.length, 2);
  assert.ok(external.every((finding) => finding.fix === undefined));
  const externalFile = path.join(root, 'external.html');
  const sharedTemplate = fs.readFileSync(externalFile);
  previewAndApply(root, [angular, vue[0]]);
  assert.deepEqual(fs.readFileSync(externalFile), sharedTemplate);
  assert.doesNotMatch(fs.readFileSync(path.join(root, 'View.vue'), 'utf8'), /:key="row.uid \+ row.kind"/);
  const remainingVue = performanceFindings(root).filter(({ ruleId }) => ruleId === 'vue-v-for-missing-key');
  assert.equal(remainingVue.length, 1, 'the applied template edit removes only the verified Vue finding');
  assert.equal(remainingVue[0].fix, undefined);
});

test('Vue-only projects report previews through standalone and combined scans', (context) => {
  const root = optedInProject(context, {
    'View.vue': '<template><span v-for="item of items" v-bind:id="item.id" /></template>',
  });
  const combined = run(root, ['perf', '--with=a11y', '--json']);
  assert.equal(combined.status, 1, combined.stderr);
  const { performance }: { performance: { stdout: string } } = JSON.parse(combined.stdout);
  const { findings }: { findings: Finding[] } = JSON.parse(performance.stdout);
  assert.ok(findings.some(({ ruleId, fix }) => ruleId === 'vue-v-for-missing-key' && fix?.requiresReview));
  for (const args of [
    ['perf', 'View.vue', '--json'],
    ['perf', '--json'],
    ['check', '--only', 'perf', '--json'],
  ]) {
    const result = run(root, args);
    assert.equal(result.status, 1, result.stderr || result.stdout);
    const report = JSON.parse(result.stdout);
    const finding = (report.performance?.findings ?? report.findings)?.[0];
    assert.equal(finding?.ruleId, 'vue-v-for-missing-key');
    assert.ok(finding.fix?.requiresReview);
  }
  for (const [checker, shared] of [
    ['perf', '0'],
    ['a11y', '1'],
    ['a11y', undefined],
  ] as const) {
    const editor = run(root, [checker, '-p', '.', '--json'], {
      LOADWISE_EDITOR_SCAN: '1',
      LOADWISE_EDITOR_SHARED_MARKUP: shared,
    });
    assert.equal(editor.status, 1, editor.stderr || editor.stdout);
    const report: { scannedFiles: number; findings: Finding[] } = JSON.parse(editor.stdout);
    assert.equal(report.scannedFiles, 1);
    assert.ok(report.findings.find(({ ruleId }) => ruleId === 'vue-v-for-missing-key')?.fix?.requiresReview);
  }
  const accessibility = run(root, ['a11y', '-p', '.', '--json'], {
    LOADWISE_EDITOR_SCAN: '1',
    LOADWISE_EDITOR_SHARED_MARKUP: '0',
  });
  assert.equal(accessibility.status, 0, accessibility.stderr || accessibility.stdout);
  assert.deepEqual(JSON.parse(accessibility.stdout).findings, []);
});

test('Vue tracking reports honor review comments on the same or previous line', (context) => {
  const root = optedInProject(context, {
    'View.vue': [
      '<template>',
      '  <!-- loadwise-reviewed vue-v-for-missing-key -- previous line -->',
      '  <div v-for="item of items" />',
      '  <div v-for="item of items" /> <!-- loadwise-reviewed vue-v-for-missing-key -- same line -->',
      '  <div v-for="item of items" />',
      '</template>',
    ].join('\n'),
  });
  const result = run(root, ['perf', 'View.vue', '--json']);
  assert.equal(result.status, 1, result.stderr || result.stdout);
  const active: { findings: Finding[] } = JSON.parse(result.stdout);
  assert.deepEqual(
    active.findings.map(({ line }) => line),
    [5],
  );
  const contextual = run(root, ['perf', 'View.vue', '--include-contextual', '--json']);
  assert.equal(contextual.status, 1, contextual.stderr || contextual.stdout);
  const all: { findings: Finding[] } = JSON.parse(contextual.stdout);
  assert.deepEqual(
    all.findings
      .sort((left, right) => (left.line ?? 0) - (right.line ?? 0))
      .map(({ line, contextualReason }) => [line, contextualReason]),
    [
      [3, 'Reviewed in source: previous line'],
      [4, 'Reviewed in source: same line'],
      [5, undefined],
    ],
  );
});

test('Vue tracking defers when object bindings or dynamic arguments could supply a key', (context) => {
  const root = optedInProject(context, {
    'View.vue': [
      '<template>',
      '  <div v-for="row in rows" v-bind="{ key: row.id }" />',
      '  <div v-for="row in rows" v-bind="row.attributes" />',
      '  <div v-for="row in rows" :[attribute]="row.id" />',
      '  <div v-for="row in rows" :id="row.id" />',
      '  <div v-for="row in rows" v-on="listeners" />',
      '</template>',
    ].join('\n'),
  });
  const result = run(root, ['perf', 'View.vue', '--json']);
  assert.equal(result.status, 1, result.stderr || result.stdout);
  const { findings }: { findings: Finding[] } = JSON.parse(result.stdout);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [5, 6],
  );
  assert.ok(findings[0].fix?.requiresReview);
});

test('explicit Vue scans keep project-wide schema and security findings out of scope', (context) => {
  const root = optedInProject(context, {
    'View.vue': '<template><span v-for="item of items" :id="item.id" /></template>',
    'prisma/schema.prisma': [
      'datasource db {',
      '  provider = "postgresql"',
      '}',
      'model Category {',
      '  id String @id',
      '  storeId String',
      '  slug String',
      '  @@index([storeId])',
      '  @@unique([storeId, slug])',
      '}',
    ].join('\n'),
    Dockerfile: 'FROM node:latest\nUSER node\n',
  });
  const standalone = run(root, ['perf', 'View.vue', '--include-contextual', '--json']);
  assert.equal(standalone.status, 1, standalone.stderr);
  const { findings }: { findings: Finding[] } = JSON.parse(standalone.stdout);
  assert.deepEqual(
    findings.map(({ file }) => file),
    ['View.vue'],
  );
  const combined = run(root, ['perf', 'View.vue', '--with=sec', '--include-contextual', '--json']);
  assert.equal(combined.status, 2, combined.stderr);
  const { performance, security } = JSON.parse(combined.stdout);
  assert.deepEqual(
    JSON.parse(performance.stdout).findings.map((finding: Finding) => finding.file),
    ['View.vue'],
  );
  assert.equal(security.code, 2);
  const securityReport = JSON.parse(security.stdout);
  assert.deepEqual(securityReport.findings, []);
  assert.match(securityReport.skippedFiles[0].reason, /only explicit markup files/i);
});

test('barrel proofs evict old parses as new package paths are visited', (context) => {
  const root = optedInProject(context, { 'index.js': 'export {};' });
  const firstPath = path.join(root, 'index.js');
  const first = readSource(firstPath);
  assert.ok(first);
  const cacheCapacity = 64;
  for (let i = 0; i < cacheCapacity; i++) {
    const filename = path.join(root, `module-${i}.js`);
    fs.writeFileSync(filename, 'export {};');
    readSource(filename);
  }
  assert.notEqual(readSource(firstPath), first);
});

test('barrel proofs reuse the parse of an unchanged package file and parse it again after any change', (context) => {
  const root = optedInProject(context, { 'index.js': 'export { a } from "./a.js";\n' });
  const barrelFile = path.join(root, 'index.js');
  const first = readSource(barrelFile);
  assert.ok(first);
  assert.equal(readSource(barrelFile), first);
  fs.writeFileSync(barrelFile, 'export { b } from "./b.js";\n');
  const rewritten = readSource(barrelFile);
  assert.notEqual(rewritten, first);
  assert.match(rewritten?.text ?? '', /"\.\/b\.js"/);
});
