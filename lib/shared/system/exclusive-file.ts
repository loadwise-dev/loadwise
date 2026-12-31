import fs from 'node:fs';

export function matchesOpenFile(file: string, descriptor: number): boolean {
  const current = fs.lstatSync(file, { bigint: true, throwIfNoEntry: false });
  if (!current?.isFile() || current.nlink !== 1n) return false;
  const opened = fs.fstatSync(descriptor, { bigint: true });
  return opened.nlink === 1n && opened.dev === current.dev && opened.ino === current.ino;
}

// A failed write must never clean up a replacement that took the original name.
export function withExclusiveFile(
  file: string,
  mode: number,
  initialize: (descriptor: number, assertCurrent: () => void) => void,
  retryCleanup: (remove: () => void) => void = (remove) => remove(),
): void {
  const descriptor = fs.openSync(file, 'wx', mode);
  const assertCurrent = () => {
    if (!matchesOpenFile(file, descriptor)) throw new Error('File changed during creation: ' + file);
  };
  try {
    assertCurrent();
    initialize(descriptor, assertCurrent);
  } catch (error) {
    try {
      retryCleanup(() => {
        if (matchesOpenFile(file, descriptor)) fs.unlinkSync(file);
      });
    } catch {
      // Report the original failure.
    }
    throw error;
  } finally {
    fs.closeSync(descriptor);
  }
}
