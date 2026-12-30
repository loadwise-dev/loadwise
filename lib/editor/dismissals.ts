// Dismissed findings live in .loadwise/dismissed.json at the workspace folder root, never in the
// user's code. A finding is matched by file, rule and the trimmed text of its flagged line, so it
// stays hidden across rescans and line shifts and returns once that line changes. An entry without
// line text hides the rule for the whole file. Paths are stored relative to the folder, so the file
// can be shared through version control.
import fs from 'node:fs';
import path from 'node:path';
import { ReversalLockBusy, withReversalLock } from '../shared/fix/reversal-lock.js';
import { writeResolvedFileAtomicOnce } from '../shared/system/atomic-write.js';
import { retryEditorWrite } from './retry-editor-write.js';
import { realTarget } from '../shared/system/real-target.js';
import { readPolicyText, readPolicyTextSync } from '../shared/system/read-policy-text.js';
import { errorCode, errorMessage } from '../shared/system/error-code.js';
import { isRecord } from '../shared/system/is-record.js';
import { canDismiss } from '../shared/system/can-dismiss.js';
import { samePathSpelling } from './workspace-paths.js';
import { isPathInside, isPathInsideOrEqual } from '../shared/system/path-inside.js';
import type { DismissalEntry, Dismissals } from './types/dismissal.js';
import { relativePosix, toPosixPath } from '../shared/system/posix-path.js';

/** The saved dismissals, or why the file cannot be read; such a file is never overwritten. */
type StoredDismissals = { entries: DismissalEntry[]; problem?: undefined } | { problem: string; entries?: undefined };

interface DismissalsOptions {
  /** The file exists but cannot be used; the message names it and the reason. */
  onProblem(message: string): void;
}

const dismissalsPath = path.join('.loadwise', 'dismissed.json');
// Even with asynchronous watcher reads, parsing a huge dismissal list would stall the server.
const maxDismissalBytes = 4 * 1024 * 1024;
const readFlags = fs.constants.O_RDONLY | (fs.constants.O_NONBLOCK ?? 0);
// A real source line never contains a newline. Older clients preserve this string through writes,
// but cannot mistake an occurrence-specific dismissal for every statement with the same text.
const occurrenceMarker = '\nloadwise-occurrence:';

function keyOf({ file, ruleId, lineText, occurrence }: DismissalEntry): string {
  return JSON.stringify([file.toLowerCase(), ruleId, lineText ?? null, occurrence ?? null]);
}

function dismissalIndex(entries: readonly DismissalEntry[]) {
  const pathsByKey = new Map<string, Set<string>>();
  for (const entry of entries) {
    const key = keyOf(entry);
    const files = pathsByKey.get(key) ?? new Set<string>();
    files.add(entry.file);
    pathsByKey.set(key, files);
  }
  return (entry: DismissalEntry) => {
    const files = pathsByKey.get(keyOf(entry));
    if (!files) return false;
    if (files.has(entry.file)) return true;
    for (const file of files) if (samePathSpelling(file, entry.file)) return true;
    return false;
  };
}

function storedEntry(root: string, stored: unknown): DismissalEntry | undefined {
  if (!isRecord(stored) || typeof stored.file !== 'string' || typeof stored.ruleId !== 'string') return;
  if (!stored.file || !stored.ruleId || stored.file.includes('\0')) return;
  if (stored.lineText !== undefined && typeof stored.lineText !== 'string') return;
  const entry: DismissalEntry = { file: path.resolve(root, stored.file), ruleId: stored.ruleId };
  if (!isPathInside(root, entry.file)) return;
  if (typeof stored.lineText === 'string') {
    const marker = stored.lineText.lastIndexOf(occurrenceMarker);
    entry.lineText = marker < 0 ? stored.lineText : stored.lineText.slice(0, marker);
    if (marker >= 0) {
      entry.occurrence = stored.lineText.slice(marker + occurrenceMarker.length);
      if (!entry.occurrence) return;
    }
  }
  if (stored.occurrence !== undefined) {
    if (entry.lineText === undefined || typeof stored.occurrence !== 'string' || !stored.occurrence) return;
    entry.occurrence = stored.occurrence;
  }
  return entry;
}

function readFailure(error: unknown): StoredDismissals {
  if (errorCode(error) === 'ENOENT') return { entries: [] };
  return { problem: 'cannot be read: ' + errorMessage(error) };
}

function readEntries(filename: string, root: string): StoredDismissals {
  try {
    const descriptor = fs.openSync(filename, readFlags);
    try {
      const stat = fs.fstatSync(descriptor, { bigint: true });
      if (!stat.isFile()) return { problem: 'must be a regular file' };
      return parseEntries(readPolicyTextSync(descriptor, stat.size, maxDismissalBytes), root);
    } finally {
      fs.closeSync(descriptor);
    }
  } catch (error) {
    return readFailure(error);
  }
}

