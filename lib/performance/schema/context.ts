import fs from 'node:fs';
import type { CompilerOptions } from 'typescript';
import type { SchemaSnapshot } from '../types/db-snapshot.js';
import type { PrismaSchema } from '../types/prisma-schema.js';
import type { MigrationScan } from './project-indexes.js';
import { isRecord } from '../../shared/system/is-record.js';
import { resetProjectRootCache } from '../../shared/nearest-project-root.js';

const supportedVersion = 1;
const dialects = new Set(['postgres', 'mysql', 'mongo']);

// Rules read the snapshot inside analyzeFile, which both engines call without a CLI options
// channel.
let activeSnapshot: SchemaSnapshot | undefined;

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

function useSnapshot(snapshot: SchemaSnapshot | undefined): void {
  // A fresh table directory per scan keeps both table descriptions and qualified-name lookups
  // isolated when the caller reuses a snapshot and adds or removes tables between scans.
  activeSnapshot = snapshot && { ...snapshot, tables: Object.freeze({ ...snapshot.tables }) };
  resetProjectRootCache();
}

function currentSnapshot(): SchemaSnapshot | undefined {
  return activeSnapshot;
}

interface SchemaInventory {
  migrations: Map<string, MigrationScan>;
  schemas: Map<string, PrismaSchema | undefined>;
  schemaTexts: Map<string, string>;
  compilerOptions: Map<string, CompilerOptions>;
  toolingFunctions: Map<string, Set<string>>;
}

let inventory: SchemaInventory | undefined;

export function schemaInventory(): SchemaInventory | undefined {
  return inventory;
}

// Share filesystem reads within one synchronous scan. Each watch refresh starts over,
// including when a previously missing file appears or a config's inherited options change.
export function withSchemaInventory<Result>(scan: () => Result): Result {
  if (inventory) return scan();
  resetProjectRootCache();
  inventory = {
    migrations: new Map(),
    schemas: new Map(),
    schemaTexts: new Map(),
    compilerOptions: new Map(),
    toolingFunctions: new Map(),
  };
  try {
    return scan();
  } finally {
    inventory = undefined;
    resetProjectRootCache();
  }
}

export { loadSnapshot, validateSnapshot, useSnapshot, currentSnapshot };
