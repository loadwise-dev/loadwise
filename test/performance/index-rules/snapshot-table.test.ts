import assert from 'node:assert/strict';
import test from 'node:test';
import { asSnapshot } from '../../types/partial-snapshot.js';
import { buildMysqlModel } from '../../../lib/performance/db/checks.js';
import { snapshotTables } from '../../../lib/performance/db/snapshot.js';
import { useSnapshot } from '../../../lib/performance/schema/context.js';
import { createTable } from '../../../lib/performance/schema/model.js';
import { snapshotTableEntry } from '../../../lib/performance/schema/snapshot-table.js';
import { describe } from '../../../lib/performance/index-rules/index-rules-table.js';
import type { SnapshotTables } from '../../../lib/performance/types/db-snapshot.js';

function rowsWith(dialect: string, tables: SnapshotTables, table = 'orders'): number | undefined {
  try {
    useSnapshot(asSnapshot({ version: 1, dialect, tables }));
    return describe(createTable({ name: table, dialect })).rows;
  } finally {
    useSnapshot(undefined);
  }
}

test('snapshot lookup accepts only own table names, including names shared with Object.prototype', () => {
  const inherited = asSnapshot({ tables: {} });
  Object.setPrototypeOf(inherited.tables, { 'public.orders': {}, 'sales.orders': {} });
  for (const name of ['constructor', 'toString', '__proto__', 'orders'])
    assert.equal(snapshotTableEntry(inherited, name), undefined);
  assert.equal(snapshotTableEntry(inherited, 'orders', 'sales'), undefined);

  const entry = { rowEstimate: 42, indexes: [], foreignKeys: [] };
  const explicit = asSnapshot({ tables: { constructor: entry, 'public.toString': entry, 'shop.__proto__': entry } });
  for (const name of ['constructor', 'toString', '__proto__']) assert.equal(snapshotTableEntry(explicit, name), entry);
});

test('a MySQL snapshot keyed by database name matches the table', () => {
  const model = buildMysqlModel({
    tables: [{ schema_name: 'shop', table_name: 'orders', row_estimate: 2_400_000, size_bytes: 1024 }],
  });
  assert.equal(rowsWith('mysql', snapshotTables(model)), 2_400_000);
});

test('a MongoDB snapshot keyed by database name matches the collection', () => {
  assert.equal(rowsWith('mongo', { 'shop.orders': { rowEstimate: 900, indexes: [], foreignKeys: [] } }), 900);
  const tables = { 'shop.orders.open': { rowEstimate: 12, indexes: [], foreignKeys: [] } };
  assert.equal(rowsWith('mongo', tables, 'orders.open'), 12);
  assert.equal(rowsWith('mongo', tables, 'open'), undefined);
  const withOpen = { ...tables, 'shop.open': { rowEstimate: 7, indexes: [], foreignKeys: [] } };
  assert.equal(rowsWith('mongo', withOpen, 'open'), 7);
});

test('a new scan rebuilds qualified names even when the caller reuses a snapshot', () => {
  const snapshot = asSnapshot({ version: 1, dialect: 'postgres', tables: { 'sales.orders': { rowEstimate: 9 } } });
  const table = createTable({ name: 'orders', dialect: 'postgres' });
  try {
    useSnapshot(snapshot);
    assert.equal(describe(table).rows, 9);
    snapshot.tables['audit.orders'] = { rowEstimate: 7, indexes: [], foreignKeys: [] };
    useSnapshot(snapshot);
    assert.equal(describe(table).rows, undefined);
  } finally {
    useSnapshot(undefined);
  }
});

test('a PostgreSQL table outside public matches when no other schema has the name', () => {
  const entry = (rowEstimate: number) => ({ rowEstimate, indexes: [], foreignKeys: [] });
  assert.equal(rowsWith('postgres', { 'sales.orders': entry(50_000) }), 50_000);
  assert.equal(rowsWith('postgres', { 'sales.orders': entry(50_000), 'public.orders': entry(7) }), 7);
  assert.equal(
    rowsWith('postgres', { 'sales.orders': entry(50_000), 'audit.orders': entry(7) }),
    undefined,
    'two schemas with the same table name are ambiguous',
  );
  assert.equal(rowsWith('postgres', { 'sales.customer_orders': entry(50_000) }), undefined);
  assert.equal(
    rowsWith('postgres', { 'sales.orders': entry(1), 'audit.orders': entry(2), 'raw.orders': entry(3) }),
    undefined,
  );
});