async function readWatchedEntries(filename: string, root: string, signal: AbortSignal): Promise<StoredDismissals> {
  try {
    const file = await fs.promises.open(filename, readFlags);
    try {
      const stat = await file.stat();
      if (!stat.isFile()) return { problem: 'must be a regular file' };
      const text = await readPolicyText(file, stat.size, maxDismissalBytes, signal);
      signal.throwIfAborted();
      return parseEntries(text, root);
    } finally {
      await file.close();
    }
  } catch (error) {
    return readFailure(error);
  }
}

function parseEntries(text: string | undefined, root: string): StoredDismissals {
  if (text === undefined) return { problem: 'is larger than ' + maxDismissalBytes / 1024 / 1024 + ' MB' };
  // Windows editors may save the hand-editable file with a byte order mark.
  const stored: unknown = JSON.parse(text.replace(/^\uFEFF/, ''));
  if (!Array.isArray(stored)) return { problem: 'does not hold a list of dismissals' };
  const entries: DismissalEntry[] = [];
  for (const item of stored) {
    const entry = storedEntry(root, item);
    if (!entry) return { problem: 'has an invalid dismissal at entry ' + (entries.length + 1) };
    entries.push(entry);
  }
  return { entries };
}

function serialize(root: string, entries: readonly DismissalEntry[]): string {
  const stored = entries.map(({ file, ruleId, lineText, occurrence }) => ({
    file: relativePosix(root, file),
    ruleId,
    ...(typeof lineText === 'string'
      ? { lineText: occurrence ? lineText + occurrenceMarker + occurrence : lineText }
      : {}),
  }));
  return JSON.stringify(stored, null, 2) + '\n';
}

function createDismissals(root: string, { onProblem }: DismissalsOptions): Dismissals {
  const filename = path.join(root, dismissalsPath);
  const describe = (problem: string) => toPosixPath(dismissalsPath) + ' in ' + root + ' ' + problem + '.';
  let current: DismissalEntry[] = [];
  let matches = dismissalIndex([]);
  let pendingWrite: Promise<void> = Promise.resolve();
  function replace(next: DismissalEntry[]): void {
    current = next;
    matches = dismissalIndex(current);
  }
  // A broken file cannot suppress a finding, including a decision from a previous successful read.
  function load(stored = readEntries(filename, root)): void {
    replace(stored.entries ?? []);
    if (stored.problem) onProblem(describe(stored.problem));
  }
  // Writes run one after another, each on the latest saved entries, so quick dismissals never lose
  // one. The shown state changes only once the file holds it.
  function update(transform: (entries: DismissalEntry[]) => DismissalEntry[]): Promise<void> {
    function write(): void {
      // Resolve the directory only. Following a linked dismissal file could replace another workspace file.
      const target = path.join(realTarget(path.dirname(filename)), path.basename(filename));
      if (!isPathInsideOrEqual(realTarget(root), target)) {
        throw new Error(describe('resolves outside the workspace folder') + ' Nothing was written.');
      }
      fs.mkdirSync(path.dirname(target), { recursive: true });
      withReversalLock(path.dirname(target), path.basename(target), () => {
        if (fs.lstatSync(target, { throwIfNoEntry: false })?.isSymbolicLink())
          throw new Error(describe('is a symbolic link') + ' Nothing was written.');
        // Older editors left no PID, so an existing legacy lock cannot be safely reclaimed.
        const legacyLock = target + '.lock';
        if (fs.lstatSync(legacyLock, { throwIfNoEntry: false }))
          throw new ReversalLockBusy('If all editors are closed, remove the old dismissal lock at ' + legacyLock + '.');
        const stored = readEntries(target, root);
        if (stored.entries === undefined) {
          throw new Error(describe(stored.problem) + ' Fix or remove it, then try again; it was left unchanged.');
        }
        const entries = transform(stored.entries);
        writeResolvedFileAtomicOnce(target, serialize(root, entries));
        replace(entries);
      });
    }
    const next = pendingWrite
      .catch(() => {
        // A failed earlier write already reported its error to its own caller; this one starts afresh.
      })
      .then(() => retryEditorWrite(write));
    pendingWrite = next;
    return next;
  }
  load();
  return {
    entries: () => [...current],
    has(site) {
      if (!canDismiss(site.ruleId)) return false;
      if (matches(site) || matches({ file: site.file, ruleId: site.ruleId })) return true;
      // Older line-only entries are safe only when exactly one finding currently matches.
      return site.occurrence === '1/1' && matches({ ...site, occurrence: undefined });
    },
    add(entry) {
      if (!canDismiss(entry.ruleId) || !isPathInside(root, entry.file)) return Promise.resolve();
      const matchesNew = dismissalIndex([entry]);
      return update((entries) => (entries.some(matchesNew) ? entries : [...entries, entry]));
    },
    remove(removed) {
      const matchesRemoved = dismissalIndex(removed);
      return update((entries) => entries.filter((entry) => !matchesRemoved(entry)));
    },
    reload: load,
    async reloadAsync(signal) {
      const previous = current;
      const stored = await readWatchedEntries(filename, root, signal);
      // A local write or explicit reload supersedes a watcher read already in flight.
      if (!signal.aborted && previous === current) load(stored);
    },
  };
}

export { createDismissals, dismissalsPath };
