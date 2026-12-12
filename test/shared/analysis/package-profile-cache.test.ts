import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { classifyExecutionContext, isPackageToolingEntry } from '../../../lib/shared/analysis/execution-context.js';

function sourceOf(fileName: string, code: string) {
  return ts.createSourceFile(fileName, code, ts.ScriptTarget.Latest, true);
}

function nextTask(): Promise<void> {
  return new Promise((resolve) => setImmediate(resolve));
}

function tempProject(context: test.TestContext, manifest: object): string {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-profile-cache-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify(manifest));
  return root;
}

test('runtime script assignments exclude only the referenced entry from tooling', (context) => {
  const root = tempProject(context, {
    scripts: {
      build: 'node ./scripts/build.ts',
      seed: 'node ./scripts/seed.ts',
      start: 'ENTRY=./scripts/build.ts node app.js',
    },
  });
  assert.equal(isPackageToolingEntry(path.join(root, 'scripts/build.ts')), false);
  assert.equal(isPackageToolingEntry(path.join(root, 'scripts/seed.ts')), true);
});

test('a changed package.json reclassifies files in the same process, including reused SourceFiles', async (context) => {
  const root = tempProject(context, {});
  const manifest = path.join(root, 'package.json');
  // Watch mode keeps the same SourceFile object for unchanged files across refreshes.
  const plain = sourceOf(path.join(root, 'src', 'plain.ts'), 'export const n = 1;');
  assert.equal(classifyExecutionContext(plain).runtime, 'unknown');

  await nextTask();
  fs.writeFileSync(manifest, JSON.stringify({ dependencies: { react: '^19.0.0' } }));
  assert.deepEqual(classifyExecutionContext(plain), {
    runtime: 'browser',
    reasons: ['browser-only package manifest'],
  });
  assert.equal(
    classifyExecutionContext(sourceOf(path.join(root, 'src', 'fresh.ts'), 'export const n = 2;')).runtime,
    'browser',
  );

  await nextTask();
  fs.writeFileSync(manifest, JSON.stringify({ bin: { tool: './cli.js' }, dependencies: { react: '^19.0.0' } }));
  assert.deepEqual(classifyExecutionContext(plain), {
    runtime: 'cli-tooling',
    reasons: ['CLI-only package manifest'],
  });

  await nextTask();
  fs.rmSync(manifest);
  fs.writeFileSync(path.join(root, 'tsconfig.json'), '{}');
  assert.equal(classifyExecutionContext(plain).runtime, 'unknown');
});

test('an unchanged package.json is read once and stat-ed once per root per scan', async (context) => {
  const root = tempProject(context, { dependencies: { vue: '^3.0.0' } });
  const manifest = path.join(root, 'package.json');
  const reads = context.mock.method(fs, 'readFileSync');
  const stats = context.mock.method(fs, 'statSync');
  const manifestCalls = (calls: ReadonlyArray<{ arguments: readonly unknown[] }>) =>
    calls.filter((call) => call.arguments[0] === manifest).length;
  const files = Array.from({ length: 25 }, (_, index) =>
    sourceOf(path.join(root, 'src', `file${index}.ts`), `export const n = ${index};`),
  );

  for (const file of files) assert.equal(classifyExecutionContext(file).runtime, 'browser');
  for (const file of files) assert.equal(classifyExecutionContext(file).runtime, 'browser');
  assert.equal(manifestCalls(reads.mock.calls), 1);
  assert.equal(manifestCalls(stats.mock.calls), 1);

  await nextTask();
  for (const file of files) assert.equal(classifyExecutionContext(file).runtime, 'browser');
  assert.equal(manifestCalls(reads.mock.calls), 1);
  assert.equal(manifestCalls(stats.mock.calls), 2);
});

test('a removed nested package manifest falls back to the parent package in the next scan', async (context) => {
  const root = tempProject(context, { dependencies: { react: '^19.0.0' } });
  const nested = path.join(root, 'packages', 'utilities');
  fs.mkdirSync(nested, { recursive: true });
  const manifest = path.join(nested, 'package.json');
  fs.writeFileSync(manifest, JSON.stringify({ bin: './cli.js' }));
  const fileName = path.join(nested, 'src', 'entry.ts');
  const source = sourceOf(fileName, 'export const entry = 1;');
  assert.equal(classifyExecutionContext(source).runtime, 'cli-tooling');

  await nextTask();
  fs.renameSync(manifest, path.join(nested, 'package.json.old'));
  assert.equal(classifyExecutionContext(source).runtime, 'browser');
  assert.equal(classifyExecutionContext(sourceOf(fileName, 'export const entry = 2;')).runtime, 'browser');
});
