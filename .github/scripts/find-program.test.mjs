import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { findProgram, requireProgram } from './find-program.mjs';

const fileName = process.platform === 'win32' ? 'planted.exe' : 'planted';

test('only absolute PATH entries are searched, never the working directory', (context) => {
  const temporary = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-find-program-')));
  const previous = { directory: process.cwd(), searchPath: process.env.PATH };
  context.after(() => {
    process.chdir(previous.directory);
    process.env.PATH = previous.searchPath;
    fs.rmSync(temporary, { recursive: true, force: true });
  });
  const installed = path.join(temporary, 'installed');
  for (const folder of [temporary, path.join(temporary, 'relative'), installed]) {
    fs.mkdirSync(folder, { recursive: true });
    fs.writeFileSync(path.join(folder, fileName), '', { mode: 0o755 });
  }
  process.chdir(temporary);

  process.env.PATH = ['', '.', 'relative'].join(path.delimiter);
  assert.equal(findProgram('planted'), undefined);
  assert.throws(() => requireProgram('planted'), /planted was not found/);

  process.env.PATH = ['', '.', 'relative', installed].join(path.delimiter);
  assert.equal(requireProgram('planted'), path.join(installed, fileName));
});
