import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { showUnprovenRulesInChildren } from '../../shared/show-review-first.js';
import { tempProject } from '../../shared/temp-project.js';
import { locations, runCli, scanProject } from '../cli/scan-project.js';

showUnprovenRulesInChildren();

const membership = 'array-repeated-membership';
const membershipSource = [
  'export function check(keys: string[], payload: string) {',
  '  const ids: string[] = JSON.parse(payload);',
  '  return keys.map((key) => ids.includes(key));',
  '}',
].join('\n');

function scan(root: string, args: readonly string[]) {
  const result = runCli(root, ['perf', ...args, '--json']);
  return { ...result, report: result.stdout ? JSON.parse(result.stdout) : undefined };
}

// The membership rule needs the array type, so each finding proves its type import resolved.
const aliasedSources = {
  'src/lib/types.ts': 'export type Ids = string[];',
  'src/app/types.ts': 'export type AppIds = string[];',
  'src/index.ts': [
    "import type { Ids } from 'lib/types';",
    "import type { AppIds } from '@app/types';",
    'export function check(keys: string[], payload: string) {',
    '  const ids: Ids = JSON.parse(payload);',
    '  return keys.map((key) => ids.includes(key));',
    '}',
    'export function checkApp(keys: string[], payload: string) {',
    '  const ids: AppIds = JSON.parse(payload);',
    '  return keys.map((key) => ids.includes(key));',
    '}',
  ].join('\n'),
};

function assertAliasLines(context: TestContext, configs: Record<string, string>, lines: number[]) {
  const { findings } = scanProject(context, { ...aliasedSources, ...configs });
  assert.deepEqual(
    locations(findings, membership),
    lines.map((line) => `src/index.ts:${line}`),
  );
}

test('baseUrl imports resolve with paths, when inherited, and behind an explicit wildcard', (context) => {
  const options = { target: 'es2022', module: 'commonjs' };
  const config = (compilerOptions: object, extended?: string) =>
    JSON.stringify({ extends: extended, compilerOptions, include: ['src'] });
  const appPath = { '@app/*': ['app/*'] };
  assertAliasLines(context, { 'tsconfig.json': config({ ...options, baseUrl: './src', paths: appPath }) }, [5, 9]);
  assertAliasLines(
    context,
    {
      'config/base.json': JSON.stringify({ compilerOptions: { ...options, baseUrl: '../src' } }),
      'tsconfig.json': config({ paths: appPath }, './config/base.json'),
    },
    [5, 9],
  );
  const wildcard = { '*': ['missing/*', 'vendor/*'], ...appPath };
  assertAliasLines(context, { 'tsconfig.json': config({ ...options, baseUrl: './src', paths: wildcard }) }, [9]);
});

test('compiler options that TypeScript has deprecated or removed do not stop a scan', (context) => {
  const optionSets = [
    { esModuleInterop: false },
    { allowSyntheticDefaultImports: false },
    { alwaysStrict: false },
    { downlevelIteration: true },
    { outFile: 'out.js', module: 'amd', moduleResolution: 'node10' },
    { moduleResolution: 'node' },
    { moduleResolution: 'node10', module: 'umd' },
    { moduleResolution: 'node10', module: 'system' },
    { target: 'es5', lib: ['es2022'] },
    { importsNotUsedAsValues: 'error' },
    { preserveValueImports: true },
    { suppressExcessPropertyErrors: true },
  ];
  for (const compilerOptions of optionSets) {
    const root = tempProject(context, {
      'src/index.ts': membershipSource,
      'tsconfig.json': JSON.stringify({
        compilerOptions: { target: 'es2022', module: 'commonjs', ...compilerOptions },
        include: ['src'],
      }),
    });
    const { report, stderr } = scan(root, ['-p', 'tsconfig.json']);
    assert.deepEqual(locations(report.findings, membership), ['src/index.ts:3'], JSON.stringify(compilerOptions));
    assert.doesNotMatch(stderr, /Note:|has been removed|Unknown compiler option/, JSON.stringify(compilerOptions));
  }
});

test('a missing `types` entry is noted on stderr instead of aborting the scan', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { types: ['vitest/globals'], module: 'commonjs', target: 'es2022' },
      include: ['index.ts'],
    }),
    'index.ts': 'export const answer = 42;\n',
  });
  const result = scan(root, ['-p', 'tsconfig.json']);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /Note: type libraries not installed \(vitest\/globals\)/);
  assert.equal(result.report.scannedFiles, 1);
});

test('clean and flagged files, overlapping configs and invalid inputs have their own exit codes', (context) => {
  const root = tempProject(context, {
    'flag.ts': membershipSource,
    'clean.ts': 'export const message = "ok";',
    'types.d.ts': 'export declare const label: string;',
    'bad.ts': 'export const broken = ;',
    'one.json': '{"compilerOptions":{"target":"ES2022"},"files":["flag.ts"]}',
    'two.json': '{"compilerOptions":{"target":"ES2022"},"files":["flag.ts","clean.ts","types.d.ts"]}',
    'tsconfig.json': '{"files":[],"references":[{"path":"./one.json"},{"path":"./two.json"}]}',
  });
  const solution = scan(root, ['-p', 'tsconfig.json']);
  assert.equal(solution.status, 1, solution.stderr);
  assert.equal(solution.report.scannedFiles, 2);
  assert.equal(solution.report.findings.length, 1);
  // The directory also covers bad.ts, outside both referenced projects.
  const directory = scan(root, ['-p', '.']);
  assert.equal(directory.status, 2, directory.stderr);
  assert.equal(directory.report.scannedFiles, 2);
  assert.equal(directory.report.findings.length, 1);
  assert.deepEqual(
    directory.report.skippedFiles.map(({ file }: { file: string }) => file),
    ['bad.ts'],
  );
  assert.equal(scan(root, ['clean.ts']).status, 0);
  assert.equal(scan(root, ['flag.ts']).status, 1);
  for (const args of [['bad.ts'], ['missing.ts'], ['-p', 'missing.json']]) {
    const result = scan(root, args);
    assert.equal(result.status, 2, result.stdout);
    assert.ok(result.stderr.trim() || result.stdout.includes('skippedFiles'), args.join(' '));
  }
});

