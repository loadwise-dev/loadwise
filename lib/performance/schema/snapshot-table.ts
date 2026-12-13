import type { SchemaSnapshot, SnapshotTable } from '../types/db-snapshot.js';

const defaultPostgresSchema = 'public';

// `perf db` keys a table by its qualifier: the PostgreSQL schema, or the database name on MySQL and
// MongoDB (`shop.orders`). A snapshot covers one database, so an unqualified name also matches the
// one key qualified by any schema; two schemas with the same table name stay ambiguous and match
// none. Hand-written snapshots may use the bare name.
export function snapshotTableEntry(snapshot: SchemaSnapshot, name: string, schema?: string): SnapshotTable | undefined {
  const direct = snapshot.tables[name] ?? snapshot.tables[`${schema ?? defaultPostgresSchema}.${name}`];
  if (direct || schema !== undefined) return direct;
  const suffix = '.' + name;
  const qualified = Object.keys(snapshot.tables).filter((key) => key.endsWith(suffix));
  return qualified.length === 1 ? snapshot.tables[qualified[0]] : undefined;
}
