import assert from 'node:assert/strict';
import test from 'node:test';
import { createGateway, GatewayRefusal } from '../../lib/performance/db/gateway.js';
import * as mysqlCatalog from '../../lib/performance/db/mysql-catalog.js';
import { buildMysqlModel, mysqlCatalogFindings } from '../../lib/performance/db/checks.js';
import { inspectMysql } from '../../lib/performance/db/cli-mysql.js';
import { DbUsageError } from '../../lib/performance/db/drivers.js';
import type { DbQuery, InspectContext } from '../../lib/performance/types/db-cli.js';
import type { MysqlForeignKeyRow } from '../../lib/performance/types/db-model.js';
import type { JsonValue } from '../../lib/performance/types/db-plan.js';
import type { RecordedResponse } from '../types/db-fake.js';
import { createRecordingAdapter, createSignals, unbalancedTransactions } from './db-fake-driver.js';

type JsonObject = { [key: string]: JsonValue };

function asJsonObject(value: JsonValue | undefined): JsonObject {
  assert.ok(typeof value === 'object' && value !== null && !Array.isArray(value), 'expected a JSON object');
  return value;
}

function setup(responses: Record<string, RecordedResponse> = {}) {
  const adapter = createRecordingAdapter({ engine: 'mysql', catalog: mysqlCatalog, responses });
  const signals = createSignals();
  return { adapter, signals, gateway: createGateway(adapter, { signals, exit: signals.exit, allowAnalyze: true }) };
}

function inspectContext(queries: DbQuery[] = []): InspectContext {
  return {
    options: { top: 20, runs: 5, ignore: new Set() },
    queries,
    notes: [],
    redact: (text) => String(text),
    stderr: () => {},
    measuredIndexNames: [],
    nextIndexName: () => 'unused',
  };
}

function rejectWith(message: string): RecordedResponse {
  return () => {
    throw new Error(message);
  };
}

function mysqlIndexRow(index_name: string, column_name: string, non_unique = 1) {
  return {
    schema_name: 'shop',
    table_name: 'orders',
    index_name,
    non_unique,
    column_name,
    index_type: 'BTREE',
    is_visible: 'YES',
    sub_part: null,
  };
}

test('MySQL sessions and units are read-only and rolled back', async () => {
  const { gateway, adapter } = setup({ tables: [{ table_name: 'orders' }] });
  await gateway.open();
  await gateway.catalog('tables');
  assert.deepEqual(
    adapter.sent.map(({ text }) => text),
    [
      'SET SESSION TRANSACTION READ ONLY',
      'SET SESSION max_execution_time = 5000',
      'START TRANSACTION READ ONLY',
      mysqlCatalog.statements.tables,
      'ROLLBACK',
    ],
  );
  assert.equal(unbalancedTransactions(adapter.sent), false);
});

test('MySQL EXPLAIN is one plain SELECT with FORMAT=JSON and never ANALYZE', async () => {
  const { gateway, adapter } = setup({ explain: [{ EXPLAIN: '{"query_block":{"cost_info":{"query_cost":"12.5"}}}' }] });
  const plan = await gateway.explain('SELECT * FROM orders WHERE customer_id = 7;');
  assert.ok(plan && !Array.isArray(plan));
  assert.equal(asJsonObject(asJsonObject(plan.query_block).cost_info).query_cost, '12.5');
  assert.ok(adapter.sent.some(({ text }) => text === 'EXPLAIN FORMAT=JSON SELECT * FROM orders WHERE customer_id = 7'));
  await gateway.explain('/* sample */ WITH x AS (SELECT 1) SELECT * FROM x');
  const before = adapter.sent.length;
  for (const sql of [
    'DELETE FROM orders',
    'SELECT 1; DROP TABLE orders',
    'SELECT 1 /*!50000 , SLEEP(10) */',
    'SELECT 1 /*M! , 2 */',
    'SELECT 1 /*m! , 2 */',
    "WITH x AS (SELECT ') SELECT') UPDATE orders SET state = 1",
    'WITH x AS (SELECT 1) DELETE FROM orders',
  ]) {
    await assert.rejects(gateway.explain(sql), GatewayRefusal, sql);
  }
  await assert.rejects(gateway.explain('SELECT 1', { analyze: true }), /never run on MySQL/);
  assert.equal(adapter.sent.length, before);
});

