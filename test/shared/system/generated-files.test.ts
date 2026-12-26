import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { listFiles } from '../../../lib/shared/system/project-files.js';

test("the inventory leaves out minified bundles, source maps and Yarn Plug'n'Play's loaders", (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-generated-files-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const written = [
    '.pnp.cjs',
    '.pnp.js',
    '.pnp.loader.mjs',
    'app.min.js',
    'app.js.map',
    'web/.pnp.cjs',
    'web/app.pnp.cjs',
    'source.ts',
  ];
  fs.mkdirSync(path.join(root, 'web'));
  for (const file of written) fs.writeFileSync(path.join(root, file), 'export {};\n');
  assert.deepEqual(listFiles(root), ['source.ts', 'web/app.pnp.cjs']);
});
