import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import test from 'node:test';
import { verifyNpmRelease } from './verify-npm-release.mjs';

test('release resumption requires the published version and exact verified package bytes', () => {
  const version = '0.7.0';
  const commit = 'a'.repeat(40);
  const bytes = Buffer.from('offline tarball fixture');
  const metadata = {
    name: 'loadwise',
    version,
    dist: { integrity: 'sha512-' + createHash('sha512').update(bytes).digest('base64') },
  };
  assert.doesNotThrow(() => verifyNpmRelease(version, commit, metadata, bytes));
  assert.doesNotThrow(() => verifyNpmRelease(version, commit, { ...metadata, gitHead: commit }, bytes));
  assert.throws(() => verifyNpmRelease(version, commit, undefined, bytes), /approved npm version/);
  assert.throws(
    () => verifyNpmRelease(version, commit, { ...metadata, gitHead: 'b'.repeat(40) }, bytes),
    /different commit/,
  );
  assert.throws(
    () => verifyNpmRelease(version, commit, metadata, Buffer.from('different bytes')),
    /different integrity hash/,
  );
});

test('an engine package is verified under its own name, never as loadwise', () => {
  const version = '0.13.0';
  const commit = 'a'.repeat(40);
  const bytes = Buffer.from('offline engine tarball fixture');
  const name = '@loadwise/engine-linux-x64';
  const metadata = {
    name,
    version,
    dist: { integrity: 'sha512-' + createHash('sha512').update(bytes).digest('base64') },
  };
  assert.doesNotThrow(() => verifyNpmRelease(version, commit, metadata, bytes, name));
  assert.throws(() => verifyNpmRelease(version, commit, metadata, bytes), /not loadwise@0\.13\.0/);
  assert.throws(
    () => verifyNpmRelease(version, commit, metadata, bytes, '@loadwise/engine-linux-arm64'),
    /not @loadwise\/engine-linux-arm64@0\.13\.0/,
  );
  assert.throws(
    () => verifyNpmRelease(version, commit, metadata, Buffer.from('another build'), name),
    /different integrity hash/,
  );
});
