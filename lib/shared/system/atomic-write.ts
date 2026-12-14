// Writes user files (AGENTS.md, CLAUDE.md, the pre-commit hook, baselines) so a crash or a full disk leaves either
// the old text or the new text, never half of it.
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { errorCode } from './error-code.js';
import { realTarget } from './real-target.js';

const TRANSIENT_FILE_ERRORS = new Set(['EPERM', 'EACCES', 'EBUSY']);
const RETRY_DELAYS_MS = [10, 20, 40, 80];
const SLEEP_LOCK = new Int32Array(new SharedArrayBuffer(4));
const maximumFilenameBytes = 255;

// Windows can briefly refuse to rename or remove a file that another process, such as a virus scanner, has open.
function retryTransientErrors(operation: () => void): void {
  for (let attempt = 0; ; attempt++) {
    try {
      operation();
      return;
    } catch (error) {
      const code = errorCode(error);
      if (code && TRANSIENT_FILE_ERRORS.has(code) && attempt < RETRY_DELAYS_MS.length) {
        Atomics.wait(SLEEP_LOCK, 0, 0, RETRY_DELAYS_MS[attempt]);
        continue;
      }
      throw error;
    }
  }
}

function renameWithRetry(from: string, to: string, assertStillReplaceable?: () => void): void {
  retryTransientErrors(() => {
    assertStillReplaceable?.();
    fs.renameSync(from, to);
  });
}

// The file can change during a backoff, so `assertStillRemovable` runs before every retry and throws to keep it.
function unlinkWithRetry(filename: string, assertStillRemovable?: () => void): void {
  let retrying = false;
  retryTransientErrors(() => {
    if (retrying) assertStillRemovable?.();
    retrying = true;
    fs.unlinkSync(filename);
  });
}

// `mode` sets the file's permissions; without it a replaced file keeps its own.
function writeFileAtomic(filename: string, text: string, mode?: number) {
  // Renaming over a symlink would replace the link itself, so write where it points, also when the
  // link's target does not exist yet.
  const target = fs.existsSync(filename) ? fs.realpathSync(filename) : realTarget(filename);
  const existing = fs.statSync(target, { throwIfNoEntry: false });
  // A rename would split a hard link in two; write such a file in place so every name sees the
  // change.
  if (existing && existing.nlink > 1) {
    fs.writeFileSync(target, text);
    if (mode !== undefined) fs.chmodSync(target, mode);
    return;
  }
  replaceFileAtomic(target, text, mode ?? existing?.mode);
}

// Fix targets have already been resolved and authorized. An in-place write would update each name.
function writeResolvedFileAtomic(
  target: string,
  text: string,
  modeOrAssert?: number | (() => void),
  assertStillReplaceable?: () => void,
): void {
  const mode = typeof modeOrAssert === 'number' ? modeOrAssert : undefined;
  const assert = typeof modeOrAssert === 'function' ? modeOrAssert : assertStillReplaceable;
  const existing = fs.lstatSync(target, { throwIfNoEntry: false });
  if (existing?.isSymbolicLink()) throw new Error('Refusing to replace a symbolic link: ' + target);
  if (existing && existing.nlink > 1) throw new Error('Refusing to write a hard-linked file: ' + target);
  replaceFileAtomic(target, text, mode ?? existing?.mode, assert);
}

// A hidden, uniquely named file beside `file`, so the final rename stays on one filesystem.
function temporarySibling(file: string): string {
  const id = randomUUID();
  const name = `.${path.basename(file)}.${id}.tmp`;
  // Short names identify abandoned editor and cache writes. Long names still need room for the UUID.
  const temporary = Buffer.byteLength(name) > maximumFilenameBytes ? `.loadwise-${id}.tmp` : name;
  return path.join(path.dirname(file), temporary);
}

function replaceFileAtomic(
  target: string,
  text: string,
  mode: number | undefined,
  assertStillReplaceable?: () => void,
): void {
  const temporary = temporarySibling(target);
  try {
    fs.writeFileSync(temporary, text, { flag: 'wx' });
    // Set after creation: the umask would narrow a mode passed to the write.
    if (mode !== undefined) fs.chmodSync(temporary, mode & 0o7777);
    renameWithRetry(temporary, target, assertStillReplaceable);
  } finally {
    fs.rmSync(temporary, { force: true });
  }
}

export { renameWithRetry, temporarySibling, unlinkWithRetry, writeFileAtomic, writeResolvedFileAtomic };