test('MySQL unused and redundant indexes from the sys schema skip unique and primary keys', () => {
  const model = buildMysqlModel({
    tables: [{ schema_name: 'school', table_name: 'lessons', row_estimate: '120000', size_bytes: '1000' }],
    indexes: [
      {
        schema_name: 'school',
        table_name: 'lessons',
        index_name: 'PRIMARY',
        non_unique: 0,
        column_name: 'id',
        index_type: 'BTREE',
        is_visible: 'YES',
      },
      {
        schema_name: 'school',
        table_name: 'lessons',
        index_name: 'slug_key',
        non_unique: 0,
        column_name: 'slug',
        index_type: 'BTREE',
        is_visible: 'YES',
      },
      {
        schema_name: 'school',
        table_name: 'lessons',
        index_name: 'user_idx',
        non_unique: 1,
        column_name: 'user_id',
        sub_part: null,
        index_type: 'BTREE',
        is_visible: 'YES',
      },
      {
        schema_name: 'school',
        table_name: 'lessons',
        index_name: 'user_updated_idx',
        non_unique: 1,
        column_name: 'user_id',
        sub_part: null,
        index_type: 'BTREE',
        is_visible: 'YES',
      },
      {
        schema_name: 'school',
        table_name: 'lessons',
        index_name: 'user_updated_idx',
        non_unique: 1,
        column_name: 'last_updated',
        sub_part: null,
        index_type: 'BTREE',
        is_visible: 'YES',
      },
      {
        schema_name: 'school',
        table_name: 'lessons',
        index_name: 'created_idx',
        non_unique: 1,
        column_name: 'created_at',
        index_type: 'BTREE',
        is_visible: 'YES',
      },
    ],
  });
  const findings = mysqlCatalogFindings(model, {
    uptimeDays: 40,
    unusedIndexes: [
      { schema_name: 'school', table_name: 'lessons', index_name: 'slug_key' },
      { schema_name: 'school', table_name: 'lessons', index_name: 'PRIMARY' },
      { schema_name: 'school', table_name: 'lessons', index_name: 'created_idx' },
      { schema_name: 'school', table_name: 'lessons', index_name: 'user_updated_idx' },
    ],
    redundantIndexes: [
      {
        schema_name: 'school',
        table_name: 'lessons',
        redundant_index_name: 'user_idx',
        redundant_index_columns: 'user_id',
        dominant_index_name: 'user_updated_idx',
        dominant_index_columns: 'user_id,last_updated',
      },
    ],
  });
  assert.deepEqual(
    findings.map((finding) => [finding.ruleId, finding.suggestion]),
    [
      ['db-unused-index', 'ALTER TABLE `lessons` DROP INDEX `created_idx`, ALGORITHM=INPLACE, LOCK=NONE;'],
      ['db-duplicate-index', 'ALTER TABLE `lessons` DROP INDEX `user_idx`, ALGORITHM=INPLACE, LOCK=NONE;'],
    ],
  );
  assert.match(
    findings[0].message,
    /0 reads \(measured by performance_schema\) in the 40 days since the server started/,
  );
  const [young] = mysqlCatalogFindings(model, {
    uptimeDays: 1,
    unusedIndexes: [{ schema_name: 'school', table_name: 'lessons', index_name: 'user_idx' }],
  });
  assert.ok(young.contextualReason);
  assert.match(young.contextualReason, /run for 1 day, less than 7 days/);
});

test('MySQL foreign keys are grouped by constraint in column order for the snapshot', () => {
  const row = (column_name: string, referenced_column: string): MysqlForeignKeyRow => ({
    schema_name: 'school',
    table_name: 'enrolments',
    constraint_name: 'enrolments_course_fk',
    column_name,
    referenced_schema: 'school',
    referenced_table: 'courses',
    referenced_column,
  });
  const model = buildMysqlModel({
    tables: [{ schema_name: 'school', table_name: 'enrolments', row_estimate: 10, size_bytes: 1 }],
    foreignKeys: [row('course_id', 'id'), row('term', 'term')],
  });
  assert.deepEqual(model.get('school.enrolments')?.foreignKeys, [
    {
      name: 'enrolments_course_fk',
      columns: ['course_id', 'term'],
      references: { table: 'school.courses', columns: ['id', 'term'] },
    },
  ]);
});

