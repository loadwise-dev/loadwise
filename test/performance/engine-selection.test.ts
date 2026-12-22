import test from 'node:test';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { execFileSync, spawnSync } from 'node:child_process';
import { parseReport } from '../types/cli-report.js';
import * as nativeRuntime from '../../lib/performance/engine/native-runtime.js';
import { isExpectedCliError } from '../../lib/shared/system/sentry.js';
import { showReviewFirst } from '../shared/show-review-first.js';
import { showUnprovenRulesInChildren } from '../shared/show-review-first.js';

showUnprovenRulesInChildren();

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const [major, minor] = process.versions.node.split('.').map(Number);
let nativeSkip: string | false = major < 22 || (major === 22 && minor < 13) ? 'native requires Node 22.13+' : false;
try {
  if (!nativeSkip) nativeRuntime.executable();
} catch {
  nativeSkip = 'optional native compiler is absent';
}
function fixture(context: TestContext) {
  const files = {
    // A parsed array has an unknown, possibly large size, so the includes() finding is enforced,
    // not contextual.
    'flag.ts':
      'export function check(keys: string[], raw: string) { const ids: string[] = JSON.parse(raw); return keys.map(key => ids.includes(key)); }',
    'clean.ts': 'export const message = "ok";',
    'tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true},"files":["flag.ts","clean.ts"]}',
    'base.json': '{"compilerOptions":{"target":"ES2022","moduleResolution":"classic"},"files":["flag.ts","clean.ts"]}',
    'bad.ts': 'export const broken = ;',
    // Reports at exit whether any native engine module was loaded into the CLI process.
    // Named like a tool config, which the note on JavaScript a tsconfig leaves out does not list.
    'probe.config.mjs': [
      "import { registerHooks } from 'node:module';",
      'let nativeLoaded = false;',
      'registerHooks({',
      '  load(url, context, nextLoad) {',
      '    if (/[\\\\/]lib[\\\\/]performance[\\\\/]engine[\\\\/]native/.test(url)) nativeLoaded = true;',
      '    return nextLoad(url, context);',
      '  },',
      '});',
      "process.on('exit', () => { if (nativeLoaded) process.stderr.write('native loaded'); });",
    ].join('\n'),
  };
  const directory = tempDirectory(context, 'loadwise-engine-');
  for (const [name, contents] of Object.entries(files)) fs.writeFileSync(path.join(directory, name), contents);
  return (args: string[], nodeOptions: string[] = [], command = 'perf') =>
    spawnSync(process.execPath, [...nodeOptions, bin, ...showReviewFirst([command, ...args])], {
      cwd: directory,
      encoding: 'utf8',
    });
}

test('native startup explains the Windows pipe timeout and preserves other failures', () => {
  const error = nativeRuntime.nativeStartupError(new Error('SyncRpcChannel: timed out connecting to named pipe'));
  assert.ok(error instanceof Error);
  assert.equal(isExpectedCliError(error), true);
  assert.match(error.message, /named pipe.*without --engine native or --native/);

  const unrelated = new Error('SyncRpcChannel: timed out reading from named pipe');
  assert.equal(nativeRuntime.nativeStartupError(unrelated), unrelated);
  assert.equal(isExpectedCliError(unrelated), false);
});

test('auto checks configs with legacy options without loading the native engine', (context) => {
  const run = fixture(context);
  const auto = run(['-p', 'base.json', '--json', '--engine', 'auto'], ['--import', './probe.config.mjs']);
  const js = run(['-p', 'base.json', '--json', '--engine', 'js']);
  assert.equal(auto.status, 1, auto.stderr);
  assert.equal(js.status, 1, js.stderr);
  assert.deepEqual(JSON.parse(auto.stdout), JSON.parse(js.stdout));
  assert.equal(JSON.parse(auto.stdout).findings.length, 1);
  assert.equal(auto.stderr, '');
  assert.equal(js.stderr, '');
  const text = run(['-p', 'base.json']);
  assert.equal(text.status, 1);
  assert.doesNotMatch(text.stdout, /TypeScript 7/);
  assert.equal(text.stderr, '');
});

test('default and auto match explicit JS on a compatible project', (context) => {
  const run = fixture(context);
  const js = run(['-p', 'tsconfig.json', '--json', '--engine', 'js']);
  for (const engine of [[], ['--engine', 'auto']]) {
    const automatic = run(['-p', 'tsconfig.json', '--json', ...engine], ['--import', './probe.config.mjs']);
    assert.equal(automatic.status, 1, automatic.stderr);
    assert.deepEqual(JSON.parse(automatic.stdout), JSON.parse(js.stdout));
    assert.equal(JSON.parse(automatic.stdout).engine, 'js');
    assert.equal(automatic.stderr, '');
  }
  assert.deepEqual(
    JSON.parse(run(['flag.ts', '--json']).stdout),
    JSON.parse(run(['flag.ts', '--json', '--engine', 'js']).stdout),
  );
});

