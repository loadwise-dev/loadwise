// Append-only log of holdout consultations (bench/corpus/holdout/consultations.json).
// Every look at holdout scores can steer a decision, so each one is recorded with its purpose and build, and
// the scorer warns once the pinned holdout set has been consulted more often than its budget allows.
import fs from 'node:fs';
import path from 'node:path';
import { isRecord } from '../lib/shared/system/is-record.js';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';

export interface Consultation {
  /** UTC calendar day, YYYY-MM-DD. */
  date: string;
  purpose: string;
  /** Loadwise commit that produced the scores (the saved run's own revision for a replay), or "unknown". */
  build: string;
  /** Loadwise commit of the scorer that read them, when it differs from the producer or the producer is unknown. */
  scorer?: string;
  /** sha256 of the holdout manifest, so consultations of one pinned set can be counted. */
  manifestDigest: string;
}

export interface ConsultationLog {
  /** Consultations allowed per pinned holdout set before it must be replaced. */
  budget: number;
  consultations: Consultation[];
}

export function readConsultationLog(file: string): ConsultationLog {
  const parsed: ConsultationLog = JSON.parse(fs.readFileSync(file, 'utf8'));
  if (!Number.isSafeInteger(parsed.budget) || !Array.isArray(parsed.consultations))
    throw new Error(`${file} must hold { "budget": <integer>, "consultations": [] }.`);
  return parsed;
}

const LOCK_RETRY_MS = 25;
const LOCK_TIMEOUT_MS = 30_000;
// A consultation is milliseconds of work, so a lock this old belongs to a process that died holding it.
const LOCK_STALE_MS = 60_000;

function sleep(milliseconds: number): void {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds);
}

// The log is read, extended and rewritten, so two consultations at once would each miss the other's entry
// without a lock around the whole read-modify-write.
function withLogLock<Result>(file: string, action: () => Result): Result {
  const lockFile = `${path.resolve(file)}.lock`;
  const deadline = Date.now() + LOCK_TIMEOUT_MS;
  for (;;) {
    try {
      fs.closeSync(fs.openSync(lockFile, 'wx'));
      break;
    } catch (error) {
      if (!isRecord(error) || error.code !== 'EEXIST') throw error;
      const lockAge = Date.now() - (fs.statSync(lockFile, { throwIfNoEntry: false })?.mtimeMs ?? Date.now());
      if (lockAge > LOCK_STALE_MS) fs.rmSync(lockFile, { force: true });
      else if (Date.now() > deadline) throw new Error(`Timed out waiting for the consultation lock ${lockFile}.`);
      else sleep(LOCK_RETRY_MS);
    }
  }
  try {
    return action();
  } finally {
    fs.rmSync(lockFile, { force: true });
  }
}

/** Number of consultations of the given pinned set, including the new one. */
export function appendConsultation(file: string, entry: Consultation): { used: number; budget: number } {
  return withLogLock(file, () => {
    const log = readConsultationLog(file);
    // Append-only: earlier entries are written back unchanged.
    const updated: ConsultationLog = { budget: log.budget, consultations: [...log.consultations, entry] };
    writeFileAtomic(file, JSON.stringify(updated, null, 2) + '\n');
    const used = updated.consultations.filter(({ manifestDigest }) => manifestDigest === entry.manifestDigest).length;
    return { used, budget: log.budget };
  });
}

export function budgetWarning({ used, budget }: { used: number; budget: number }): string | undefined {
  if (used <= budget) return undefined;
  return (
    `Holdout consultation ${used} exceeds the budget of ${budget} for this pinned set. ` +
    'Its scores no longer estimate generalisation; pin fresh holdout projects before the next decision.'
  );
}

export function todayUtc(now = new Date()): string {
  return now.toISOString().slice(0, 10);
}