test('MySQL names a --queries statement it could not explain and reports each failed read once', async () => {
  const { gateway } = setup({
    serverInfo: [{ version: '8.0.36', database_name: 'shop' }],
    uptime: rejectWith('SELECT command denied to user'),
    unusedIndexes: rejectWith('SELECT command denied to user'),
    redundantIndexes: rejectWith('SELECT command denied to user'),
    topStatements: rejectWith("Unknown column 'QUERY_SAMPLE_TEXT'"),
    explain: rejectWith("Table 'shop.missing' doesn't exist"),
  });
  const context = inspectContext([{ sql: 'SELECT * FROM missing WHERE a = 1', file: 'q.sql', line: 3, column: 1 }]);
  const { findings } = await inspectMysql(gateway, context);
  assert.deepEqual(findings, []);
  assert.deepEqual(context.notes, [
    'performance_schema or the sys schema could not be read (SELECT command denied to user), so index usage is not reported.',
    "performance_schema statement digests could not be read (Unknown column 'QUERY_SAMPLE_TEXT'), so slow statements are not listed.",
    "q.sql:3 could not be explained (Table 'shop.missing' doesn't exist).",
  ]);
});

test('MySQL counts sampled top statements it could not explain without printing them', async () => {
  const { gateway } = setup({
    serverInfo: [{ version: '8.0.36', database_name: 'shop' }],
    topStatements: [
      {
        digest_text: 'SELECT * FROM `orders` WHERE `id` = ?',
        sample_text: '/* query sample */ SELECT * FROM orders WHERE id = 7',
        calls: 3,
        mean_ms: 2,
      },
    ],
    explain: rejectWith('Lost connection'),
  });
  const context = inspectContext();
  await inspectMysql(gateway, context);
  assert.deepEqual(context.notes, ['1 statement(s) from performance_schema could not be explained and were skipped.']);
});

test('MySQL before 8.0.13 and MariaDB are refused with the version they report', async () => {
  for (const version of ['5.7.44-log', '8.0.12', '10.11.6-MariaDB']) {
    const { gateway, adapter } = setup({ serverInfo: [{ version, database_name: 'shop' }] });
    await assert.rejects(
      inspectMysql(gateway, inspectContext()),
      (error: unknown) =>
        error instanceof DbUsageError &&
        error.message === `perf db needs MySQL 8.0.13 or newer; this server reports version ${version}.`,
      version,
    );
    assert.ok(!adapter.sent.some(({ text }) => text.includes('max_execution_time')), version);
    assert.ok(!adapter.sent.some(({ text }) => text === mysqlCatalog.statements.indexes), version);
  }
  const { gateway } = setup({ serverInfo: [{ version: '8.0.13', database_name: 'shop' }] });
  assert.equal((await inspectMysql(gateway, inspectContext())).serverVersion, '8.0.13');
});

test('MySQL groups interleaved catalog rows by table and name in column order', () => {
  const tables = ['shop', 'archive'].map((schema_name) => ({
    schema_name,
    table_name: 'orders',
    row_estimate: 1,
    size_bytes: 1,
  }));
  const indexes = [
    mysqlIndexRow('customer', 'user_id'),
    { ...mysqlIndexRow('customer', 'owner_id'), schema_name: 'archive' },
    mysqlIndexRow('customer', 'team_id'),
  ];
  const foreignKeys = indexes.map(({ schema_name, table_name, index_name, column_name }) => ({
    schema_name,
    table_name,
    constraint_name: index_name,
    column_name,
    referenced_schema: schema_name,
    referenced_table: 'users',
    referenced_column: column_name,
  }));
  const model = buildMysqlModel({ tables, indexes, foreignKeys });
  assert.equal(model.size, tables.length);
  for (const table of model.values()) {
    const columns = table.schema === 'shop' ? ['user_id', 'team_id'] : ['owner_id'];
    assert.deepEqual(
      table.indexes.map((index) => index.keys),
      [columns.map((column) => ({ column, prefixLength: null }))],
    );
    assert.deepEqual(
      table.foreignKeys.map((key) => key.columns),
      [columns],
    );
  }
});

