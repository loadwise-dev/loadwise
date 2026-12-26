import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawn, spawnSync } from 'node:child_process';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import type { TestContext } from 'node:test';
import ts from 'typescript';
import type { Finding } from '../../../lib/shared/types.js';

const cli = path.join(import.meta.dirname, '../../../bin/loadwise.js');

test('interactive checker and unified fixes remove only approved import siblings', async (context) => {
  const root = tempDirectory(context, 'unused-import-approval-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module","main":"index.ts"}');
  const terminal = path.join(root, 'tty.cjs');
  fs.writeFileSync(terminal, "Object.defineProperty(process.stdin, 'isTTY', { value: true });");
  const file = path.join(root, 'index.ts');
  const source = "import { first, second, used } from 'x';\nexport const value = used;\n";
  for (const args of [
    ['maint', '--fix'],
    ['fix', '--interactive', '--only', 'maint', '--rule', 'unused-import', '--no-verify-types'],
  ]) {
    for (const answer of ['n', 'y']) {
      fs.writeFileSync(file, source);
      const child = spawn(process.execPath, ['--require', terminal, cli, ...args, '--no-format', '--no-comments'], {
        cwd: root,
        windowsHide: true,
      });
      context.after(() => child.kill());
      const answers = ['y', answer];
      let output = '';
      let pending = '';
      child.stderr.setEncoding('utf8').on('data', (chunk: string) => (output += chunk));
      child.stdout.setEncoding('utf8').on('data', (chunk: string) => {
        output += chunk;
        pending += chunk;
        if (!pending.includes('uit: ') && !pending.includes('[y/N/a/q] ')) return;
        pending = '';
        child.stdin.write(`${answers.shift() ?? 'q'}\n`);
      });
      const status = await new Promise((resolve, reject) => {
        child.on('error', reject);
        child.on('close', resolve);
      });
      assert.equal(status, 0, output);
      assert.deepEqual(answers, [], output);
      assert.equal(
        fs.readFileSync(file, 'utf8'),
        source.replace(answer === 'y' ? 'first, second, ' : 'first, ', ''),
        output,
      );
    }
  }
});

// `loadwise fix` stages every finding of a file together, so identical edits from findings of one
// import must collapse into one change and different ones must not overlap.
function fixEveryUnusedImport(context: TestContext, source: string, comments = false): string {
  const root = tempDirectory(context, 'unused-bindings-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.mkdirSync(path.join(root, 'src'));
  const file = path.join(root, 'src', 'm.ts');
  fs.writeFileSync(file, source);
  const args = [cli, 'fix', '--all', 'maint', '--rule', 'unused-import', '--no-verify-types'];
  if (!comments) args.push('--no-comments');
  const run = spawnSync(process.execPath, args, { cwd: root, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr + run.stdout);
  return fs.readFileSync(file, 'utf8');
}

test('removing a whole import leaves no rationale comment above the next statement', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import type { Unused } from 'x';\nexport const v = 1;\n", true),
    'export const v = 1;\n',
  );
});

test('every unused name of one import is removed in one run, wherever it sits', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import { c, a, b } from 'x';\nexport const v = c;\n"),
    "import { c } from 'x';\nexport const v = c;\n",
  );
  assert.equal(
    fixEveryUnusedImport(context, "import { a, c, b } from 'x';\nexport const v = c;\n"),
    "import { c } from 'x';\nexport const v = c;\n",
  );
});

test('a used default with only unused named imports keeps just the default', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import d, { a, b } from 'x';\nexport const v = d;\n"),
    "import d from 'x';\nexport const v = d;\n",
  );
});

test('an import with every name unused is removed once', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import d, { a, b } from 'x';\nexport const v = 1;\n"),
    'export const v = 1;\n',
  );
});

test('an unused import alone on line 1 is removed with a following import kept', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import { a } from 'x';\nimport { c } from 'y';\nexport const v = c;\n"),
    "import { c } from 'y';\nexport const v = c;\n",
  );
});

