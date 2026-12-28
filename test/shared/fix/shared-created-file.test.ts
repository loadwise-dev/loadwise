import assert from 'node:assert/strict';
import test from 'node:test';
import { applyFix } from '../../../lib/editor/apply-fix.js';

// Several sites of one rule can create the same helper file, so a later fix must accept what an earlier one wrote.
test('fixes that create the same helper both apply, and a different file is never overwritten', () => {
  const helper = 'export const helper = 1;\n';
  const files = new Map([
    ['orders.ts', 'run();\n'],
    ['carts.ts', 'run();\n'],
  ]);
  const access = {
    readFile: (file: string) => files.get(file),
    writeFile: (file: string, text: string) => void files.set(file, text),
  };
  const fixOf = (file: string) => ({
    changes: [
      { file, line: 1, before: 'run();', after: 'helper();' },
      { file: 'helper.ts', line: 1, before: '', after: helper, create: true },
    ],
  });
  assert.equal(applyFix(fixOf('orders.ts'), access).error, undefined);
  assert.equal(applyFix(fixOf('carts.ts'), access).error, undefined);
  assert.equal(files.get('helper.ts'), helper);
  assert.equal(files.get('carts.ts'), 'helper();\n');

  files.set('helper.ts', 'export const other = 2;\n');
  files.set('orders.ts', 'run();\n');
  assert.ok(applyFix(fixOf('orders.ts'), access).error);
  assert.equal(files.get('helper.ts'), 'export const other = 2;\n');
  assert.equal(files.get('orders.ts'), 'run();\n');
});
