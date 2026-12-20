import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';

const cli = path.join(import.meta.dirname, '..', '..', 'bin', 'loadwise.js');
// Eight positional parameters exceed the default long-parameter-list limit.
const longParametersSource =
  'export function save(a: number, b: number, c: number, d: number, e: number, f: number, g: number, h: number) {\n  return a + b + c + d + e + f + g + h;\n}\n';

function project(context: TestContext, tsconfig: string) {
  const root = tempDirectory(context, 'maintainability-extends-');
  fs.writeFileSync(path.join(root, 'tsconfig.json'), tsconfig);
  fs.mkdirSync(path.join(root, 'src'));
  fs.writeFileSync(path.join(root, 'src', 'save.ts'), longParametersSource);
  return root;
}

function scan(root: string) {
  return spawnSync(process.execPath, [cli, 'maint', root, '--json'], { encoding: 'utf8', windowsHide: true });
}

test('a tsconfig extending an uninstalled package scans with a note and still reports findings', (context) => {
  const root = project(context, '{"extends":"@internal/cfg-typescript/esm.json"}');
  const result = scan(root);
  assert.notEqual(result.status, 2, result.stderr);
  assert.match(result.stderr, /Note: .*@internal\/cfg-typescript\/esm\.json.*Checked with this config's own settings/);
  assert.equal(result.stderr.match(/Note: /g)?.length, 1);
  assert.match(result.stdout, /long-parameter-list/);
});

test('each scan reports each missing base once across workers and declarations', (context) => {
  const root = project(context, '{"extends":"@internal/cfg-typescript/esm.json"}');
  // Both 16-file batches encounter the same base, as does the declaration resolver.
  for (let index = 0; index < 17; index++)
    fs.writeFileSync(path.join(root, 'src', `value${index}.ts`), `export const value${index} = ${index};`);
  fs.writeFileSync(path.join(root, 'src', 'api.d.ts'), "export { save } from './save';");
  fs.mkdirSync(path.join(root, 'server'));
  fs.writeFileSync(path.join(root, 'server', 'tsconfig.json'), '{"extends":"@internal/cfg-typescript/node.json"}');
  fs.writeFileSync(path.join(root, 'server', 'index.ts'), 'export const port = 3000;');

  // Capture worker stderr as well as the main thread's notes, even on small CI hosts.
  const helper = path.join(tempDirectory(context, 'maintainability-extends-helper-'), 'scan.mjs');
  fs.writeFileSync(
    helper,
    `
      import os from 'node:os';
      os.availableParallelism = () => 3;
      const { scan } = await import(process.argv[2] + 'scan.js');
      const { loadPolicy } = await import(process.argv[2] + 'project.js');
      let workers = 0;
      process.on('worker', () => workers++);
      await scan(process.cwd(), loadPolicy(), { parallelFrom: 1 });
      console.error('sequential scan');
      await scan(process.cwd(), loadPolicy(), { parallelFrom: Infinity });
      console.log(workers);
    `,
  );
  const library = new URL('../../lib/maintainability/', import.meta.url).href;
  const result = spawnSync(process.execPath, [helper, library], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_ENGINE: 'js', LOADWISE_MAINT_WORKERS: '2' },
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout.trim(), '2');
  for (const notes of result.stderr.split('sequential scan')) {
    assert.equal(notes.match(/@internal\/cfg-typescript\/esm\.json/g)?.length, 1, notes);
    assert.equal(notes.match(/@internal\/cfg-typescript\/node\.json/g)?.length, 1, notes);
  }
});

test('a tsconfig extending a missing relative base still fails', (context) => {
  const root = project(context, '{"extends":"./configs/missing.json"}');
  const result = scan(root);
  assert.equal(result.status, 2);
  assert.match(result.stderr, /Invalid compiler configuration|missing\.json/);
});

for (const [generator, command] of [
  ['.nuxt', 'nuxi prepare'],
  ['.svelte-kit', 'svelte-kit sync'],
] as const) {
  test(`a tsconfig extending an ungenerated ${generator} base scans with a note naming ${command}`, (context) => {
    const root = project(context, `{"extends":"./${generator}/tsconfig.json","include":["src"]}`);
    const result = scan(root);
    assert.notEqual(result.status, 2, result.stderr);
    assert.match(result.stderr, new RegExp(`Note: .*${generator.replace('.', '\\.')}.tsconfig\\.json.*${command}`));
    assert.match(result.stdout, /long-parameter-list/);
  });

  for (const checker of ['perf', 'rel', 'sec']) {
    test(`${checker} completes on an ungenerated ${generator} base`, (context) => {
      const root = project(context, `{"extends":"./${generator}/tsconfig.json","include":["src"]}`);
      const result = spawnSync(process.execPath, [cli, checker, '-p', root, '--json'], {
        encoding: 'utf8',
        windowsHide: true,
      });
      assert.notEqual(result.status, 2, result.stderr);
      assert.match(result.stderr, new RegExp(`Note: .*${command}`));
      // A report on stdout shows the checker went on to scan rather than stopping after the note.
      assert.equal(typeof JSON.parse(result.stdout), 'object', result.stdout);
    });
  }
}
