import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { errorCode } from '../../lib/shared/system/error-code.js';
import { nativeRealpaths } from '../../lib/shared/system/parallel-realpath.js';
import { tempDirectory } from './temp-project.js';

test('helper threads resolve directories as fs.realpathSync.native does', (context) => {
  if (os.availableParallelism() < 3) return context.skip('needs two helper threads');
  const root = tempDirectory(context, 'loadwise-parallel-realpath-');
  const directories: string[] = [];
  for (let index = 0; index < 600; index += 1) {
    const directory = path.join(root, 'Folder' + index);
    fs.mkdirSync(directory);
    // A spelling in another case still resolves to the name on disk where the file system ignores case.
    directories.push(index % 2 ? directory : path.join(root, 'folder' + index));
  }
  fs.writeFileSync(path.join(root, 'file'), '');
  directories.push(path.join(root, 'missing'), path.join(root, 'file', 'child'));

  const resolved = nativeRealpaths(directories);
  assert.equal(resolved.size, directories.length);
  for (const directory of directories) {
    let expected: { path: string } | { code: string | undefined };
    try {
      expected = { path: fs.realpathSync.native(directory) };
    } catch (error) {
      expected = { code: errorCode(error) };
    }
    assert.deepEqual(resolved.get(directory), expected, directory);
  }
});

test('a small batch is left to the caller', () => {
  assert.equal(nativeRealpaths([process.cwd()]).size, 0);
});
