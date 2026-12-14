import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { writeFixUpdates } from '../../../lib/shared/fix/project-file-access.js';
import type { TestContext } from 'node:test';

const newText = 'export const created = 1;\n';

function folder(context: TestContext): string {
  const base = process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, 'Temp', 'AI-Work') : os.tmpdir();
  fs.mkdirSync(base, { recursive: true });
  const directory = fs.mkdtempSync(path.join(base, 'loadwise-fix-updates-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
  // writeFixUpdates takes resolved paths.
  return fs.realpathSync(directory);
}

function systemError(code: string): Error {
  return Object.assign(new Error(code + ': test failure'), { code });
}

function failLinks(context: TestContext, code: string): void {
  context.mock.method(fs, 'linkSync', () => {
    throw systemError(code);
  });
}

test('a new file is published with its folders and keeps a single name', (context) => {
  const root = folder(context);
  const file = path.join(root, 'nested', 'created.ts');
  writeFixUpdates([{ file, before: undefined, after: newText }]);
  assert.equal(fs.readFileSync(file, 'utf8'), newText);
  assert.equal(fs.statSync(file).nlink, 1);
  assert.deepEqual(fs.readdirSync(path.dirname(file)), ['created.ts']);
});

test('a later write failure restores a removed file from its staged postimage', (context) => {
  const root = folder(context);
  const generated = path.join(root, 'generated.txt');
  const edited = path.join(root, 'edited.txt');
  fs.writeFileSync(generated, newText);
  fs.writeFileSync(edited, 'postimage');
  context.mock.method(fs, 'renameSync', () => {
    throw systemError('EIO');
  });
  assert.throws(
    () =>
      writeFixUpdates([
        { file: generated, before: newText, after: undefined },
        { file: edited, before: 'postimage', after: 'original' },
      ]),
    /EIO/,
  );
  assert.equal(fs.readFileSync(generated, 'utf8'), newText);
  assert.equal(fs.statSync(generated).nlink, 1);
  assert.equal(fs.readFileSync(edited, 'utf8'), 'postimage');
  assert.deepEqual(fs.readdirSync(root).sort(), ['edited.txt', 'generated.txt']);
});

test('removal preserves edits made after its rollback copy is staged', (context) => {
  const root = folder(context);
  const generated = path.join(root, 'generated.txt');
  fs.writeFileSync(generated, newText);
  const chmod = fs.fchmodSync;
  context.mock.method(fs, 'fchmodSync', (descriptor: number, mode: number) => {
    chmod(descriptor, mode);
    fs.writeFileSync(generated, 'concurrent edit');
  });
  assert.throws(() => writeFixUpdates([{ file: generated, before: newText, after: undefined }]), /File changed/);
  assert.equal(fs.readFileSync(generated, 'utf8'), 'concurrent edit');
  assert.deepEqual(fs.readdirSync(root), ['generated.txt']);
});

test(
  'rollback copies of removed files have private permissions before writing',
  { skip: process.platform === 'win32' },
  (context) => {
    const root = folder(context);
    const generated = path.join(root, 'generated.txt');
    fs.writeFileSync(generated, newText, { mode: 0o600 });
    const writeFile = fs.writeFileSync;
    let checkedBackup = false;
    context.mock.method(fs, 'writeFileSync', (...args: Parameters<typeof fs.writeFileSync>) => {
      const [target, text] = args;
      if (text === newText) {
        assert.ok(typeof target === 'number');
        assert.equal(fs.fstatSync(target).mode & 0o077, 0);
        checkedBackup = true;
      }
      writeFile(...args);
    });
    writeFixUpdates([{ file: generated, before: newText, after: undefined }]);
    assert.ok(checkedBackup);
    assert.deepEqual(fs.readdirSync(root), []);
  },
);

test('failing to publish an opted-in receipt rolls back the complete edit', (context) => {
  const root = folder(context);
  const file = path.join(root, 'edited.txt');
  fs.writeFileSync(file, 'original');
  assert.throws(
    () =>
      writeFixUpdates([{ file, before: 'original', after: 'fixed' }], () => {
        throw new Error('receipt could not be saved');
      }),
    /receipt could not be saved/,
  );
  assert.equal(fs.readFileSync(file, 'utf8'), 'original');
  assert.deepEqual(fs.readdirSync(root), ['edited.txt']);
});

for (const code of ['EACCES', 'EISDIR', 'ENOSYS', 'ENOTSUP', 'EOPNOTSUPP', 'EPERM']) {
  test(`a new file is copied into place when linking reports ${code}`, (context) => {
    const root = folder(context);
    const file = path.join(root, 'created.ts');
    failLinks(context, code);
    writeFixUpdates([{ file, before: undefined, after: newText }]);
    assert.equal(fs.readFileSync(file, 'utf8'), newText);
    assert.deepEqual(fs.readdirSync(root), ['created.ts']);
  });
}

test('another linking error is reported without trying a copy', (context) => {
  const root = folder(context);
  const file = path.join(root, 'created.ts');
  failLinks(context, 'ENOSPC');
  const copy = context.mock.method(fs, 'copyFileSync');
  assert.throws(() => writeFixUpdates([{ file, before: undefined, after: newText }]), /ENOSPC/);
  assert.equal(copy.mock.callCount(), 0);
  assert.deepEqual(fs.readdirSync(root), []);
});

for (const method of ['linkSync', 'copyFileSync'] as const) {
  test(`a file that appears just before ${method} publishes stays intact`, (context) => {
    const root = folder(context);
    const file = path.join(root, 'created.ts');
    if (method === 'copyFileSync') failLinks(context, 'ENOTSUP');
    const publish: (source: string, target: string, mode?: number) => void = fs[method];
    context.mock.method(fs, method, (source: string, target: string, mode?: number) => {
      fs.writeFileSync(target, 'kept text');
      publish(source, target, mode);
    });
    assert.throws(() => writeFixUpdates([{ file, before: undefined, after: newText }]), /EEXIST/);
    assert.equal(fs.readFileSync(file, 'utf8'), 'kept text');
    assert.deepEqual(fs.readdirSync(root), ['created.ts']);
  });
}

for (const linking of ['available', 'unavailable']) {
  test(`a later failure removes the new file when linking is ${linking}`, (context) => {
    const root = folder(context);
    const existing = path.join(root, 'existing.ts');
    fs.writeFileSync(existing, 'before');
    if (linking === 'unavailable') failLinks(context, 'ENOTSUP');
    context.mock.method(fs, 'renameSync', () => {
      throw systemError('EIO');
    });
    assert.throws(
      () =>
        writeFixUpdates([
          { file: path.join(root, 'created.ts'), before: undefined, after: newText },
          { file: existing, before: 'before', after: 'after' },
        ]),
      /EIO/,
    );
    assert.equal(fs.readFileSync(existing, 'utf8'), 'before');
    assert.deepEqual(fs.readdirSync(root), ['existing.ts']);
  });
}

// The first attempt and its four retries.
const boundedAttempts = 5;

function supportsHardLinks(directory: string): boolean {
  const probe = path.join(directory, 'probe');
  const alias = probe + '-link';
  fs.writeFileSync(probe, '');
  try {
    fs.linkSync(probe, alias);
    return true;
  } catch {
    return false;
  } finally {
    fs.rmSync(probe);
    fs.rmSync(alias, { force: true });
  }
}

// Fails the first `failures` removals of a matching name and counts every attempt on one.
function failUnlinks(
  context: TestContext,
  code: string,
  failures: number,
  matches: (target: string) => boolean,
): { attempts: number } {
  const unlink = fs.unlinkSync;
  const counter = { attempts: 0 };
  context.mock.method(fs, 'unlinkSync', (target: string) => {
    if (matches(target) && ++counter.attempts <= failures) throw systemError(code);
    unlink(target);
  });
  return counter;
}

const isStagedName = (target: string): boolean => target.endsWith('.tmp');

for (const code of ['EBUSY', 'EPERM', 'EACCES']) {
  test(`removing the staged name of a linked file is retried after ${code}`, (context) => {
    const root = folder(context);
    if (!supportsHardLinks(root)) return context.skip('hard links are unavailable');
    const file = path.join(root, 'created.ts');
    const copy = context.mock.method(fs, 'copyFileSync');
    const staged = failUnlinks(context, code, 2, isStagedName);
    writeFixUpdates([{ file, before: undefined, after: newText }]);
    assert.equal(copy.mock.callCount(), 0);
    assert.equal(staged.attempts, 3);
    assert.equal(fs.readFileSync(file, 'utf8'), newText);
    assert.equal(fs.statSync(file).nlink, 1);
    assert.deepEqual(fs.readdirSync(root), ['created.ts']);
  });

  test(`rollback retries removing a new file after ${code}`, (context) => {
    const root = folder(context);
    const file = path.join(root, 'created.ts');
    const existing = path.join(root, 'existing.ts');
    fs.writeFileSync(existing, 'before');
    context.mock.method(fs, 'renameSync', () => {
      throw systemError('EIO');
    });
    const removal = failUnlinks(context, code, 2, (target) => target === file);
    assert.throws(
      () =>
        writeFixUpdates([
          { file, before: undefined, after: newText },
          { file: existing, before: 'before', after: 'after' },
        ]),
      { message: 'EIO: test failure' },
    );
    assert.equal(removal.attempts, 3);
    assert.deepEqual(fs.readdirSync(root), ['existing.ts']);
  });
}

test('rollback keeps an editor save made while the new file is locked', (context) => {
  const root = folder(context);
  const file = path.join(root, 'created.ts');
  const existing = path.join(root, 'existing.ts');
  fs.writeFileSync(existing, 'before');
  context.mock.method(fs, 'renameSync', () => {
    throw systemError('EIO');
  });
  const unlink = fs.unlinkSync;
  let attempts = 0;
  context.mock.method(fs, 'unlinkSync', (target: string) => {
    if (target !== file) return unlink(target);
    attempts++;
    fs.writeFileSync(file, 'editor text');
    throw systemError('EBUSY');
  });
  assert.throws(
    () =>
      writeFixUpdates([
        { file, before: undefined, after: newText },
        { file: existing, before: 'before', after: 'after' },
      ]),
    { message: 'EIO: test failure Review files that could not be restored: ' + file },
  );
  assert.equal(attempts, 1);
  assert.equal(fs.readFileSync(file, 'utf8'), 'editor text');
});

test('a staged name that cannot be removed after linking rolls the new file back', (context) => {
  const root = folder(context);
  // Only a linked file has its staged name removed by unlinkSync.
  if (!supportsHardLinks(root)) return context.skip('hard links are unavailable');
  const file = path.join(root, 'created.ts');
  const copy = context.mock.method(fs, 'copyFileSync');
  const staged = failUnlinks(context, 'EBUSY', Infinity, isStagedName);
  assert.throws(() => writeFixUpdates([{ file, before: undefined, after: newText }]), /EBUSY/);
  assert.equal(copy.mock.callCount(), 0);
  assert.equal(staged.attempts, boundedAttempts);
  assert.deepEqual(fs.readdirSync(root), []);
});

test('a linked file with both names blocked is reported as not restored', (context) => {
  const root = folder(context);
  if (!supportsHardLinks(root)) return context.skip('hard links are unavailable');
  const file = path.join(root, 'created.ts');
  const copy = context.mock.method(fs, 'copyFileSync');
  const removal = failUnlinks(context, 'EBUSY', Infinity, () => true);
  const remove = fs.rmSync;
  context.mock.method(fs, 'rmSync', (target: string, options?: fs.RmOptions) => {
    if (isStagedName(target)) throw systemError('EBUSY');
    remove(target, options);
  });
  const report = context.mock.method(console, 'error', () => {});
  assert.throws(() => writeFixUpdates([{ file, before: undefined, after: newText }]), {
    message: 'EBUSY: test failure Review files that could not be restored: ' + file,
  });
  assert.equal(copy.mock.callCount(), 0);
  assert.equal(removal.attempts, 2 * boundedAttempts);
  assert.equal(report.mock.callCount(), 1);
  assert.equal(fs.readFileSync(file, 'utf8'), newText);
  assert.equal(fs.statSync(file).nlink, 2);
  assert.equal(fs.readdirSync(root).length, 2, 'only the two blocked names should remain');
});

for (const concurrentSave of [false, true]) {
  test('a commit retries a transient lock and preserves a concurrent save: ' + concurrentSave, (context) => {
    const root = folder(context);
    const updates = ['first.txt', 'second.txt'].map((name) => ({
      file: path.join(root, name),
      before: 'original',
      after: 'fixed',
    }));
    const [first, second] = updates;
    for (const { file, before } of updates) fs.writeFileSync(file, before);
    const rename = fs.renameSync;
    let attempts = 0;
    context.mock.method(fs, 'renameSync', (from: fs.PathLike, to: fs.PathLike) => {
      if (to === second.file && ++attempts === 1) {
        if (concurrentSave) fs.writeFileSync(second.file, 'editor save');
        throw systemError('EBUSY');
      }
      rename(from, to);
    });
    if (concurrentSave) {
      assert.throws(() => writeFixUpdates(updates), /File changed while applying fixes: .*second\.txt/);
      assert.equal(fs.readFileSync(first.file, 'utf8'), first.before);
      assert.equal(fs.readFileSync(second.file, 'utf8'), 'editor save');
      assert.equal(attempts, 1);
    } else {
      writeFixUpdates(updates);
      assert.equal(fs.readFileSync(first.file, 'utf8'), first.after);
      assert.equal(fs.readFileSync(second.file, 'utf8'), second.after);
      assert.equal(attempts, 2);
    }
    assert.deepEqual(fs.readdirSync(root).sort(), ['first.txt', 'second.txt']);
  });
}

test('rollback preserves an editor save made during a transient restore lock', (context) => {
  const root = folder(context);
  const file = path.join(root, 'existing.txt');
  const creation = { file: path.join(root, 'created.txt'), before: undefined, after: 'new' };
  fs.writeFileSync(file, 'original');
  const rename = fs.renameSync;
  let attempts = 0;
  context.mock.method(fs, 'renameSync', (from: fs.PathLike, to: fs.PathLike) => {
    if (to === file && ++attempts === 2) {
      fs.writeFileSync(file, 'editor save');
      throw systemError('EBUSY');
    }
    rename(from, to);
  });
  assert.throws(
    () => writeFixUpdates([{ file, before: 'original', after: 'fixed' }, creation, creation]),
    /created\.txt.*Review files that could not be restored: .*existing\.txt/,
  );
  assert.equal(attempts, 2);
  assert.equal(fs.readFileSync(file, 'utf8'), 'editor save');
  const backups = fs.readdirSync(root).filter((name) => name !== 'existing.txt');
  assert.equal(backups.length, 1);
  assert.match(backups[0], /^\.loadwise-.*\.tmp$/);
  assert.equal(fs.readFileSync(path.join(root, backups[0]), 'utf8'), 'original');
});
