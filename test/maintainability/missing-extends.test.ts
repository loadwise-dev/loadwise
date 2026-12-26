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

test('a scan reports each missing base once however many files share it', (context) => {
  const root = project(context, '{"extends":"@internal/cfg-typescript/esm.json"}');
  for (let index = 0; index < 17; index++)
    fs.writeFileSync(path.join(root, 'src', `value${index}.ts`), `export const value${index} = ${index};`);
  fs.writeFileSync(path.join(root, 'src', 'api.d.ts'), "export { save } from './save';");
  fs.mkdirSync(path.join(root, 'server'));
  fs.writeFileSync(path.join(root, 'server', 'tsconfig.json'), '{"extends":"@internal/cfg-typescript/node.json"}');
  fs.writeFileSync(path.join(root, 'server', 'index.ts'), 'export const port = 3000;');
  const result = scan(root);
  assert.notEqual(result.status, 2, result.stderr);
  assert.equal(result.stderr.match(/@internal\/cfg-typescript\/esm\.json/g)?.length, 1, result.stderr);
  assert.equal(result.stderr.match(/@internal\/cfg-typescript\/node\.json/g)?.length, 1, result.stderr);
});

test('a tsconfig extending a missing relative base is named and the rest is still scanned', (context) => {
  const root = project(context, '{"extends":"./configs/missing.json"}');
  const result = scan(root);
  assert.equal(result.status, 2);
  assert.match(result.stderr, /Note: Invalid compiler configuration .*missing\.json/);
  assert.match(result.stdout, /long-parameter-list/);
});

for (const [generator, command] of [
  ['.nuxt', 'nuxi prepare'],
  ['.svelte-kit', 'svelte-kit sync'],
  ['.wxt', 'wxt prepare'],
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