// Two ids of one import carry the same rewrite; the second must read as done, not as stale.
test('--fix --only with two ids of one import applies once and reports the second as applied', (context) => {
  const root = tempDirectory(context, 'unused-bindings-only-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.mkdirSync(path.join(root, 'src'));
  const file = path.join(root, 'src', 'm.ts');
  fs.writeFileSync(file, "import { a, b, c } from 'x';\nexport const v = c;\n");
  const scanRun = spawnSync(process.execPath, [cli, 'maint', '--json'], {
    cwd: root,
    encoding: 'utf8',
  });
  const ids: string[] = JSON.parse(scanRun.stdout.slice(scanRun.stdout.indexOf('{')))
    .findings.filter((finding: Finding) => finding.ruleId === 'unused-import')
    .map((finding: Finding) => finding.id);
  assert.equal(ids.length, 2, scanRun.stderr + scanRun.stdout);
  const single = spawnSync(
    process.execPath,
    [cli, 'fix', '--only', 'maint', '--id', ids[0], '--no-comments', '--no-verify-types'],
    { cwd: root, encoding: 'utf8' },
  );
  assert.equal(single.status, 0, single.stderr + single.stdout);
  assert.equal(fs.readFileSync(file, 'utf8'), "import { b, c } from 'x';\nexport const v = c;\n");
  fs.writeFileSync(file, "import { a, b, c } from 'x';\nexport const v = c;\n");
  const run = spawnSync(process.execPath, [cli, 'maint', '--fix', '--only', ids.join(','), '--no-comments'], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(run.status, 0, run.stderr + run.stdout);
  assert.doesNotMatch(run.stdout, /changed since the scan/);
  assert.equal(fs.readFileSync(file, 'utf8'), "import { c } from 'x';\nexport const v = c;\n");
});

test('fixing an unused import keeps a sibling that only the configured JSX factory reads', (context) => {
  const root = tempDirectory(context, 'unused-bindings-jsx-factory-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    '{"compilerOptions":{"jsx":"react","jsxFactory":"h","module":"esnext","target":"es2022"}}',
  );
  fs.mkdirSync(path.join(root, 'src'));
  const file = path.join(root, 'src', 'view.tsx');
  const text = [
    "import { h, unused, label } from 'preact';",
    'export function identity(h: string) { return h; }',
    'export const view = <div>{label}</div>;',
    '',
  ].join('\n');
  fs.writeFileSync(file, text);
  const run = spawnSync(process.execPath, [cli, 'maint', '--fix', '--yes', '--no-comments'], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(run.status, 0, run.stderr + run.stdout);
  assert.equal(fs.readFileSync(file, 'utf8'), text.replace('h, unused, label', 'h, label'));
});

test('CLI function fixes preserve execution, imports, ASI and directive boundaries', (context) => {
  const root = tempDirectory(context, 'unused-functions-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.writeFileSync(path.join(root, 'effects.js'), "export const start = process.stdout.write('start ');\n");
  const file = path.join(root, 'main.js');
  const before = [
    "import './effects.js';",
    'function entry() {',
    '  function directiveMarker() {}',
    "  'custom directive';",
    '  function plainUnused() {}',
    '  const marker = process.stdout.write.bind(process.stdout)',
    "  marker('first ')",
    '  function between() {}',
    "  (() => marker('last'))()",
    '}',
    'entry();',
    '',
  ].join('\n');
  fs.writeFileSync(file, before);
  const execute = () => spawnSync(process.execPath, [file], { cwd: root, encoding: 'utf8' });
  const baseline = execute();
  assert.equal(baseline.status, 0, baseline.stderr);
  assert.equal(baseline.stdout, 'start first last');
  const fix = () =>
    spawnSync(process.execPath, [cli, 'fix', '--yes', 'maint', '--rule', 'unused-local-function'], {
      cwd: root,
      encoding: 'utf8',
    });
  const first = fix();
  assert.equal(first.status, 0, first.stderr + first.stdout);
  const after = fs.readFileSync(file);
  const edited = after.toString();
  assert.doesNotMatch(edited, /function (?:plainUnused|between|directiveMarker)/);
  assert.match(edited, /;\s*'custom directive'/);
  assert.equal(execute().stdout, baseline.stdout);
  const rescan = spawnSync(process.execPath, [cli, 'maint', '--json'], { cwd: root, encoding: 'utf8' });
  assert.equal(rescan.status, 0, rescan.stderr + rescan.stdout);
  assert.ok(!JSON.parse(rescan.stdout).findings.some((finding: Finding) => finding.ruleId === 'unused-local-function'));
  const second = fix();
  assert.equal(second.status, 0, second.stderr + second.stdout);
  assert.deepEqual(fs.readFileSync(file), after);
});

test('batch fixes preserve import.meta when the other module marker can be deleted', (context) => {
  const root = tempDirectory(context, 'unused-function-module-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.writeFileSync(path.join(root, 'dependency.ts'), 'export type Unused = string;\nexport const unusedValue = 1;\n');
  const source = 'function unused() { return import.meta.url; }\nconst _private = 1;\n';
  const typeOnly = path.join(root, 'types-only.ts');
  const value = path.join(root, 'value-import.ts');
  const bare = path.join(root, 'bare-import.ts');
  const exported = path.join(root, 'explicit-export.ts');
  const forwarded = path.join(root, 'forwarded-type.ts');
  fs.writeFileSync(typeOnly, "import type { Unused } from './dependency.js';\n" + source);
  fs.writeFileSync(value, "import { unusedValue } from './dependency.js';\n" + source);
  fs.writeFileSync(bare, "import './dependency.js';\n" + source);
  fs.writeFileSync(exported, source + 'export {};\n');
  fs.writeFileSync(forwarded, "export type { Unused } from './dependency.js';\n" + source);
  const fix = (mode: string) => {
    const run = spawnSync(process.execPath, [cli, 'fix', mode, 'maint', '--no-verify-types'], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.equal(run.status, 0, run.stderr + run.stdout);
  };
  fix('--yes');
  assert.equal(fs.readFileSync(typeOnly, 'utf8'), source);
  assert.doesNotMatch(fs.readFileSync(bare, 'utf8'), /function unused/);
  assert.doesNotMatch(fs.readFileSync(exported, 'utf8'), /function unused/);
  fix('--all');
  assert.equal(fs.readFileSync(value, 'utf8'), source);
  assert.match(fs.readFileSync(forwarded, 'utf8'), /function unused/);
  for (const file of [typeOnly, value, bare, exported, forwarded]) {
    assert.ok(ts.isExternalModule(ts.createSourceFile(file, fs.readFileSync(file, 'utf8'), ts.ScriptTarget.Latest)));
  }
});

test('batch fixes preserve sloppy function behavior after removing consecutive declarations', (context) => {
  const root = tempDirectory(context, 'unused-function-directive-');
  const file = path.join(root, 'main.cjs');
  const original = [
    'function example() {',
    '  function obsolete() {}',
    '  const spare = 1;',
    '  "use strict";',
    '  return this === globalThis;',
    '}',
    'process.stdout.write(String(example()));',
    '',
  ].join('\n');
  fs.writeFileSync(file, original);
  const execute = () => spawnSync(process.execPath, [file], { cwd: root, encoding: 'utf8' });
  const before = execute();
  assert.equal(before.status, 0, before.stderr);
  assert.equal(before.stdout, 'true');
  const fix = spawnSync(process.execPath, [cli, 'fix', '--yes', 'maint'], { cwd: root, encoding: 'utf8' });
  assert.equal(fix.status, 0, fix.stderr + fix.stdout);
  assert.doesNotMatch(fs.readFileSync(file, 'utf8'), /function obsolete|const spare/);
  const after = execute();
  assert.equal(after.status, 0, after.stderr);
  assert.equal(after.stdout, before.stdout);
});

test('reviewed batch fixes preserve JavaScript statement boundaries across a removable import', (context) => {
  const root = tempDirectory(context, 'unused-function-import-boundary-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.writeFileSync(path.join(root, 'dependency.js'), 'export const unusedValue = 1;\n');
  fs.writeFileSync(path.join(root, 'side-effects.js'), "process.stdout.write('bare ');\n");
  const file = path.join(root, 'main.js');
  const original = [
    "import './side-effects.js';",
    'export {};',
    "process.stdout.write('first ')",
    'function obsolete() {}',
    "import { unusedValue } from './dependency.js';",
    "(() => process.stdout.write('last'))()",
    '',
  ].join('\n');
  fs.writeFileSync(file, original);
  const execute = () => spawnSync(process.execPath, [file], { cwd: root, encoding: 'utf8' });
  const before = execute();
  assert.equal(before.status, 0, before.stderr);
  assert.equal(before.stdout, 'bare first last');
  const fix = spawnSync(process.execPath, [cli, 'fix', '--all', 'maint'], { cwd: root, encoding: 'utf8' });
  assert.equal(fix.status, 0, fix.stderr + fix.stdout);
  const edited = fs.readFileSync(file, 'utf8');
  assert.doesNotMatch(edited, /function obsolete|unusedValue/);
  assert.match(edited, /import '\.\/side-effects\.js';/);
  const after = execute();
  assert.equal(after.status, 0, after.stderr);
  assert.equal(after.stdout, before.stdout);
});
