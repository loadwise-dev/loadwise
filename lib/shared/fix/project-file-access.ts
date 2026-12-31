// The file access `--fix` gives a checker's applyFix. Every path must stay inside a project root, also after
// resolving links, a byte order mark is kept out of the matched text and written back, and each write replaces the
// file atomically so a crash or a full disk leaves either the old text or the new text.
import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { renameWithRetry, unlinkWithRetry } from '../system/atomic-write.js';
import { errorCode, errorMessage } from '../system/error-code.js';
import { matchesOpenFile } from '../system/exclusive-file.js';
import { isPathInside, isPathInsideOrEqual } from '../system/path-inside.js';
import { currentText, readBoundedFixText, readFixText } from './read-fix-text.js';
import { realTarget } from '../system/real-target.js';
import { fileKey } from '../system/file-key.js';
import { ReversalLockBusy, withReversalLock } from './reversal-lock.js';
import { CliUsageError } from '../system/sentry.js';
import { terminalSafe } from '../system/terminal-safe.js';
import type { FileUpdate, ProjectEdit } from '../types/fix-run.js';

const byteOrderMark = '\uFEFF';
// What `link` reports when a filesystem or a system policy does not allow hard links. Windows reports a volume
// without them, such as exFAT, as EISDIR.
const unavailableLinkErrors = new Set(['EACCES', 'EISDIR', 'ENOSYS', 'ENOTSUP', 'EOPNOTSUPP', 'EPERM']);

interface ProjectFileAccess {
  assertCanFix(file: string): void;
  resolveDirectory(directory: string): string;
  readSnapshotText(file: string, maximumBytes: number): string | undefined;
  readFile(file: string): string;
  writeFiles(updates: readonly FileUpdate[], beforeWrite?: () => void): void;
}

// `base` is the folder fix paths are relative to: the project root for maint, the working directory for the
// checkers whose finding paths are relative to it. A run that names files in several projects has a root for each.
function projectFileAccess(roots: readonly string[], base = roots[0]): ProjectFileAccess {
  const limits = roots.map((root) => ({ root: path.resolve(root), realRoot: realTarget(path.resolve(root)) }));
  const marked = new Set<string>();
  function resolveSafe(file: string, directory = false): { absolute: string; real: string } {
    if (file.includes('\0')) throw new Error('Invalid file path outside project root: ' + file);
    const absolute = path.resolve(base, file);
    // A file that does not exist yet resolves through its nearest existing folder.
    const real = realTarget(absolute);
    // The working directory can use the canonical spelling of a root supplied through an alias.
    const inside = (root: string, candidate: string) =>
      directory ? isPathInsideOrEqual(root, candidate) : isPathInside(root, candidate);
    const allowed = limits.some(
      ({ root, realRoot }) => (inside(root, absolute) || inside(realRoot, absolute)) && inside(realRoot, real),
    );
    if (!allowed) {
      throw new Error('Refusing to access file outside project root: ' + file);
    }
    // Fixes read their files before writing. Check the entire fix before any writes begin.
    const target = fs.lstatSync(real, { throwIfNoEntry: false });
    if (target?.isFile() && target.nlink > 1) throw new CliUsageError('Refusing to fix a hard-linked file: ' + file);
    if (!target && fs.lstatSync(absolute, { throwIfNoEntry: false })?.isSymbolicLink()) {
      throw new Error('Refusing to fix a dangling symbolic link: ' + file);
    }
    return { absolute, real };
  }
  return {
    assertCanFix: resolveSafe,
    resolveDirectory(directory) {
      const { real } = resolveSafe(directory, true);
      if (!fs.statSync(real).isDirectory()) throw new Error('Expected project directory: ' + directory);
      return real;
    },
    readSnapshotText(file, maximumBytes) {
      const { real } = resolveSafe(file);
      return readBoundedFixText(real, maximumBytes)?.replace(/^\uFEFF/, '');
    },
    readFile(file) {
      const { real } = resolveSafe(file);
      const text = readFixText(real);
      if (!text.startsWith(byteOrderMark)) return text;
      marked.add(fileKey(real));
      return text.slice(1);
    },
    writeFiles(updates, beforeWrite) {
      // Standalone checker changes use project-relative names and omit the BOM from matches.
      // Stage and roll back a single finding as a unit, preserving separately accepted IDs.
      const resolved = updates.map(({ file, before, after }) => {
        const { real } = resolveSafe(file);
        const prefix = marked.has(fileKey(real)) ? byteOrderMark : '';
        return { file: real, before: before === undefined ? undefined : prefix + before, after: prefix + after };
      });
      writeFixUpdates(resolved, undefined, () => {
        for (const [index, { file }] of updates.entries()) {
          if (resolveSafe(file).real !== resolved[index].file)
            throw new Error('File changed while applying fixes: ' + file);
        }
        beforeWrite?.();
      });
    },
  };
}

