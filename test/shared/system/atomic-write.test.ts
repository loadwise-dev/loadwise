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

test('a failed claim write leaves no incomplete owner to block the next writer', (context) => {
  const root = tempDirectory(context, 'loadwise-claim-write-');
  const write = context.mock.method(fs, 'writeFileSync', () => {
    throw new Error('claim failed');
  });
  assert.throws(() => withFileClaim(root, 'owner.lock', () => assert.fail()), /claim failed/);
  write.mock.restore();
  assert.equal(
    withFileClaim(root, 'owner.lock', () => 'acquired'),
    'acquired',
  );
  assert.deepEqual(fs.readdirSync(root), []);
});

test('release keeps a replacement claim that appeared while reading the owner', (context) => {
  const root = tempDirectory(context, 'loadwise-claim-replaced-');
  const claim = path.join(root, 'owner.lock');
  const read = fs.readSync;
  const intercept = context.mock.method(
    fs,
    'readSync',
    (descriptor: number, buffer: Buffer, offset: number, length: number, position: number) => {
      const count = read(descriptor, buffer, offset, length, position);
      fs.renameSync(claim, path.join(root, 'moved'));
      fs.writeFileSync(claim, 'other owner');
      return count;
    },
  );
  withFileClaim(root, 'owner.lock', () => undefined);
  intercept.mock.restore();
  assert.equal(fs.readFileSync(claim, 'utf8'), 'other owner');
});

test('a renamed temporary is neither published nor cleaned up through a replacement name', (context) => {
  const root = tempDirectory(context, 'loadwise-swapped-temp-');
  const file = path.join(root, 'config');
  fs.writeFileSync(file, 'original');
  let replacement = '';
  context.mock.method(fs, 'fsyncSync', () => {
    const temporary = fs.readdirSync(root).find((name) => name.endsWith('.tmp'));
    assert.ok(temporary);
    replacement = path.join(root, temporary);
    fs.renameSync(replacement, path.join(root, 'moved'));
    fs.writeFileSync(replacement, 'other writer');
  });
  assert.throws(() => writeFileAtomic(file, 'new'), /File changed during creation/);
  assert.equal(fs.readFileSync(file, 'utf8'), 'original');
  assert.equal(fs.readFileSync(replacement, 'utf8'), 'other writer');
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

test('new atomic writes never request group or other write access and respect the umask', (context) => {
  const root = tempDirectory(context, 'loadwise-atomic-mode-');
  const file = path.join(root, 'config');
  const open = context.mock.method(fs, 'openSync');
  writeFileAtomic(file, 'new');
  const creation = open.mock.calls.find(({ arguments: args }) => args[1] === 'wx');
  assert.equal(creation?.arguments[2], 0o644);
  if (process.platform !== 'win32') assert.equal(fs.statSync(file).mode & 0o777, 0o644 & ~process.umask());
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
