import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { toPosixPath } from './system/posix-path.js';
import { snapshotRealpath } from './system/probe-snapshot.js';

let cachedTempDirectory: string | undefined;

function realDirectory(directory: string): string {
  try {
    return snapshotRealpath(directory);
  } catch {
    return path.resolve(directory);
  }
}

function realTemporaryDirectory(): string {
  cachedTempDirectory ??= realDirectory(os.tmpdir());
  return cachedTempDirectory;
}

/**
 * Checks whether `target` exists without throwing on sandboxed or restricted parent directories.
 */
function safeExists(target: string): boolean {
  try {
    return fs.existsSync(target);
  } catch {
    return false;
  }
}

/**
 * Returns true when `directory` resolves to the OS temporary root, stopping upward project walks
 * so a manifest above `os.tmpdir()` never claims throwaway temp projects.
 */
function isTempRoot(directory: string): boolean {
  return realDirectory(directory) === realTemporaryDirectory();
}

// A path that does not exist yet, such as a file an ignore rule is asked about, keeps the real
// spelling of its nearest existing ancestor so it compares with a resolved base.
function realExistingPrefix(target: string): string {
  const missing: string[] = [];
  for (let current = path.resolve(target); ; current = path.dirname(current)) {
    try {
      return path.join(fs.realpathSync.native(current), ...missing.reverse());
    } catch {
      if (current === path.dirname(current)) return path.resolve(target);
      missing.push(path.basename(current));
    }
  }
}

// Keep a named symlink under the base. Compare real parent directories only when the
// base and file use different spellings, such as a symlinked macOS temporary root.
function relativeToBase(base: string, file: string): string {
  let relativeFile = path.relative(base, file);
  if (relativeFile.startsWith('..') || path.isAbsolute(relativeFile)) {
    const realFileParent = realExistingPrefix(path.dirname(file));
    relativeFile = path.relative(realDirectory(base), path.join(realFileParent, path.basename(file)));
  }
  return toPosixPath(relativeFile);
}

export { isTempRoot, realDirectory, realExistingPrefix, relativeToBase, safeExists };
