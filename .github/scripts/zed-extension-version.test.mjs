import assert from 'node:assert/strict';
import test from 'node:test';
import { manifestVersion, zedVersionError } from './zed-extension-version.mjs';

const manifest = (version) => `id = "loadwise"\nname = "Loadwise"\nversion = "${version}"\nschema_version = 1\n`;
const cargo = (version) => `[package]\nname = "zed_loadwise"\nversion = "${version}"\n`;

test('reads the extension version from the manifest', () => {
  assert.equal(manifestVersion(manifest('0.2.0')), '0.2.0');
  assert.equal(manifestVersion('id = "loadwise"\n'), undefined);
  assert.equal(manifestVersion("  version = '0.2.3' # release"), '0.2.3');
  assert.equal(manifestVersion('[language_servers.loadwise]\nversion = "0.2.4"'), undefined);
  assert.equal(manifestVersion('[package]\n[dependencies]\nversion = "0.2.4"', 'package'), undefined);
  assert.match(zedVersionError(['extension.toml'], '', manifest('0.2.4'), cargo('0.2.4')), /previous version/);
});

test('a release fails when the Zed extension changed without a version bump', () => {
  const changed = ['integrations/zed/src/lib.rs'];
  assert.match(zedVersionError(changed, manifest('0.10.0'), manifest('0.9.9'), cargo('0.9.9')), /above 0.10.0/);
  assert.equal(zedVersionError(changed, manifest('0.9.9'), manifest('0.10.0'), cargo('0.10.0')), undefined);
  const error = zedVersionError(['integrations/zed/src/lib.rs'], manifest('0.2.0'), manifest('0.2.0'), cargo('0.2.0'));
  assert.match(error, /integrations\/zed\/src\/lib\.rs/);
  assert.match(error, /0\.2\.0/);
});

test('a release passes when the Zed extension is unchanged, bumped or new', () => {
  assert.equal(zedVersionError([], manifest('0.2.0'), manifest('0.2.0'), cargo('0.2.0')), undefined);
  assert.equal(
    zedVersionError(['integrations/zed/src/lib.rs'], manifest('0.2.0'), manifest('0.2.1'), cargo('0.2.1')),
    undefined,
  );
  assert.equal(
    zedVersionError(['integrations/zed/extension.toml'], undefined, manifest('0.1.0'), cargo('0.1.0')),
    undefined,
  );
});

test('the Zed manifest and Rust package must declare matching versions', () => {
  const changed = ['integrations/zed/extension.toml'];
  assert.match(zedVersionError(changed, manifest('0.2.0'), manifest('0.2.1'), cargo('0.2.0')), /Cargo\.toml/);
  assert.match(zedVersionError([], undefined, manifest('0.2.1'), '[package]'), /Cargo\.toml/);
  assert.match(zedVersionError([], undefined, '', ''), /extension\.toml/);
});