// Creates the staged file empty and checks that it resolves where it was named before it receives any text: a folder
// swapped for a link would put it, and the fix text, outside the project. `finalMode` sets the exact bits the umask
// would narrow.
function writeStagedFile(temporary: string, text: string, creationMode: number, finalMode: number | undefined): void {
  const descriptor = fs.openSync(temporary, 'wx', creationMode);
  try {
    if (realTarget(temporary) !== temporary) throw new Error('File changed while applying fixes: ' + temporary);
    fs.writeFileSync(descriptor, text);
    if (finalMode !== undefined) fs.fchmodSync(descriptor, finalMode);
    fs.fsyncSync(descriptor);
  } finally {
    fs.closeSync(descriptor);
  }
}

type StagedUpdate = ProjectEdit & { temporary: string; backup: string; mode?: number; keepBackup?: boolean };

// A hard link makes the complete staged file appear at once and never replaces an existing one. The exclusive copy
// used where links are unavailable does not replace one either. Returns whether the file was linked.
function publishNewFile(temporary: string, file: string): boolean {
  try {
    fs.linkSync(temporary, file);
    return true;
  } catch (error) {
    if (!unavailableLinkErrors.has(errorCode(error) ?? '')) throw error;
  }
  fs.copyFileSync(temporary, file, fs.constants.COPYFILE_EXCL);
  return false;
}

function assertCurrentTarget(file: string, expected: string | undefined): void {
  if (realTarget(file) !== file || currentText(file) !== expected)
    throw new Error('File changed while applying fixes: ' + file);
}

function assertSingleLinkTarget(file: string, expected: string, action: 'remove' | 'replace'): void {
  assertCurrentTarget(file, expected);
  if (fs.lstatSync(file).nlink !== 1) throw new CliUsageError(`Refusing to ${action} a hard-linked file: ${file}`);
}

// Hold the same claim across the final content check and replacement in competing Loadwise runs.
function withTargetClaim(file: string, write: () => void): void {
  const directory = path.dirname(file);
  if (realTarget(directory) !== directory) throw new Error('File changed while applying fixes: ' + file);
  const key = createHash('sha256').update(fileKey(file)).digest('hex');
  withReversalLock(directory, '.loadwise-' + key, write);
}

function commitStagedUpdates(staged: readonly StagedUpdate[], written: StagedUpdate[]): void {
  for (const update of staged) {
    const { file, before, after, temporary } = update;
    withTargetClaim(file, () => {
      let linked = false;
      if (before === undefined) {
        assertCurrentTarget(file, before);
        linked = publishNewFile(temporary, file);
      } else if (after === undefined) {
        assertSingleLinkTarget(file, before, 'remove');
        unlinkWithRetry(file, () => assertSingleLinkTarget(file, before, 'remove'));
      } else renameWithRetry(temporary, file, () => assertSingleLinkTarget(file, before, 'replace'));
      written.push(update);
      // Drop the staged name at once: later fixes refuse a file with two names. A failure here rolls the run back.
      if (linked) unlinkWithRetry(temporary);
    });
  }
}

function notifyRestored(onRestored: () => void): void {
  try {
    onRestored();
  } catch {
    // The failure that stopped the write is the one to report.
  }
}

function createParentFolders(directory: string, createdFolders: Map<string, fs.Stats>): void {
  const first = fs.mkdirSync(directory, { recursive: true });
  if (!first) return;
  // Windows can return an extended-length path even when the requested path was ordinary.
  const boundary = fs.realpathSync.native(first);
  for (let current = directory; isPathInsideOrEqual(boundary, current); current = path.dirname(current)) {
    createdFolders.set(current, fs.lstatSync(current));
    if (path.relative(boundary, current) === '') break;
  }
}

function removeEmptyFolders(createdFolders: Map<string, fs.Stats>): void {
  for (const [directory, original] of [...createdFolders].sort(([left], [right]) => right.length - left.length)) {
    try {
      const current = fs.lstatSync(directory);
      if (current.ino === original.ino && current.dev === original.dev && realTarget(directory) === directory)
        fs.rmdirSync(directory);
    } catch {
      // Keep folders in use by concurrent writers or holding rollback backups.
    }
  }
}

