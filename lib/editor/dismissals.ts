// Dismissed findings live in .loadwise/dismissed.json at the workspace folder root, never in the
// user's code. A finding is matched by file, rule and the trimmed text of its flagged line, so it
// stays hidden across rescans and line shifts and returns once that line changes. An entry without
// line text hides the rule for the whole file. Paths are stored relative to the folder, so the file
// can be shared through version control.
import { randomInt } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { ReversalLockBusy, withReversalLock } from '../shared/fix/reversal-lock.js';
import { writeResolvedFileAtomic } from '../shared/system/atomic-write.js';
import { realTarget } from '../shared/system/real-target.js';
import { errorCode, errorMessage } from '../shared/system/error-code.js';
import { isRecord } from '../shared/system/is-record.js';
import { samePathSpelling } from './workspace-paths.js';
import { isPathInsideOrEqual } from '../shared/system/path-inside.js';
import type { DismissalEntry, Dismissals } from './types/dismissal.js';
import { relativePosix, toPosixPath } from '../shared/system/posix-path.js';

/** The saved dismissals, or why the file cannot be read; such a file is never overwritten. */
type StoredDismissals = { entries: DismissalEntry[]; problem?: undefined } | { problem: string; entries?: undefined };

interface DismissalsOptions {
  /** The file exists but cannot be used; the message names it and the reason. */
  onProblem(message: string): void;
}

const dismissalsPath = path.join('.loadwise', 'dismissed.json');
const retryDelaysMs = [10, 20, 40, 80, 160, 320];
// The file is read synchronously on every change to it; a file this large is not a list of
// dismissals anyone curates, and parsing it would stall the server.
const maxDismissalBytes = 4 * 1024 * 1024;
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
  if (stored.file.includes('\0')) return;
  const entry: DismissalEntry = { file: path.resolve(root, stored.file), ruleId: stored.ruleId };
  if (typeof stored.lineText === 'string') {
    const marker = stored.lineText.lastIndexOf(occurrenceMarker);
    entry.lineText = marker < 0 ? stored.lineText : stored.lineText.slice(0, marker);
    if (marker >= 0) entry.occurrence = stored.lineText.slice(marker + occurrenceMarker.length);
  }
  if (stored.occurrence !== undefined) {
    if (entry.lineText === undefined || typeof stored.occurrence !== 'string') return;
    entry.occurrence = stored.occurrence;
  }
  return entry;
}

function readEntries(filename: string, root: string): StoredDismissals {
  let stored: unknown;
  try {
    const descriptor = fs.openSync(filename, fs.constants.O_RDONLY | (fs.constants.O_NONBLOCK ?? 0));
    try {
      const stat = fs.fstatSync(descriptor);
      if (!stat.isFile()) return { problem: 'must be a regular file' };
      if (stat.size > maxDismissalBytes) {
        return { problem: 'is larger than ' + maxDismissalBytes / 1024 / 1024 + ' MB' };
      }
      // Windows editors may save the hand-editable file with a byte order mark.
      stored = JSON.parse(fs.readFileSync(descriptor, 'utf8').replace(/^\uFEFF/, ''));
    } finally {
      fs.closeSync(descriptor);
    }
  } catch (error) {
    if (errorCode(error) === 'ENOENT') return { entries: [] };
    return { problem: 'cannot be read: ' + errorMessage(error) };
  }
  if (!Array.isArray(stored)) return { problem: 'does not hold a list of dismissals' };
  return { entries: stored.flatMap((item: unknown) => storedEntry(root, item) ?? []) };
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

async function retryContention(write: () => void): Promise<void> {
  for (let attempt = 0; ; attempt++) {
    try {
      return write();
    } catch (error) {
      if (!(error instanceof ReversalLockBusy)) throw error;
      const wait = retryDelaysMs[attempt];
      if (!wait) throw new Error('Retry after the other editor finishes. ' + error.message);
      await delay(wait + randomInt(wait));
    }
  }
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
  // A file that does not parse keeps the dismissals already shown: it may be mid-rewrite by a
  // checkout, and an edit the user is still making should not flood the editor with findings.
  function load(): void {
    const stored = readEntries(filename, root);
    if (stored.entries) replace(stored.entries);
    else onProblem(describe(stored.problem));
  }
  // Writes run one after another, each on the latest saved entries, so quick dismissals never lose
  // one. The shown state changes only once the file holds it.
  function update(transform: (entries: DismissalEntry[]) => DismissalEntry[]): Promise<void> {
    function write(): void {
      const target = realTarget(filename);
      if (!isPathInsideOrEqual(realTarget(root), target)) {
        throw new Error(describe('resolves outside the workspace folder') + ' Nothing was written.');
      }
      fs.mkdirSync(path.dirname(target), { recursive: true });
      withReversalLock(path.dirname(target), path.basename(target), () => {
        // Older editors left no PID, so an existing legacy lock cannot be safely reclaimed.
        const legacyLock = target + '.lock';
        if (fs.lstatSync(legacyLock, { throwIfNoEntry: false }))
          throw new ReversalLockBusy('If all editors are closed, remove the old dismissal lock at ' + legacyLock + '.');
        const stored = readEntries(target, root);
        if (stored.entries === undefined) {
          throw new Error(describe(stored.problem) + ' Fix or remove it, then try again; it was left unchanged.');
        }
        const entries = transform(stored.entries);
        writeResolvedFileAtomic(target, serialize(root, entries));
        replace(entries);
      });
    }
    const next = pendingWrite
      .catch(() => {
        // A failed earlier write already reported its error to its own caller; this one starts afresh.
      })
      .then(() => retryContention(write));
    pendingWrite = next;
    return next;
  }
  load();
  return {
    entries: () => [...current],
    has(site) {
      if (matches(site) || matches({ file: site.file, ruleId: site.ruleId })) return true;
      // Older line-only entries are safe only when exactly one finding currently matches.
      return site.occurrence === '1/1' && matches({ ...site, occurrence: undefined });
    },
    add(entry) {
      const matchesNew = dismissalIndex([entry]);
      return update((entries) => (entries.some(matchesNew) ? entries : [...entries, entry]));
    },
    remove(removed) {
      const matchesRemoved = dismissalIndex(removed);
      return update((entries) => entries.filter((entry) => !matchesRemoved(entry)));
    },
    reload: load,
  };
}

export { createDismissals, dismissalsPath };