test('MySQL keeps an unused index that is the only one behind a foreign key', () => {
  const tables = [{ schema_name: 'shop', table_name: 'orders', row_estimate: 500_000, size_bytes: 1 }];
  const foreignKeys: MysqlForeignKeyRow[] = [
    {
      schema_name: 'shop',
      table_name: 'orders',
      constraint_name: 'fk_orders_user',
      column_name: 'user_id',
      referenced_schema: 'shop',
      referenced_table: 'users',
      referenced_column: 'id',
    },
  ];
  const unusedIndexes = [{ schema_name: 'shop', table_name: 'orders', index_name: 'fk_orders_user' }];
  const composite = buildMysqlModel({
    tables,
    foreignKeys: [...foreignKeys, { ...foreignKeys[0], column_name: 'team_id', referenced_column: 'team_id' }],
    indexes: [
      mysqlIndexRow('fk_orders_user', 'user_id'),
      mysqlIndexRow('fk_orders_user', 'team_id'),
      mysqlIndexRow('reversed', 'team_id'),
      mysqlIndexRow('reversed', 'user_id'),
    ],
  });
  assert.deepEqual(mysqlCatalogFindings(composite, { uptimeDays: 30, unusedIndexes }), []);
  const alone = buildMysqlModel({ tables, foreignKeys, indexes: [mysqlIndexRow('fk_orders_user', 'user_id')] });
  assert.deepEqual(mysqlCatalogFindings(alone, { uptimeDays: 30, unusedIndexes }), []);
  const covered = buildMysqlModel({
    tables,
    foreignKeys,
    indexes: [
      mysqlIndexRow('fk_orders_user', 'user_id'),
      mysqlIndexRow('user_created_idx', 'user_id'),
      mysqlIndexRow('user_created_idx', 'created_at'),
    ],
  });
  assert.deepEqual(
    mysqlCatalogFindings(covered, { uptimeDays: 30, unusedIndexes }).map((finding) => finding.suggestion),
    ['ALTER TABLE `orders` DROP INDEX `fk_orders_user`, ALGORITHM=INPLACE, LOCK=NONE;'],
  );
});

test('MySQL needs verified visibility before recommending an index drop or its replacement', () => {
  assert.match(mysqlCatalog.statements.indexes, /IS_VISIBLE AS is_visible/i);
  const table = { schema_name: 'shop', table_name: 'orders' };
  const redundantIndexes = [
    {
      ...table,
      redundant_index_name: 'by_owner',
      redundant_index_columns: 'owner',
      dominant_index_name: 'wide',
      dominant_index_columns: 'owner,status',
    },
  ];
  for (const is_visible of ['YES', 'NO', undefined, null, 'invalid']) {
    const model = buildMysqlModel({
      tables: [table],
      indexes: [
        mysqlIndexRow('by_owner', 'owner'),
        mysqlIndexRow('wide', 'owner'),
        { ...mysqlIndexRow('wide', 'status'), is_visible },
      ],
    });
    const unusedIndexes = [{ ...table, index_name: 'wide' }];
    const findings = mysqlCatalogFindings(model, { redundantIndexes, unusedIndexes, uptimeDays: 30 });
    assert.deepEqual(
      findings.map((finding) => finding.suggestion),
      is_visible === 'YES' ? ['ALTER TABLE `orders` DROP INDEX `by_owner`, ALGORITHM=INPLACE, LOCK=NONE;'] : [],
    );
  }
});