function assertWritable(file: string): void {
  try {
    fs.accessSync(file, fs.constants.W_OK);
  } catch (error) {
    const code = errorCode(error);
    if (code === 'EPERM' || code === 'EACCES' || code === 'EROFS')
      throw new CliUsageError(`Cannot write ${file}: it is read-only. No files changed.`);
    throw error;
  }
}

// Register each temporary before writing it so cleanup also covers a partial write.
function stageUpdates(
  updates: readonly ProjectEdit[],
  staged: StagedUpdate[],
  createdFolders: Map<string, fs.Stats>,
): void {
  for (const update of updates) {
    const { file, before } = update;
    assertCurrentTarget(file, before);
    if (before === undefined) createParentFolders(path.dirname(file), createdFolders);
    else assertWritable(file);
    // A fixed-length name also fits when the target name is near the filesystem limit.
    const temporary = path.join(path.dirname(file), '.loadwise-' + randomUUID() + '.tmp');
    const backup = path.join(path.dirname(file), '.loadwise-' + randomUUID() + '.tmp');
    const mode = before === undefined ? undefined : fs.statSync(file).mode & 0o7777;
    staged.push({ ...update, temporary, backup, mode });
    if (update.after !== undefined)
      writeStagedFile(temporary, update.after, before === undefined ? 0o644 : 0o600, mode);
    // A concurrent edit or a full disk can prevent us from recreating the original during rollback.
    if (before !== undefined) writeStagedFile(backup, before, 0o600, 0o600);
  }
}

// The backup doubles as the replacement when the disk is full. Keep it private if publication fails.
function restoreBackup(update: StagedUpdate, assertStillApplied: () => void): void {
  const { backup, before, after, file, mode } = update;
  const descriptor = fs.openSync(backup, fs.constants.O_RDWR | fs.constants.O_NOFOLLOW | fs.constants.O_NONBLOCK);
  try {
    if (!matchesOpenFile(backup, descriptor)) throw new Error('Backup changed while restoring fixes: ' + backup);
    assertCurrentTarget(backup, before);
    if (mode !== undefined) fs.fchmodSync(descriptor, mode);
    try {
      if (after === undefined) publishNewFile(backup, file);
      else renameWithRetry(backup, file, assertStillApplied);
    } catch (error) {
      fs.fchmodSync(descriptor, 0o600);
      throw error;
    }
  } finally {
    fs.closeSync(descriptor);
  }
}

function restoreWrittenUpdates(written: StagedUpdate[]): string[] {
  const unrestored: string[] = [];
  for (const update of written.reverse()) {
    const { file, before, after, backup } = update;
    const assertStillApplied = (): void => assertCurrentTarget(file, after);
    try {
      withTargetClaim(file, () => {
        assertStillApplied();
        if (before === undefined) unlinkWithRetry(file, assertStillApplied);
        else restoreBackup(update, assertStillApplied);
      });
    } catch {
      update.keepBackup = before !== undefined;
      unrestored.push(update.keepBackup ? `${file} (original saved at ${backup})` : file);
    }
  }
  return unrestored;
}

export class UnrestoredFixError extends Error {}

function removeStagedFile(file: string): void {
  try {
    fs.rmSync(file, { force: true });
  } catch (error) {
    console.error(terminalSafe(`Could not remove ${file}: ${errorMessage(error)}`));
  }
}

// Stage all writes before replacing any file so a later failure can roll back earlier replacements.
function writeFixUpdates(
  updates: readonly ProjectEdit[],
  onCommit?: () => void,
  beforeWrite?: () => void,
  onRestored?: () => void,
): void {
  const staged: StagedUpdate[] = [];
  const written: StagedUpdate[] = [];
  const createdFolders = new Map<string, fs.Stats>();
  try {
    stageUpdates(updates, staged, createdFolders);
    beforeWrite?.();
    commitStagedUpdates(staged, written);
    onCommit?.();
    createdFolders.clear();
  } catch (error) {
    const unrestored = restoreWrittenUpdates(written);
    if (unrestored.length)
      throw new UnrestoredFixError(
        errorMessage(error) + ' Review files that could not be restored: ' + unrestored.join(', '),
      );
    if (onRestored) notifyRestored(onRestored);
    if (error instanceof CliUsageError || error instanceof ReversalLockBusy) throw error;
    throw new Error(errorMessage(error));
  } finally {
    for (const { temporary, backup, before, after, keepBackup } of staged) {
      if (after !== undefined) removeStagedFile(temporary);
      if (before !== undefined && !keepBackup) removeStagedFile(backup);
    }
    removeEmptyFolders(createdFolders);
  }
}

export { currentText, projectFileAccess, withTargetClaim, writeFixUpdates };
