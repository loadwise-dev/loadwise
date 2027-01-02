import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { buildMysqlModel, buildPostgresModel } from '../../lib/performance/db/checks.js';
import { measureRoundTrip, snapshotTables, buildSnapshot, writeSnapshot } from '../../lib/performance/db/snapshot.js';
import type { SchemaSnapshot } from '../../lib/performance/types/db-snapshot.js';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';

function catalog() {
  return {
    tables: [
      {
        schema_name: 'public',
        table_name: 'orders',
        row_estimate: '2400000',
        size_bytes: '524288000',
        n_live_tup: '2400000',
      },
      { schema_name: 'public', table_name: 'fresh', row_estimate: '-1', size_bytes: '8192' },
    ],
    columns: [],
    indexes: [
      {
        schema_name: 'public',
        table_name: 'orders',
        index_name: 'orders_lower_email_idx',
        method: 'btree',
        is_unique: false,
        is_primary: false,
        backs_constraint: false,
        predicate: '(deleted_at IS NULL)',
        key_columns: [null, 'created_at'],
        key_definitions: ['lower(email)', 'created_at'],
        key_opclasses: ['text_ops', 'timestamptz_ops'],
        key_descending: [false, true],
        idx_scan: '4',
        size_bytes: '8192',
      },
    ],
    foreignKeys: [
      {
        schema_name: 'public',
        table_name: 'orders',
        constraint_name: 'orders_customer_id_fkey',
        columns: ['customer_id'],
        referenced_schema: 'public',
        referenced_table: 'customers',
        referenced_columns: ['id'],
      },
    ],
  };
}

test('the round trip is the median of timed probes after warm-up, labelled measured from the CLI host', async () => {
  let calls = 0;
  const clock = [0, 1.5, 10, 10.5, 20, 29];
  const result = await measureRoundTrip(
    async () => {
      calls += 1;
    },
    {
      runs: 3,
      warmups: 2,
      now: () => {
        const tick = clock.shift();
        assert.ok(tick !== undefined);
        return tick;
      },
    },
  );
  assert.equal(calls, 5);
  assert.deepEqual(result, { medianMs: 1.5, runs: 3, kind: 'measured', measuredFrom: 'cli-host' });
});

test('snapshot replacement preserves the prior file on failure and refuses linked destinations', (context) => {
  const directory = tempDirectory(context);
  const filename = path.join(directory, 'snapshot.json');
  const snapshot = buildSnapshot({ dialect: 'postgres', tables: {} });
  fs.writeFileSync(filename, 'previous');
  const rename = context.mock.method(fs, 'renameSync', () => {
    throw new Error('rename failed');
  });
  assert.throws(() => writeSnapshot(filename, snapshot), /rename failed/);
  rename.mock.restore();
  assert.equal(fs.readFileSync(filename, 'utf8'), 'previous');
  assert.deepEqual(fs.readdirSync(directory), ['snapshot.json']);
  writeSnapshot(filename, snapshot);
  assert.deepEqual(JSON.parse(fs.readFileSync(filename, 'utf8')), snapshot);
  const link = path.join(directory, 'link.json');
  if (process.platform === 'win32') fs.symlinkSync(tempDirectory(context), link, 'junction');
  else fs.symlinkSync(filename, link);
  assert.throws(() => writeSnapshot(link, snapshot), /symbolic link/);
});

test('MySQL snapshots distinguish full columns, truncated prefixes and unknown legacy widths', (context) => {
  const directory = tempDirectory(context, 'mysql-snapshot-');
  const table = { schema_name: 'shop', table_name: 'orders' };
  const index = { ...table, index_name: 'by_owner_code', index_type: 'BTREE', non_unique: 1 };
  const owner = { ...index, column_name: 'owner' };
  const code = { ...index, column_name: 'code', collation: 'D' };
  for (const legacy of [false, true]) {
    const filename = path.join(directory, legacy ? 'legacy.json' : 'current.json');
    const model = buildMysqlModel({
      tables: [table],
      indexes: legacy
        ? [owner, code]
        : [
            { ...owner, sub_part: null },
            { ...code, sub_part: '12' },
          ],
    });
    writeSnapshot(
      filename,
      buildSnapshot({ dialect: 'mysql', serverVersion: '8.0.36', tables: snapshotTables(model) }),
    );
    const loaded: SchemaSnapshot = JSON.parse(fs.readFileSync(filename, 'utf8'));
    assert.equal(loaded.version, 1);
    assert.deepEqual(
      loaded.tables['shop.orders'].indexes[0].keys,
      legacy
        ? [{ column: 'owner' }, { column: 'code', direction: 'desc' }]
        : [
            { column: 'owner', prefixLength: null },
            { column: 'code', prefixLength: 12, direction: 'desc' },
          ],
    );
  }
});

test('a snapshot written by db is accepted by --schema', (t) => {
  const directory = tempDirectory(t, 'bpc-db-snapshot-');
  const filename = path.join(directory, 'new', 'nested', 'snapshot.json');
  const snapshot = buildSnapshot({
    dialect: 'postgres',
    serverVersion: '18.7',
    roundTrip: { medianMs: 1.8, runs: 20, kind: 'measured', measuredFrom: 'cli-host' },
    statsAgeDays: 12.345,
    tables: snapshotTables(buildPostgresModel(catalog())),
    capturedAt: new Date('2026-11-18T09:30:00Z'),
  });
  writeSnapshot(filename, snapshot);
  fs.writeFileSync(path.join(directory, 'app.ts'), 'export {};\n');
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const scan = spawnSync(process.execPath, [bin, 'perf', 'app.ts', '--schema', filename], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.equal(scan.status, 0, scan.stderr);
  const loaded: SchemaSnapshot = JSON.parse(fs.readFileSync(filename, 'utf8'));
  assert.deepEqual(loaded, snapshot);
  assert.equal(loaded.version, 1);
  assert.equal(loaded.statsAgeDays, 12.3);
  assert.equal(loaded.capturedAt, '2026-11-18T09:30:00.000Z');
  assert.deepEqual(loaded.tables['public.orders'], {
    rowEstimate: 2_400_000,
    sizeBytes: 524_288_000,
    indexes: [
      {
        name: 'orders_lower_email_idx',
        keys: [
          { expression: 'lower(email)', opclass: 'text_ops' },
          { column: 'created_at', opclass: 'timestamptz_ops', direction: 'desc' },
        ],
        unique: false,
        primary: false,
        method: 'btree',
        predicate: '(deleted_at IS NULL)',
      },
    ],
    foreignKeys: [
      {
        name: 'orders_customer_id_fkey',
        columns: ['customer_id'],
        references: { table: 'public.customers', columns: ['id'] },
      },
    ],
  });
  // reltuples -1 with no live-tuple count: the size is unknown and simply left out.
  assert.deepEqual(loaded.tables['public.fresh'], { sizeBytes: 8192, indexes: [], foreignKeys: [] });
  assert.deepEqual(Object.keys(loaded), [
    'version',
    'dialect',
    'serverVersion',
    'capturedAt',
    'roundTrip',
    'statsAgeDays',
    'tables',
  ]);
});
