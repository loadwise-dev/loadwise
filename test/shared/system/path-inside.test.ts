import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { isPathInside, isPathInsideOrEqual, relativeInside } from '../../../lib/shared/system/path-inside.js';

test('relative paths retain double-dot name prefixes and exclude unrelated drives', () => {
  assert.equal(relativeInside('/repo', '/repo/..api/scan.py', path.posix), '..api/scan.py');
  assert.equal(relativeInside('C:/repo', 'C:/repo/..scan.py', path.win32), '..scan.py');
  assert.equal(relativeInside('C:/repo', 'D:/repo/scan.py', path.win32), undefined);
  assert.equal(relativeInside('/repo', '/other/scan.py', path.posix), undefined);
});

test('a path is inside or equal to itself but not strictly inside itself', () => {
  assert.equal(isPathInside('/repo', '/repo', path.posix), false);
  assert.equal(isPathInsideOrEqual('/repo', '/repo', path.posix), true);
  assert.equal(isPathInside('C:\\repo', 'C:\\repo', path.win32), false);
  assert.equal(isPathInsideOrEqual('C:\\repo', 'C:\\repo', path.win32), true);
});

test('POSIX children are inside; parents, siblings and prefix look-alikes are not', () => {
  for (const contains of [isPathInside, isPathInsideOrEqual]) {
    assert.equal(contains('/a/b', '/a/b/c.ts', path.posix), true);
    assert.equal(contains('/a/b', '/a/b/deep/c.ts', path.posix), true);
    assert.equal(contains('/a/b', '/a/b/..hidden', path.posix), true);
    assert.equal(contains('/a/b', '/a/bc', path.posix), false);
    assert.equal(contains('/a/b', '/a/bc/file.ts', path.posix), false);
    assert.equal(contains('/a/b', '/a', path.posix), false);
    assert.equal(contains('/a/b', '/a/b/../c', path.posix), false);
    assert.equal(contains('/a/b', '/other', path.posix), false);
  }
});

test('POSIX trailing separators and case are respected', () => {
  assert.equal(isPathInside('/a/b/', '/a/b/c', path.posix), true);
  assert.equal(isPathInside('/a/b', '/a/b/', path.posix), false);
  assert.equal(isPathInsideOrEqual('/a/b/', '/a/b', path.posix), true);
  assert.equal(isPathInside('/a/B', '/a/b/c', path.posix), false);
});

test('Windows drive letters and folder names compare case-insensitively', () => {
  assert.equal(isPathInside('C:\\repo', 'c:\\repo\\src\\a.ts', path.win32), true);
  assert.equal(isPathInside('c:\\Repo', 'C:\\repo\\src', path.win32), true);
  assert.equal(isPathInsideOrEqual('C:\\Repo', 'c:\\repo', path.win32), true);
  assert.equal(isPathInside('C:\\Repo', 'c:\\repo', path.win32), false);
});

test('Windows prefix look-alikes, parents and other drives are outside', () => {
  for (const contains of [isPathInside, isPathInsideOrEqual]) {
    assert.equal(contains('C:\\a\\b', 'C:\\a\\bc', path.win32), false);
    assert.equal(contains('C:\\a\\b', 'C:\\a\\bc\\file.ts', path.win32), false);
    assert.equal(contains('C:\\a\\b', 'C:\\a', path.win32), false);
    assert.equal(contains('C:\\a\\b', 'C:\\a\\b\\..\\c', path.win32), false);
    assert.equal(contains('C:\\a\\b', 'D:\\a\\b\\c.ts', path.win32), false);
    assert.equal(contains('C:\\a\\b', 'D:\\a\\b', path.win32), false);
  }
});

test('Windows trailing and mixed separators are normalized', () => {
  assert.equal(isPathInside('C:\\a\\b\\', 'C:\\a\\b\\c', path.win32), true);
  assert.equal(isPathInside('C:/a/b', 'C:\\a\\b\\c', path.win32), true);
  assert.equal(isPathInside('C:\\a\\b', 'C:\\a\\b\\', path.win32), false);
  assert.equal(isPathInsideOrEqual('C:\\a\\b\\', 'C:\\a\\b', path.win32), true);
});

test('the host path module is the default', () => {
  const root = path.resolve('project');
  assert.equal(isPathInside(root, path.join(root, 'file.ts')), true);
  assert.equal(isPathInside(root, root), false);
  assert.equal(isPathInsideOrEqual(root, root), true);
  assert.equal(isPathInside(root, root + 'Sibling'), false);
});
