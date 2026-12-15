import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { writeFileAtomic } from '../../../lib/shared/system/atomic-write.js';
import { withFileClaim } from '../../../lib/shared/system/file-claim.js';
import { tempDirectory } from '../temp-project.js';

test('claiming a file in a missing directory preserves ENOENT', (context) => {
  const directory = path.join(tempDirectory(context, 'loadwise-missing-claim-'), 'missing');
  assert.throws(() => withFileClaim(directory, 'owner.lock', () => assert.fail()), { code: 'ENOENT' });
});

test('atomic writes refuse hard-linked destinations, including permission changes', (context) => {
  const root = tempDirectory(context, 'loadwise-atomic-hardlink-');
  const original = path.join(root, 'original');
  const link = path.join(root, 'link');
  fs.writeFileSync(original, 'untouched');
  const mode = fs.statSync(original).mode;
  try {
    fs.linkSync(original, link);
  } catch {
    return context.skip('hard links unavailable');
  }
  assert.throws(() => writeFileAtomic(link, 'replacement', 0o755), /hard-linked/);
  assert.equal(fs.readFileSync(original, 'utf8'), 'untouched');
  assert.equal(fs.statSync(original).mode, mode);
});

test('a failed flush leaves the original file and removes the temporary', (context) => {
  const root = tempDirectory(context, 'loadwise-atomic-sync-');
  const file = path.join(root, 'config');
  fs.writeFileSync(file, 'old');
  context.mock.method(fs, 'fsyncSync', () => {
    throw new Error('flush failed');
  });
  assert.throws(() => writeFileAtomic(file, 'new', 0o600), /flush failed/);
  assert.equal(fs.readFileSync(file, 'utf8'), 'old');
  assert.deepEqual(fs.readdirSync(root), ['config']);
});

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