test('array binding holes keep per-item and invariant JSON checks apart', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': '{"compilerOptions":{"allowJs":true},"files":["rows.cjs"]}',
    'rows.cjs': [
      'exports.changed = (rows, expected) => rows.filter(([, value]) =>',
      '  JSON.stringify(value) !==',
      '  JSON.stringify(expected));',
    ].join('\n'),
  });
  const { report } = scan(root, ['-p', '.', '--include-contextual']);
  assert.deepEqual(
    report.findings.map(({ ruleId, line }: { ruleId: string; line: number }) => [ruleId, line]),
    [['json-stringify-in-loop', 3]],
  );
});

test('a Vue-only project is scanned', (context) => {
  const root = tempProject(context, {
    'App.vue': '<template><span v-for="item of items" /></template>',
  });
  const { report, stderr } = scan(root, ['-p', '.']);
  assert.equal(report.scannedFiles, 1, stderr);
  assert.ok(report.findings.some(({ ruleId }: { ruleId: string }) => ruleId === 'vue-v-for-missing-key'));
});

test('crash listeners held in a variable and Angular templates are reported', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'es2022', module: 'commonjs', experimentalDecorators: true, types: [] },
      include: ['src'],
    }),
    'node_modules/@angular/core/index.d.ts': 'export declare function Component(metadata: object): ClassDecorator;',
    'src/node.d.ts': 'declare const process: { on(event: string, listener: (error: unknown) => void): void };',
    'src/handler.ts': [
      'let onCrash = (error: unknown) => { console.error(error); };',
      "process.on('uncaughtException', onCrash);",
      'export async function run(work: () => Promise<void>) { try { await work(); } catch {} }',
    ].join('\n'),
    'src/widget.ts': [
      "import { Component } from '@angular/core';",
      "@Component({ selector: 'app-widget', templateUrl: './widget.html' })",
      'export class Widget {}',
    ].join('\n'),
    'src/widget.html': '<li *ngFor="let item of items">{{ item }}</li>',
  });
  const ruleIds = ['perf', 'rel'].flatMap((checker) =>
    JSON.parse(runCli(root, [checker, '-p', '.', '--json']).stdout).findings.map(
      ({ ruleId }: { ruleId: string }) => ruleId,
    ),
  );
  assert.ok(ruleIds.includes('angular-ngfor-missing-trackby'), ruleIds.join());
  assert.ok(ruleIds.includes('swallowed-error'), ruleIds.join());
});

test('the edits of a scan cover builders that reuse rule helpers', (context) => {
  const root = tempProject(context, {
    'serial.ts': [
      'declare function first(): Promise<number>;',
      'declare function second(): Promise<number>;',
      'export async function load() {',
      '  const [left, right] = [await first(), await second()];',
      "  const response = await fetch('https://example.test/data');",
      '  return [left, right, response];',
      '}',
    ].join('\n'),
    'tsconfig.json': '{"compilerOptions":{"target":"ES2022","lib":["ES2022","DOM"]},"files":["serial.ts"]}',
  });
  const fixed = ['perf', 'rel'].flatMap((checker) =>
    JSON.parse(runCli(root, [checker, '-p', '.', '--json']).stdout)
      .findings.filter(({ fix }: { fix?: object }) => fix)
      .map(({ ruleId }: { ruleId: string }) => ruleId),
  );
  assert.deepEqual(fixed.sort(), ['http-call-without-timeout', 'serial-awaits-in-literal']);
});

test('each project resolves uninstalled sibling names in its own workspace', (context) => {
  const root = tempProject(context, {}, { isolate: false });
  for (const mode of ['sync', 'async']) {
    const files = {
      'package.json': '{"private":true,"workspaces":["packages/*"]}',
      'tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true},"include":["packages"]}',
      'packages/common/package.json': '{"name":"@scope/common","main":"dist/index.js"}',
      'packages/common/src/index.ts': mode === 'sync' ? 'export function send() {}' : 'export async function send() {}',
      'packages/app/package.json': '{"name":"@scope/app"}',
      'packages/app/src/use.ts': "import { send } from '@scope/common';\nexport async function run() { send(); }",
    };
    for (const [name, contents] of Object.entries(files)) {
      fs.mkdirSync(path.dirname(path.join(root, mode, name)), { recursive: true });
      fs.writeFileSync(path.join(root, mode, name), contents);
    }
  }
  // Empty async implementations are contextual. This test checks which sibling was resolved.
  const result = runCli(root, [
    'rel',
    '-p',
    'sync/tsconfig.json',
    '-p',
    'async/tsconfig.json',
    '--json',
    '--include-contextual',
  ]);
  assert.ok(result.status === 0 || result.status === 1, result.stderr);
  const floating = JSON.parse(result.stdout).findings.filter(
    ({ ruleId }: { ruleId: string }) => ruleId === 'floating-promise',
  );
  assert.deepEqual(
    floating.map(({ file }: { file: string }) => file.replaceAll('\\', '/')),
    ['async/packages/app/src/use.ts'],
    result.stderr,
  );
});