test('explicit native runs the native engine on a compatible project', { skip: nativeSkip }, (context) => {
  const result = fixture(context)(
    ['-p', 'tsconfig.json', '--json', '--engine', 'native'],
    ['--import', './probe.config.mjs'],
  );
  assert.equal(result.status, 1, result.stderr);
  assert.equal(JSON.parse(result.stdout).engine, 'native');
  assert.equal(result.stderr, 'native loaded');
});

for (const command of ['rel', 'a11y']) {
  test(`${command} auto uses JS for named source files`, (context) => {
    const result = fixture(context)(
      ['flag.ts', '--json', '--engine', 'auto'],
      ['--import', './probe.config.mjs'],
      command,
    );
    assert.equal(result.status, 0, result.stderr);
    const report = parseReport(result.stdout);
    assert.equal(report.engine, 'js');
    assert.equal(report.scannedFiles, 1);
    assert.equal(result.stderr, '');
  });
}

test('forced native still rejects an incompatible config with exit 2', { skip: nativeSkip }, (context) => {
  const run = fixture(context);
  for (const args of [['--native'], ['--engine', 'native']]) {
    const result = run([...args, '-p', 'base.json', '--json']);
    assert.equal(result.status, 2, result.stdout);
    assert.match(result.stderr, /classic/i);
    assert.equal(result.stdout, '');
  }
});

test('auto keeps exit 2 for source errors', (context) => {
  const run = fixture(context);
  const result = run(['bad.ts', '--json']);
  assert.equal(result.status, 2, result.stdout);
  assert.ok(result.stderr.trim());
  assert.doesNotMatch(result.stderr, /TypeScript 7 cannot load/);
});

test('--engine js never loads the native engine', (context) => {
  const run = fixture(context);
  for (const project of ['tsconfig.json', 'base.json']) {
    const result = run(['-p', project, '--json', '--engine', 'js'], ['--import', './probe.config.mjs']);
    assert.equal(result.status, 1, result.stderr);
    assert.equal(result.stderr, '');
    assert.equal(JSON.parse(result.stdout).findings.length, 1);
  }
});

test('engine options are validated', (context) => {
  const run = fixture(context);
  for (const args of [
    ['--engine', 'unknown'],
    ['--native', '--engine', 'js'],
    ['--watch', '--engine', 'native'],
  ]) {
    const result = run([...args, '-p', 'tsconfig.json']);
    assert.equal(result.status, 2, result.stdout);
    assert.ok(result.stderr.trim());
  }
});

for (const engine of ['js', 'native']) {
  test(
    `${engine} retains ambient roots and module augmentations for changed sources`,
    { skip: engine === 'native' && nativeSkip },
    (context) => {
      const source = [
        "import type { Directory } from './model';",
        'export function visibleNames(orders: Orders, customers: Directory["customers"], request: UserRequest) {',
        '  const allowed = request.body.allowed;',
        '  const visible = orders.filter(order => allowed.includes(order.customerId));',
        '  return visible.map(order => customers.find(customer => customer.id === order.customerId)?.name);',
        '}',
      ].join('\n');
      const directory = tempProject(context, {
        'tsconfig.json': JSON.stringify({
          compilerOptions: { target: 'ES2022', module: 'CommonJS', types: [] },
          files: ['route.ts', 'other.ts', 'env.d.ts', 'model-augmentation.d.cts', 'request.d.mts'],
        }),
        'env.d.ts': '/// <reference path="./types/order.d.ts" />\ntype Orders = Order[];',
        'types/order.d.ts': 'interface Order { customerId: number; }',
        'request.d.mts': 'export {}; declare global { type UserRequest = { body: { allowed: number[] } }; }',
        'model.ts': 'export interface Directory {}',
        'model-augmentation.d.cts':
          "import './model'; declare module './model' { interface Directory { customers: { id: number; name: string }[]; } }",
        'route.ts': 'export {};',
        'other.ts': source,
      });
      const git = (...args: string[]) => execFileSync('git', args, { cwd: directory, stdio: 'pipe' });
      git('init', '-q');
      git('add', '.');
      git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '-qm', 'baseline');
      fs.writeFileSync(path.join(directory, 'route.ts'), source);
      git('add', 'route.ts');
      function scan(...scope: string[]) {
        const result = spawnSync(
          process.execPath,
          [bin, ...showReviewFirst(['perf', '--project', 'tsconfig.json', '--engine', engine, '--json', ...scope])],
          { cwd: directory, encoding: 'utf8' },
        );
        assert.equal(result.status, 1, result.stderr);
        return parseReport(result.stdout).findings.map(({ file, ruleId, line }) => ({ file, ruleId, line }));
      }
      const expected = [
        { file: 'route.ts', ruleId: 'array-repeated-membership', line: 4 },
        { file: 'route.ts', ruleId: 'array-repeated-find', line: 5 },
      ];
      const full = scan();
      assert.ok(full.some(({ file }) => file === 'other.ts'));
      assert.deepEqual(
        full.filter(({ file }) => file === 'route.ts'),
        expected,
      );
      assert.deepEqual(scan('--staged'), expected);
      assert.deepEqual(scan('--changed-since', 'HEAD'), expected);
    },
  );
}