test('MySQL counts only complete key parts as replacement columns', () => {
  assert.match(mysqlCatalog.statements.indexes, /SUB_PART AS sub_part/i);
  const table = { schema_name: 'shop', table_name: 'orders' };
  const tables = [table];
  const foreignKeys = [
    {
      ...table,
      constraint_name: 'fk_code',
      column_name: 'code',
      referenced_schema: 'shop',
      referenced_table: 'products',
      referenced_column: 'code',
    },
  ];
  const unusedIndexes = [{ ...table, index_name: 'by_code' }];
  const redundantIndexes = [
    {
      ...table,
      redundant_index_name: 'by_code',
      redundant_index_columns: 'code',
      dominant_index_name: 'wide',
      dominant_index_columns: 'code,status',
    },
  ];
  for (const [sub_part, width] of [
    [null, null],
    [8, 8],
    ['8', 8],
    [undefined, undefined],
    ['invalid', undefined],
  ] as const) {
    const indexes = [
      mysqlIndexRow('by_code', 'code'),
      { ...mysqlIndexRow('wide', 'code'), sub_part },
      { ...mysqlIndexRow('wide', 'status'), sub_part: 4 },
    ];
    const model = buildMysqlModel({ tables, indexes, foreignKeys });
    assert.equal(model.get('shop.orders')?.indexes[1]?.keys[0]?.prefixLength, width);
    const expected =
      sub_part === null ? ['ALTER TABLE `orders` DROP INDEX `by_code`, ALGORITHM=INPLACE, LOCK=NONE;'] : [];
    assert.deepEqual(
      mysqlCatalogFindings(model, { unusedIndexes }).map((finding) => finding.suggestion),
      expected,
    );
    const withoutConstraint = buildMysqlModel({ tables, indexes });
    assert.deepEqual(
      mysqlCatalogFindings(withoutConstraint, { redundantIndexes }).map((finding) => finding.suggestion),
      expected,
    );
  }
});

test('MySQL retains one ordered foreign key prefix across unused and redundant drops', () => {
  const table = { schema_name: 'shop', table_name: 'orders' };
  const tables = [{ ...table, row_estimate: 500_000, size_bytes: 1 }];
  const columns = ['user_id', 'team_id'];
  const foreignKeys = columns.map((column_name) => ({
    ...table,
    constraint_name: 'fk_membership',
    column_name,
    referenced_schema: 'shop',
    referenced_table: 'memberships',
    referenced_column: column_name,
  }));
  const indexes = [
    ...columns.map((column) => mysqlIndexRow('membership', column)),
    ...columns.map((column) => mysqlIndexRow('membership_date', column)),
    mysqlIndexRow('membership_date', 'created_at'),
    mysqlIndexRow('reversed', 'team_id'),
    mysqlIndexRow('reversed', 'user_id'),
  ];
  const model = buildMysqlModel({ tables, foreignKeys, indexes });
  const short = { ...table, index_name: 'membership' };
  const wide = { ...table, index_name: 'membership_date' };
  const dropShort = 'ALTER TABLE `orders` DROP INDEX `membership`, ALGORITHM=INPLACE, LOCK=NONE;';
  const dropWide = 'ALTER TABLE `orders` DROP INDEX `membership_date`, ALGORITHM=INPLACE, LOCK=NONE;';

  const catalogOrders = [
    [short, wide],
    [wide, short],
  ];
  for (const unusedIndexes of catalogOrders) {
    const findings = mysqlCatalogFindings(model, { uptimeDays: 30, unusedIndexes });
    assert.deepEqual(
      findings.map((finding) => finding.suggestion),
      [dropShort],
    );
  }

  const mixed = {
    uptimeDays: 30,
    unusedIndexes: [wide],
    redundantIndexes: [
      {
        ...table,
        redundant_index_name: short.index_name,
        redundant_index_columns: 'user_id,team_id',
        dominant_index_name: wide.index_name,
        dominant_index_columns: 'user_id,team_id,created_at',
      },
    ],
  };
  const suggestions = (schema: typeof model) =>
    mysqlCatalogFindings(schema, mixed).map((finding) => finding.suggestion);
  assert.deepEqual(suggestions(model), [dropShort]);

  const primary = columns.map((column) => mysqlIndexRow('PRIMARY', column, 0));
  const covered = buildMysqlModel({ tables, foreignKeys, indexes: [...indexes, ...primary] });
  assert.deepEqual(suggestions(covered), [dropWide, dropShort]);
  assert.match(mysqlCatalogFindings(covered, mixed)[1].message, /covered by `PRIMARY`/);

  for (const order of catalogOrders) {
    const tied = buildMysqlModel({
      tables,
      foreignKeys,
      indexes: order.flatMap(({ index_name }) => columns.map((column) => mysqlIndexRow(index_name, column))),
    });
    const findings = mysqlCatalogFindings(tied, { uptimeDays: 30, unusedIndexes: order });
    assert.deepEqual(
      findings.map((finding) => finding.suggestion),
      [dropWide],
    );
  }
});
