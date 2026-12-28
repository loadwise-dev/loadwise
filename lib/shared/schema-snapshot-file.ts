// Reads and checks a `--schema` snapshot. It loads no checker code, so a watch can reject a bad file before it starts.
import fs from 'node:fs';
import type { SchemaSnapshot } from '../performance/types/db-snapshot.js';
import { isRecord } from './system/is-record.js';

const supportedVersion = 1;
const dialects = new Set(['postgres', 'mysql', 'mongo']);

function invalid(detail: string): Error {
  // The snapshot path may be user-chosen, but its contents are never echoed so stray data cannot
  // leak.
  return new Error('Invalid schema snapshot: ' + detail + '.');
}

function isNonNegative(value: unknown): boolean {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0;
}

function validateRoundTrip(roundTrip: unknown): void {
  if (roundTrip === undefined) return;
  if (!isRecord(roundTrip) || !isNonNegative(roundTrip.medianMs)) throw invalid('roundTrip.medianMs');
  if (typeof roundTrip.runs !== 'number' || !Number.isSafeInteger(roundTrip.runs) || roundTrip.runs < 1)
    throw invalid('roundTrip.runs');
  if (roundTrip.kind !== 'measured') throw invalid('roundTrip.kind');
}

function validateIndex(index: unknown, label: string): void {
  if (!isRecord(index) || !Array.isArray(index.keys) || !index.keys.every(isRecord)) {
    throw invalid(label + ' keys');
  }
}

function validateTable(name: string, table: unknown): void {
  const label = 'table ' + JSON.stringify(name);
  if (!isRecord(table)) throw invalid(label);
  if (table.rowEstimate !== undefined && !isNonNegative(table.rowEstimate)) throw invalid(label + ' rowEstimate');
  const { indexes } = table;
  if (indexes !== undefined && !Array.isArray(indexes)) throw invalid(label + ' indexes');
  if (Array.isArray(indexes)) for (const index of indexes) validateIndex(index, label);
  if (table.foreignKeys !== undefined && !Array.isArray(table.foreignKeys)) throw invalid(label + ' foreignKeys');
}

// The assertion signature carries the checked shape; the checks cover only what the rules read.
function assertSnapshotShape(snapshot: unknown): asserts snapshot is SchemaSnapshot {
  if (!isRecord(snapshot)) throw invalid('expected a JSON object');
  if (snapshot.version !== supportedVersion) {
    throw new Error(`Unsupported schema snapshot version; this tool reads version ${supportedVersion}.`);
  }
  if (typeof snapshot.dialect !== 'string' || !dialects.has(snapshot.dialect))
    throw invalid('dialect must be postgres, mysql or mongo');
  if (snapshot.capturedAt !== undefined && typeof snapshot.capturedAt !== 'string') throw invalid('capturedAt');
  if (snapshot.statsAgeDays !== undefined && !isNonNegative(snapshot.statsAgeDays)) throw invalid('statsAgeDays');
  validateRoundTrip(snapshot.roundTrip);
  if (!isRecord(snapshot.tables)) throw invalid('tables');
  for (const [name, table] of Object.entries(snapshot.tables)) validateTable(name, table);
  // The checks above cover what the rules read; the file's remaining fields are informational.
}

function validateSnapshot(snapshot: unknown): SchemaSnapshot {
  assertSnapshotShape(snapshot);
  return snapshot;
}

function loadSnapshot(filename: string): SchemaSnapshot {
  const raw = fs.readFileSync(filename, 'utf8').replace(/^\uFEFF/, '');
  let snapshot: unknown;
  try {
    snapshot = JSON.parse(raw);
  } catch {
    throw invalid('the file is not valid JSON');
  }
  return validateSnapshot(snapshot);
}

export { loadSnapshot, validateSnapshot };
