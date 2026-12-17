import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';
import { tempProject } from './temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const checkers = ['performance', 'reliability', 'maintainability', 'security'];
const source = 'export function double(value: number) {\n  return value * 2;\n}\n';
const brokenSource = 'export const = ;\n';

function project(context: TestContext, files: FileMap) {
  const tsconfig = JSON.stringify({ compilerOptions: { allowJs: true, strict: true }, include: ['src', 'test'] });
  const manifest = JSON.stringify({ name: 'app', private: true });
  return tempProject(
    context,
    { 'package.json': manifest, 'tsconfig.json': tsconfig, 'src/app.ts': source, ...files },
    { isolate: false, prefix: 'loadwise-unparsed-' },
  );
}

function check(root: string) {
  const run = spawnSync(process.execPath, [cli, 'check', '--json', '--only', 'perf,rel,maint,sec'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0' },
    timeout: 120000,
  });
  const coverage: Record<string, { status: string }> = JSON.parse(run.stdout)._coverage ?? {};
  return { code: run.status, stderr: run.stderr, coverage };
}

test('a test fixture that does not parse is noted but leaves every checker complete', (context) => {
  const root = project(context, { 'test/fixtures/syntax-error.js': brokenSource });
  const run = check(root);
  assert.notEqual(run.code, 2, run.stderr);
  for (const checker of checkers) assert.equal(run.coverage[checker]?.status, undefined, checker);
  assert.match(run.stderr, /syntax-error\.js.*Skipped that file, which does not parse\./);
});

// A sample project under tests/ has its own package.json, so its path within that package names no test folder.
test('a broken file in a sample project under a test folder leaves every checker complete', (context) => {
  const root = project(context, {
    'test/projects/live/package.json': '{ "name": "live", "private": true }',
    'test/projects/live/schemas/syntax-error.js': brokenSource,
  });
  const run = check(root);
  assert.notEqual(run.code, 2, run.stderr);
  for (const checker of checkers) assert.equal(run.coverage[checker]?.status, undefined, checker);
});

test('a workspace config extending a base from an uninstalled package is noted without marking incomplete', (context) => {
  const root = project(context, {
    'package.json': JSON.stringify({ name: 'root', private: true, workspaces: ['examples/*'] }),
    'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true }, include: ['**/*'] }),
    'examples/astro/package.json': '{ "name": "astro-example", "private": true }',
    'examples/astro/tsconfig.json': JSON.stringify({ extends: 'astro/tsconfigs/strict', include: ['**/*.ts'] }),
    'examples/astro/src/page.ts': source,
  });
  const run = check(root);
  assert.notEqual(run.code, 2, run.stderr);
  for (const checker of checkers) assert.equal(run.coverage[checker]?.status, undefined, checker);
  assert.match(run.stderr, /File 'astro\/tsconfigs\/strict' not found\. Checked with this config's own settings/);
});

test('a source file that does not parse still marks the checkers incomplete', (context) => {
  const root = project(context, { 'src/broken.js': brokenSource });
  const run = check(root);
  assert.equal(run.code, 2, run.stderr);
  for (const checker of checkers) assert.equal(run.coverage[checker]?.status, 'incomplete', checker);
});

// TypeScript asserts that a JSON diagnostic names the file in its own slash form, which a Windows path does not.
test('a malformed package.json under a nested folder does not crash the maintainability checker', (context) => {
  const root = project(context, { 'test/fixtures/bad-json/package.json': '{ "main": "index.js", }}\n' });
  const run = spawnSync(process.execPath, [cli, 'maint', '--json', '.'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0' },
    timeout: 120000,
  });
  assert.notEqual(run.status, 2, run.stderr);
  assert.doesNotMatch(run.stderr, /Debug Failure|Unexpected Loadwise error/);
});
