import type { CompilerOptions } from 'typescript';
import type { SchemaSnapshot } from '../types/db-snapshot.js';
import type { PrismaSchema } from '../types/prisma-schema.js';
import type { MigrationScan } from './project-indexes.js';
import { loadSnapshot, validateSnapshot } from '../../shared/schema-snapshot-file.js';
import { resetProjectRootCache } from '../../shared/nearest-project-root.js';

// Rules read the snapshot inside analyzeFile, which both engines call without a CLI options
// channel.
let activeSnapshot: SchemaSnapshot | undefined;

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
