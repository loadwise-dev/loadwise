import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { ReversalLockBusy, withReversalLock } from '../../../lib/shared/fix/reversal-lock.js';
import { tempDirectory } from '../temp-project.js';

test('concurrent reversal contenders sharing a directory snapshot elect one writer', (context) => {
  const directory = tempDirectory(context);
  const read = fs.readdirSync;
  let competing = false;
  let snapshot: string[] | undefined;
  const listing = context.mock.method(fs, 'readdirSync', (folder: string, ...options: unknown[]) => {
    if (folder !== directory || options.length) return Reflect.apply(read, fs, [folder, ...options]);
    if (!competing) {
      competing = true;
      assert.throws(
        () => withReversalLock(directory, 'run', () => assert.fail('competing writer entered')),
        ReversalLockBusy,
      );
    }
    // Two independent readers can both see the same pre-release listing.
    snapshot ??= read(directory);
    return snapshot;
  });
  try {
    assert.equal(
      withReversalLock(directory, 'run', () => 'first'),
      'first',
    );
  } finally {
    listing.mock.restore();
  }
  assert.ok(competing);
  assert.deepEqual(read(directory), []);
});

test('a reversal reclaims a dead owner without overriding a live or ambiguous claim', (context) => {
  const directory = tempDirectory(context);
  const claim = path.join(directory, 'run.reversal-active.lock');
  const dead = spawnSync(process.execPath, ['-e', ''], { windowsHide: true });
  assert.equal(dead.status, 0);
  fs.writeFileSync(claim, `${dead.pid}-${randomUUID()}.lock`);
  const run = () => withReversalLock(directory, 'run', () => 'written');
  assert.equal(run(), 'written');
  assert.deepEqual(fs.readdirSync(directory), []);
  for (const owner of ['', 'invalid', `${process.pid}-${randomUUID()}.lock`]) {
    fs.writeFileSync(claim, owner);
    assert.throws(run, ReversalLockBusy);
    assert.equal(fs.readFileSync(claim, 'utf8'), owner);
  }
});

test('invalid zero PID claims are left untouched without probing a process group', (context) => {
  const directory = tempDirectory(context);
  const claim = path.join(directory, 'run.reversal-active.lock');
  const probe = context.mock.method(process, 'kill', () => true);
  for (const prefix of ['0', '00']) {
    const owner = `${prefix}-${randomUUID()}.lock`;
    fs.writeFileSync(claim, owner);
    assert.throws(() => withReversalLock(directory, 'run', () => assert.fail()), ReversalLockBusy);
    assert.equal(fs.readFileSync(claim, 'utf8'), owner);
  }
  assert.equal(probe.mock.callCount(), 0);
});

test('a reversal recovers interrupted collectors only when their owners are dead', (context) => {
  const directory = tempDirectory(context);
  const dead = spawnSync(process.execPath, ['-e', ''], { windowsHide: true });
  assert.equal(dead.status, 0);
  const original = `${dead.pid}-${randomUUID()}.lock`;
  const collector = `${dead.pid}-${randomUUID()}.lock`;
  const claim = path.join(directory, 'run.reversal-active.lock');
  const recovery = path.join(directory, '.loadwise-recover-' + original);
  const nested = path.join(directory, '.loadwise-recover-' + collector);
  const run = () => withReversalLock(directory, 'run', () => 'written');
  fs.writeFileSync(claim, original);
  fs.writeFileSync(recovery, collector);
  for (const owner of ['', 'invalid', original, `${process.pid}-${randomUUID()}.lock`]) {
    fs.writeFileSync(nested, owner);
    assert.throws(run, ReversalLockBusy);
    assert.equal(fs.readFileSync(nested, 'utf8'), owner);
    assert.equal(fs.readFileSync(recovery, 'utf8'), collector);
    assert.equal(fs.readFileSync(claim, 'utf8'), original);
  }
  fs.writeFileSync(nested, `${dead.pid}-${randomUUID()}.lock`);
  assert.equal(run(), 'written');
  assert.deepEqual(fs.readdirSync(directory), []);
});

test('a delayed collector cannot remove the claim of a new writer', (context) => {
  const directory = tempDirectory(context);
  const dead = spawnSync(process.execPath, ['-e', ''], { windowsHide: true });
  assert.equal(dead.status, 0);
  const original = `${dead.pid}-${randomUUID()}.lock`;
  const replacement = `${process.pid}-${randomUUID()}.lock`;
  const claim = path.join(directory, 'run.reversal-active.lock');
  const recovery = path.join(directory, '.loadwise-recover-' + original);
  const open = fs.openSync;
  fs.writeFileSync(claim, original);
  let replaced = false;
  context.mock.method(fs, 'openSync', (...args: Parameters<typeof open>) => {
    if (args[0] === claim && !replaced && fs.existsSync(recovery)) {
      replaced = true;
      assert.ok(fs.readFileSync(recovery, 'utf8').startsWith(process.pid + '-'));
      fs.writeFileSync(claim, replacement);
    }
    return open(...args);
  });
  assert.throws(() => withReversalLock(directory, 'run', () => assert.fail('writer entered')), ReversalLockBusy);
  assert.ok(replaced);
  assert.equal(fs.readFileSync(claim, 'utf8'), replacement);
  assert.ok(!fs.existsSync(recovery));
});
