import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { classifyChange, probeWorkspaceFiles } from '../../lib/editor/workspace-files.js';

test('a source folder named like build output is still an input', async (context) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-build-name-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  for (const name of ['build', 'coverage', 'dist', 'target', 'vendor']) {
    const file = path.join(root, 'src', name, 'view.tsx');
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, '');
    assert.equal(classifyChange(root, file), 'source', name);
    assert.equal(classifyChange(root, path.join(root, name, 'view.tsx')), 'ignored', name);
  }
  const probe = await probeWorkspaceFiles(root, false, new AbortController().signal);
  assert.equal(probe.hasSource, true);
});
