// How the `@loadwise/engine-<platform>-<arch>` npm packages that carry the Go engine are named and laid out, for the
// scripts that write and check them. The CLI finds an installed one with lib/shared/system/engine-binary.ts, which is
// compiled into the published package and cannot be imported here: these scripts run before `tsc` has built anything.
// test/shared/engine-binary.test.ts packages with these names and resolves with that lookup, so the two cannot drift.
import { createHash } from 'node:crypto';
import fs from 'node:fs';

const scope = '@loadwise';
const packagePrefix = 'engine-';
const binaryName = 'loadwise-engine';
const hashBufferBytes = 128 * 1024;

/** `@loadwise/engine-linux-x64`, named after Node's `process.platform` and `process.arch`. */
function enginePackageName(platform, arch) {
  return `${scope}/${packagePrefix}${platform}-${arch}`;
}

/** The path of the executable inside a child package, relative to the package root. */
function engineBinaryRelativePath(platform) {
  return `bin/${binaryName}${platform === 'win32' ? '.exe' : ''}`;
}

function sha256Of(file) {
  const hash = createHash('sha256');
  const buffer = Buffer.allocUnsafe(hashBufferBytes);
  const descriptor = fs.openSync(file, 'r');
  try {
    for (;;) {
      const bytesRead = fs.readSync(descriptor, buffer);
      if (!bytesRead) return hash.digest('hex');
      hash.update(buffer.subarray(0, bytesRead));
    }
  } finally {
    fs.closeSync(descriptor);
  }
}

export { binaryName, enginePackageName, engineBinaryRelativePath, scope, sha256Of };
