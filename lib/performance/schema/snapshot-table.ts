import type { SchemaSnapshot, SnapshotTable, SnapshotTables } from '../types/db-snapshot.js';

const defaultPostgresSchema = 'public';
const byTables = new WeakMap<SnapshotTables, Map<string, SnapshotTable | undefined>>();

// Only the first dot separates the qualifier. A MongoDB collection can itself contain dots.
// Keep ambiguous names present with an undefined value, so a third match cannot make one unique.
function qualifiedNames(tables: SnapshotTables) {
  const known = byTables.get(tables);
  if (known) return known;
  const names = new Map<string, SnapshotTable | undefined>();
  for (const key of Object.keys(tables)) {
    const dot = key.indexOf('.');
    if (dot < 0) continue;
    const name = key.slice(dot + 1);
    names.set(name, names.has(name) ? undefined : tables[key]);
  }
  if (Object.isFrozen(tables)) byTables.set(tables, names);
  return names;
}

// `perf db` keys a table by its qualifier: the PostgreSQL schema, or the database name on MySQL and
// MongoDB (`shop.orders`). A snapshot covers one database, so an unqualified name also matches the
// one key qualified by any schema; two schemas with the same table name stay ambiguous and match
// none. Hand-written snapshots may use the bare name.
export function snapshotTableEntry(snapshot: SchemaSnapshot, name: string, schema?: string): SnapshotTable | undefined {
  const { tables } = snapshot;
  if (Object.hasOwn(tables, name)) return tables[name];
  const qualified = `${schema ?? defaultPostgresSchema}.${name}`;
  if (Object.hasOwn(tables, qualified)) return tables[qualified];
  if (schema !== undefined) return;
  return qualifiedNames(tables).get(name);
}
