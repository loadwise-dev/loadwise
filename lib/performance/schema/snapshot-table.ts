import type { SchemaSnapshot, SnapshotTable, SnapshotTables } from '../types/db-snapshot.js';

const defaultPostgresSchema = 'public';
const byTables = new WeakMap<SnapshotTables, Map<string, SnapshotTable | undefined>>();

// Index each suffix once, including dotted collection names. An ambiguous suffix stays
// present with an undefined value, so a third match cannot make it unique again.
function qualifiedNames(tables: SnapshotTables) {
  const known = byTables.get(tables);
  if (known) return known;
  const names = new Map<string, SnapshotTable | undefined>();
  for (const key of Object.keys(tables)) {
    for (let dot = key.indexOf('.'); dot >= 0; dot = key.indexOf('.', dot + 1)) {
      const name = key.slice(dot + 1);
      names.set(name, names.has(name) ? undefined : tables[key]);
    }
  }
  if (Object.isFrozen(tables)) byTables.set(tables, names);
  return names;
}

// `perf db` keys a table by its qualifier: the PostgreSQL schema, or the database name on MySQL and
// MongoDB (`shop.orders`). A snapshot covers one database, so an unqualified name also matches the
// one key qualified by any schema; two schemas with the same table name stay ambiguous and match
// none. Hand-written snapshots may use the bare name.
export function snapshotTableEntry(snapshot: SchemaSnapshot, name: string, schema?: string): SnapshotTable | undefined {
  const direct = snapshot.tables[name] ?? snapshot.tables[`${schema ?? defaultPostgresSchema}.${name}`];
  if (direct || schema !== undefined) return direct;
  return qualifiedNames(snapshot.tables).get(name);
}
