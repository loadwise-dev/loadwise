// Writes user files (AGENTS.md, CLAUDE.md, the pre-commit hook, baselines) so a crash or a full disk leaves either
// the old text or the new text, never half of it.
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { errorCode } from './error-code.js';
import { withExclusiveFile } from './exclusive-file.js';
import { applyOwnership, ownershipOf, type FileOwnership } from './file-ownership.js';
import { realTarget } from './real-target.js';

const TRANSIENT_FILE_ERRORS = new Set(['EPERM', 'EACCES', 'EBUSY']);
const RETRY_DELAYS_MS = [10, 20, 40, 80];
const SLEEP_LOCK = new Int32Array(new SharedArrayBuffer(4));
const maximumFilenameBytes = 255;

export function isTransientFileError(error: unknown): boolean {
  return TRANSIENT_FILE_ERRORS.has(errorCode(error) ?? '');
}

// Windows can briefly refuse to rename or remove a file that another process, such as a virus scanner, has open.
function retryTransientErrors(operation: () => void): void {
  for (let attempt = 0; ; attempt++) {
    try {
      operation();
      return;
    } catch (error) {
      if (isTransientFileError(error) && attempt < RETRY_DELAYS_MS.length) {
        Atomics.wait(SLEEP_LOCK, 0, 0, RETRY_DELAYS_MS[attempt]);
        continue;
      }
      throw error;
    }
  }
}

function renameWithRetry(
  from: string,
  to: string,
  assertStillReplaceable?: () => void,
  retry = retryTransientErrors,
): void {
  retry(() => {
    assertStillReplaceable?.();
    fs.renameSync(from, to);
  });
}

// `mode` sets the file's permissions; without it a replaced file keeps its own.
function writeFileAtomic(filename: string, text: string, mode?: number) {
  // Renaming over a symlink would replace the link itself, so write where it points, also when the
  // link's target does not exist yet.
  writeResolvedFileAtomic(realTarget(filename), text, mode);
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
  replaceFileAtomic(target, text, mode, assert, retryTransientErrors);
}

function replacementOwnership(target: string, mode: number | undefined): FileOwnership | undefined {
  const existing = fs.lstatSync(target, { throwIfNoEntry: false });
  if (existing?.isSymbolicLink()) throw new Error('Refusing to replace a symbolic link: ' + target);
  if (existing && existing.nlink > 1) throw new Error('Refusing to write a hard-linked file: ' + target);
  const requested = mode === undefined ? undefined : { mode: mode & 0o7777 };
  return existing ? { ...ownershipOf(existing), ...requested } : requested;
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
  requestedMode: number | undefined,
  assertStillReplaceable: (() => void) | undefined,
  retry: typeof retryTransientErrors,
): void {
  const ownership = replacementOwnership(target, requestedMode);
  const temporary = temporarySibling(target);
  withExclusiveFile(
    temporary,
    ownership === undefined ? 0o644 : 0o600,
    (descriptor, assertCurrent) => {
      fs.writeFileSync(descriptor, text);
      if (ownership) applyOwnership(descriptor, ownership);
      fs.fsyncSync(descriptor);
      const verify = () => {
        assertStillReplaceable?.();
        if (replacementOwnership(target, requestedMode)?.mode !== ownership?.mode)
          throw new Error('File mode changed during write: ' + target);
        assertCurrent();
      };
      renameWithRetry(temporary, target, verify, retry);
    },
    retry,
  );
}

export { renameWithRetry, temporarySibling, writeFileAtomic, writeResolvedFileAtomic };
