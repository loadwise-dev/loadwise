import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { writeFileAtomic } from '../../../lib/shared/system/atomic-write.js';
import { tempDirectory } from '../temp-project.js';

test('writeFileAtomic writes through a link whose target does not exist yet and keeps the link', (context) => {
  const root = tempDirectory(context, 'loadwise-atomic-dangling-');
  const shared = path.join(root, 'shared');
  fs.mkdirSync(shared);
  const target = path.join(shared, 'loadwise-baseline.json');
  const link = path.join(root, 'loadwise-baseline.json');
  try {
    fs.symlinkSync(target, link, 'file');
  } catch {
    context.skip('creating a symbolic link needs a privilege this machine lacks');
    return;
  }
  writeFileAtomic(link, 'first');
  assert.ok(fs.lstatSync(link).isSymbolicLink());
  assert.equal(fs.readFileSync(target, 'utf8'), 'first');
  writeFileAtomic(link, 'second');
  assert.equal(fs.readFileSync(target, 'utf8'), 'second');
});
