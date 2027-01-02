import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { DatabaseSync } from 'node:sqlite';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { run } from '../../lib/performance/db/cli.js';
import { MAX_EVIDENCE_BYTES } from '../../lib/performance/evidence/read-evidence-file.js';
import { DbUsageError } from '../../lib/performance/db/drivers.js';
import * as mysqlCatalog from '../../lib/performance/db/mysql-catalog.js';
import { indexDefinition, measureControl } from '../../lib/performance/db/pg-catalog.js';
import { createIndexNamer } from '../../lib/performance/db/measure.js';
import type { connect as connectToDatabase } from '../../lib/performance/db/drivers.js';
import type { DbDriver, PgClient } from '../../lib/performance/types/db-connection.js';
import type { DbFinding } from '../../lib/performance/types/db-model.js';
import type { Finding } from '../../lib/shared/types.js';
import type { RecordedResponse } from '../types/db-fake.js';
import type { SchemaSnapshot } from '../../lib/performance/types/db-snapshot.js';
import {
  createRecordingAdapter,
  createSignals,
  disallowedPostgresStatements,
  unbalancedTransactions,
} from './db-fake-driver.js';

const sentinel = { user: 'sentinel_user_9f2', password: 'sentinel_pw_7Kq', host: 'sentinel-host-4d1.internal.example' };
const sentinelUrl = `postgres://${sentinel.user}:${sentinel.password}@${sentinel.host}:5999/shop`;
const discreteEnv = {
  DB_HOST: sentinel.host,
  DB_PORT: '5432',
  DB_USER: sentinel.user,
  DB_PASSWORD: sentinel.password,
  DB_NAME: 'shop',
};

interface ServerInfoRow {
  version_num: number;
  version: string;
  database_name: string;
  in_recovery: boolean;
}

interface RunDbOptions {
  env?: Record<string, string | undefined>;
  responses?: Record<string, RecordedResponse>;
  connect?: typeof connectToDatabase;
  adapterEngine?: 'postgres' | 'mysql';
  cwd?: string;
}

interface MeasureRefusalCase {
  argv: string[];
  env?: Record<string, string | undefined>;
  pattern: RegExp;
}

// The fake `connect` never asks the driver for a client; this stands in for the loaded project
// driver.
class UnusedPgClient implements PgClient {
  on(): this {
    return this;
  }
  async connect(): Promise<void> {}
  async query<Row>(): Promise<{ rows: Row[] }> {
    return { rows: [] };
  }
  async end(): Promise<void> {}
}
const unusedDriver: DbDriver = { Client: UnusedPgClient };

function temporaryDirectory(t: TestContext): string {
  const directory = tempDirectory(t, 'bpc-db-cli-');
  return directory;
}

const seqScan = [
  {
    Plan: { 'Node Type': 'Seq Scan', 'Relation Name': 'orders', Filter: '(customer_id = $1)', 'Total Cost': 48_210.5 },
  },
];
const indexScan = [
  { Plan: { 'Node Type': 'Index Scan', 'Index Name': '<16401>btree_orders_customer_id', 'Total Cost': 8.44 } },
];

test('SQLite explains local SELECTs read-only and flags only the proven large unindexed scan', async (context) => {
  const root = temporaryDirectory(context);
  const filename = path.join(root, 'sample.sqlite');
  const queries = path.join(root, 'queries.sql');
  const database = new DatabaseSync(filename);
  database.exec(`
    CREATE TABLE orders(id INTEGER PRIMARY KEY, value TEXT);
    CREATE TABLE small(value TEXT);
    WITH RECURSIVE numbers(i) AS (VALUES(1) UNION ALL SELECT i + 1 FROM numbers WHERE i < 2000)
    INSERT INTO orders SELECT i, 'item' FROM numbers;
    INSERT INTO small VALUES ('ok');
  `);
  database.close();
  fs.writeFileSync(
    queries,
    [
      'SELECT * FROM orders WHERE id = 2;',
      "SELECT * FROM orders WHERE value = 'none;';",
      'SELECT * FROM small;',
      'DELETE FROM orders;',
      'SELECT * FROM small AS orders WHERE value = NULL;',
      "SELECT * FROM ORDERS WHERE value = 'none';",
      'SELECT * FROM orders WHERE id = 2 UNION ALL SELECT rowid, value FROM small AS orders;',
      'CREATE TEMP /* trigger test */ TRIGGER audit AFTER INSERT ON small BEGIN',
      '  SELECT CASE WHEN 1 THEN 2 END;',
      "  SELECT * FROM orders WHERE value = 'none';",
      'END;',
      "SELECT * FROM orders WHERE value = 'none';",
      '/* query */ WITH records AS (SELECT * FROM orders) SELECT * FROM records;',
      'WITH records AS (SELECT 1) DELETE FROM orders;',
      'SELECT count(*) FROM "orders" WHERE value = 5;',
      'WITH records AS (SELECT 1) SELECT DISTINCT value FROM [orders] WHERE value = 5;',
    ].join('\n'),
  );
  const bytes = fs.readFileSync(filename);
  const output: string[] = [];
  const errors: string[] = [];
  const code = await run(['--engine', 'sqlite', '--sqlite-file', filename, '--queries', queries, '--json'], {
    stdout: (line) => output.push(line),
    stderr: (line) => errors.push(line),
    loadDriver: () => {
      throw new Error('SQLite must not load a project driver');
    },
  });
  assert.equal(code, 1, errors.join('\n'));
  const report = JSON.parse(output.join(''));
  assert.equal(report.engine, 'sqlite');
  assert.deepEqual(
    report.findings.map(({ ruleId, line, column }: DbFinding) => [ruleId, line, column]),
    [
      ['db-sqlite-large-scan', 2, 1],
      ['db-sqlite-large-scan', 6, 1],
      ['db-sqlite-large-scan', 12, 1],
      ['db-sqlite-large-scan', 15, 1],
      ['db-sqlite-large-scan', 16, 1],
    ],
  );
  assert.match(report.findings[1].message, /scan of orders with/);
  assert.match(report.plans[0].details[0], /SEARCH.*PRIMARY KEY/);
  assert.match(report.plans[1].details[0], /SCAN.*orders/);
  assert.ok(report.plans[5].details.some((detail: string) => /SCAN.*orders/.test(detail)));
  assert.match(report.notes.join('\n'), /:4.*not a SELECT/);
  assert.match(report.notes.join('\n'), /:8.*not a SELECT/);
  assert.equal(report.plans.at(-3).line, 13);
  assert.match(report.notes.join('\n'), /:14.*not a SELECT/);
  assert.deepEqual(fs.readFileSync(filename), bytes);
});

test('SQLite reports a file that is not a database as a usage error', async (context) => {
  const root = temporaryDirectory(context);
  const filename = path.join(root, 'notes.sqlite');
  const queries = path.join(root, 'queries.sql');
  fs.writeFileSync(filename, 'plain text, not a SQLite database\n'.repeat(64));
  fs.writeFileSync(queries, 'SELECT 1;\n');
  const errors: string[] = [];
  const code = await run(['--engine', 'sqlite', '--sqlite-file', filename, '--queries', queries], {
    stdout: () => {},
    stderr: (line) => errors.push(line),
  });
  assert.equal(code, 2);
  assert.deepEqual(errors, ['Could not read the SQLite database file. Check that it is a readable SQLite database.']);
});

test('SQLite reports a large scan whose plan also sorts, and a missing --queries file as a usage error', async (context) => {
  const root = temporaryDirectory(context);
  const filename = path.join(root, 'sample.sqlite');
  const queries = path.join(root, 'queries.sql');
  const database = new DatabaseSync(filename);
  database.exec(`
    CREATE TABLE orders(id INTEGER PRIMARY KEY, status TEXT, created_at TEXT);
    WITH RECURSIVE numbers(i) AS (VALUES(1) UNION ALL SELECT i + 1 FROM numbers WHERE i < 1500)
    INSERT INTO orders SELECT i, 'open', 'today' FROM numbers;
  `);
  database.close();
  fs.writeFileSync(
    queries,
    [
      "SELECT id FROM orders WHERE status = 'open' ORDER BY created_at;",
      "SELECT id FROM main.orders WHERE status = 'open';",
      "SELECT id FROM [MAIN].[ORDERS] WHERE status = 'open';",
      "SELECT id FROM main.orders AS orders WHERE status = 'open';",
      'SELECT id FROM main.orders WHERE id = 2;',
    ].join('\n'),
  );
  const output: string[] = [];
  const argv = ['--engine', 'sqlite', '--sqlite-file', filename, '--queries', queries, '--json'];
  const code = await run(argv, { stdout: (line) => output.push(line), stderr: () => {} });
  assert.equal(code, 1);
  const report = JSON.parse(output.join(''));
  assert.ok(report.plans[0].details.some((detail: string) => /USE TEMP B-TREE FOR ORDER BY/.test(detail)));
  assert.match(report.plans[1].details[0], /^SCAN main\.orders$/i);
  assert.deepEqual(
    report.findings.map(({ ruleId, line }: DbFinding) => [ruleId, line]),
    [
      ['db-sqlite-large-scan', 1],
      ['db-sqlite-large-scan', 2],
      ['db-sqlite-large-scan', 3],
    ],
  );
  const errors: string[] = [];
  const missing = ['--engine', 'sqlite', '--sqlite-file', filename, '--queries', path.join(root, 'missing.sql')];
  assert.equal(await run(missing, { stdout: () => {}, stderr: (line) => errors.push(line) }), 2);
  assert.deepEqual(errors, ['Could not read the --queries file.']);
});

test('SQLite rejects non-files and oversized --queries inputs before opening the database', async (context) => {
  const root = tempDirectory(context);
  const filename = path.join(root, 'sample.sqlite');
  const oversized = path.join(root, 'oversized.sql');
  fs.writeFileSync(filename, '');
  fs.writeFileSync(oversized, '');
  fs.truncateSync(oversized, MAX_EVIDENCE_BYTES + 1);
  for (const queries of [root, oversized]) {
    const errors: string[] = [];
    const code = await run(['--engine', 'sqlite', '--sqlite-file', filename, '--queries', queries], {
      stdout: () => {},
      stderr: (line) => errors.push(line),
    });
    assert.equal(code, 2);
    assert.match(errors.join('\n'), /--queries file/);
  }
});

test('--analyze without --queries is a usage error before connecting', async () => {
  const { code, stderr, connected } = await runDb(['--analyze']);
  assert.equal(code, 2);
  assert.equal(stderr, '--analyze needs --queries with concrete SELECTs.');
  assert.equal(connected(), 0);
});

function postgresResponses({
  serverInfo = {},
  extensions = ['pg_stat_statements', 'hypopg', 'plpgsql'],
}: { serverInfo?: Partial<ServerInfoRow>; extensions?: string[] } = {}): Record<string, RecordedResponse> {
  let hypothetical = false;
  return {
    serverInfo: [{ version_num: 180007, version: '18.7', database_name: 'shop', in_recovery: false, ...serverInfo }],
    extensions: extensions.map((name) => ({ name })),
    statsAge: [{ stats_age_days: '30.5' }],
    tables: [
      {
        schema_name: 'public',
        table_name: 'orders',
        row_estimate: '2400000',
        size_bytes: '9000000',
        seq_scan: '5',
        seq_tup_read: '9',
        idx_scan: '900',
        n_live_tup: '2400000',
      },
      { schema_name: 'public', table_name: 'customers', row_estimate: '300', size_bytes: '8192', n_live_tup: '300' },
    ],
    columns: ['id', 'customer_id', 'status'].map((column_name) => ({
      schema_name: 'public',
      table_name: 'orders',
      column_name,
    })),
    indexes: [
      {
        schema_name: 'public',
        table_name: 'orders',
        index_name: 'orders_pkey',
        method: 'btree',
        is_unique: true,
        is_primary: true,
        backs_constraint: true,
        predicate: null,
        key_columns: ['id'],
        key_definitions: ['id'],
        key_opclasses: ['int4_ops'],
        key_descending: [false],
        idx_scan: '900',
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
    topStatements: [
      {
        query_id: '1',
        query: 'SELECT * FROM orders WHERE customer_id = $1',
        calls: '1204',
        total_exec_time: 49_000,
        mean_exec_time: 40.7,
      },
      {
        query_id: '2',
        query: `ALTER USER ${sentinel.user} PASSWORD 'x'`,
        calls: '1',
        total_exec_time: 1,
        mean_exec_time: 1,
      },
    ],
    hypopgCreateIndex: () => {
      hypothetical = true;
      return [{ indexrelid: 16401, indexname: '<16401>btree_orders_customer_id' }];
    },
    hypopgReset: () => {
      hypothetical = false;
      return [{}];
    },
    explain: () => [{ 'QUERY PLAN': hypothetical ? indexScan : seqScan }],
    roundTrip: [{ '?column?': 1 }],
    indexesNamed: [{ remaining: 0 }],
  };
}

async function runDb(
  argv: string[],
  {
    env = { DATABASE_URL: sentinelUrl },
    responses = postgresResponses(),
    connect,
    adapterEngine = 'postgres',
    cwd,
  }: RunDbOptions = {},
) {
  const stdout: string[] = [];
  const stderr: string[] = [];
  const signals = createSignals();
  const adapter = createRecordingAdapter({
    engine: adapterEngine,
    catalog: adapterEngine === 'mysql' ? mysqlCatalog : undefined,
    responses,
  });
  let connected = 0;
  const code = await run(argv, {
    env,
    cwd: cwd ?? process.cwd(),
    stdout: (line: string) => stdout.push(line),
    stderr: (line: string) => stderr.push(line),
    loadDriver: () => unusedDriver,
    connect:
      connect ??
      (async () => {
        connected += 1;
        return adapter;
      }),
    signals,
    exit: signals.exit,
  });
  return { code, stdout: stdout.join('\n'), stderr: stderr.join('\n'), adapter, connected: () => connected };
}

function assertNoSentinels(...texts: string[]): void {
  for (const text of texts) {
    for (const secret of [sentinel.user, sentinel.password, sentinel.host, sentinelUrl, 'internal.example']) {
      assert.ok(!text.includes(secret), `output leaked ${secret}:\n${text}`);
    }
  }
}

test('--help prints usage and exits 0', async () => {
  const { code, stdout } = await runDb(['--help']);
  assert.equal(code, 0);
  assert.match(stdout, /^Usage: loadwise perf db/);
});

test('MySQL still explains a concrete query through its catalog driver', async (context) => {
  const root = temporaryDirectory(context);
  const queries = path.join(root, 'mysql.sql');
  fs.writeFileSync(
    queries,
    'SELECT id FROM orders WHERE customer_id = 7;\n/* query */ WITH x AS (SELECT 1) SELECT * FROM x;',
  );
  const adapter = createRecordingAdapter({
    engine: 'mysql',
    catalog: mysqlCatalog,
    responses: {
      serverInfo: [{ version: '8.4.0', database_name: 'shop' }],
      tables: [{ schema_name: 'shop', table_name: 'orders', row_estimate: 200_000, size_bytes: 1_000_000 }],
      explain: [
        {
          EXPLAIN: JSON.stringify({
            query_block: {
              table: {
                table_name: 'orders',
                access_type: 'ALL',
                attached_condition: 'orders.customer_id = 7',
                rows_examined_per_scan: 200_000,
              },
            },
          }),
        },
      ],
    },
  });
  const result = await runDb(['--engine', 'mysql', '--queries', queries, '--json'], {
    env: { DATABASE_URL: 'mysql://example:example@localhost/shop' },
    connect: async () => adapter,
  });
  assert.equal(result.code, 1, result.stderr);
  assert.ok(adapter.sent.some(({ text }) => text.startsWith('EXPLAIN FORMAT=JSON SELECT')));
  assert.ok(adapter.sent.some(({ text }) => text.startsWith('EXPLAIN FORMAT=JSON WITH')));
  assert.equal(JSON.parse(result.stdout).findings[0].ruleId, 'db-slow-query-plan');
});

test('missing Go catalog checker stops PostgreSQL and MySQL before connecting', async (context) => {
  const previous = process.env.LOADWISE_ENGINE_BINARY;
  context.after(() => {
    if (previous === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previous;
  });
  process.env.LOADWISE_ENGINE_BINARY = path.join(temporaryDirectory(context), 'missing-engine');
  for (const engine of ['postgres', 'mysql']) {
    const env = { ...discreteEnv, DB_PORT: engine === 'postgres' ? '5432' : '3306' };
    const result = await runDb(['--engine', engine], { env });
    assert.equal(result.code, 2);
    assert.equal(result.connected(), 0);
    assert.match(result.stderr, /needs the Go engine binary at .*missing-engine/);
    assertNoSentinels(result.stderr);
  }
});

test('DB text and JSON redact credentials echoed in server versions and findings', async () => {
  for (const argv of [[], ['--json']]) {
    const result = await runDb(argv, {
      env: { DATABASE_URL: sentinelUrl.replace(sentinel.password, 'orders') },
      responses: postgresResponses({ serverInfo: { version: '18.7 ' + sentinel.host } }),
    });
    assert.equal(result.code, 1, result.stderr);
    assertNoSentinels(result.stdout);
    assert.doesNotMatch(result.stdout, /orders/i);
    assert.match(result.stdout, /18\.7 \[redacted\]/);
    if (argv.length) assert.ok(JSON.parse(result.stdout).findings.length > 0);
  }
});

test('DB text reports sanitize catalog metadata and JSON preserves it', async () => {
  const version = '18.7\u007f test';
  const responses = postgresResponses({ serverInfo: { version } });
  const text = await runDb([], { responses });
  assert.equal(text.code, 1, text.stderr);
  assert.ok(text.stdout.includes('18.7\uFFFD test'));
  const json = await runDb(['--json'], { responses: postgresResponses({ serverInfo: { version } }) });
  assert.equal(JSON.parse(json.stdout).serverVersion, version);
});

test('a URL passed as an argument or option is refused without echoing it', async () => {
  for (const argv of [[sentinelUrl], [`--url=${sentinelUrl}`], ['--top', sentinelUrl], ['--engine', sentinelUrl]]) {
    const { code, stdout, stderr, connected } = await runDb(argv);
    assert.equal(code, 2, argv.join(' '));
    assert.equal(connected(), 0);
    assertNoSentinels(stdout, stderr);
  }
  assert.match((await runDb([sentinelUrl])).stderr, /pass the variable name: --url-env NAME/);
});

test('a full PostgreSQL run reports catalog and HypoPG-validated plan findings with Impact lines', async (t) => {
  const directory = temporaryDirectory(t);
  const snapshotFile = path.join(directory, 'snapshot.json');
  const { code, stdout, stderr, adapter } = await runDb(['--schema-snapshot', snapshotFile]);
  assert.equal(code, 1, stderr);
  assert.match(
    stdout,
    /^db:public\.orders \[db-unindexed-foreign-key #[0-9a-f]{12}\] Foreign key `orders_customer_id_fkey`/m,
  );
  assert.match(
    stdout,
    /^db:public\.orders \[db-missing-index #[0-9a-f]{12}\] `SELECT \* FROM orders WHERE customer_id = \$1` \(1,204 calls, mean 41 ms measured by pg_stat_statements\)/m,
  );
  assert.match(
    stdout,
    /^ {2}Impact: ~48,211 planner cost estimated -> ~8 planner cost estimated; method: HypoPG hypothetical index, planner cost estimate\.$/m,
  );
  assert.match(
    stdout,
    /^postgres 18\.7: 2 finding\(s\)\. Round trip [\d.]+ ms measured from this host \(median of 20\)/m,
  );
  assert.ok(!stdout.includes('ALTER USER'));
  assertNoSentinels(stdout, stderr, fs.readFileSync(snapshotFile, 'utf8'));
  // 4.2 (a), (c), (d) over everything the run sent.
  assert.deepEqual(await disallowedPostgresStatements(adapter.sent), []);
  assert.ok(adapter.sent.every(({ text }) => !/ANALYZE/.test(text)));
  assert.equal(unbalancedTransactions(adapter.sent), false);
  assert.equal(adapter.closed, true);
  const loaded: SchemaSnapshot = JSON.parse(fs.readFileSync(snapshotFile, 'utf8'));
  assert.equal(loaded.tables['public.orders']?.rowEstimate, 2_400_000);
  assert.equal(loaded.roundTrip?.runs, 20);
});

test('a failed close keeps inspection results and reports no driver secrets', async () => {
  const adapter = createRecordingAdapter({ responses: postgresResponses() });
  adapter.close = async () => {
    throw new Error(sentinelUrl);
  };
  const { code, stdout, stderr } = await runDb(['--json'], { connect: async () => adapter });
  assert.equal(code, 1);
  const report = JSON.parse(stdout);
  assert.ok(report.findings.length);
  assert.match(report.notes.join(' '), /could not confirm connection closure/);
  assert.equal(adapter.destroyed, true);
  assertNoSentinels(stdout, stderr);
});

test('two statements on the same line keep separate findings for the same index suggestion', async (context) => {
  const queries = path.join(temporaryDirectory(context), 'queries.sql');
  const first = 'SELECT * FROM orders WHERE customer_id = 1;';
  fs.writeFileSync(queries, first + ' SELECT * FROM orders WHERE customer_id = 2;');
  const { code, stdout, stderr } = await runDb(['--json', '--queries', queries]);
  assert.equal(code, 1, stderr);
  const { findings }: { findings: Finding[] } = JSON.parse(stdout);
  const statements = findings.filter((finding) => finding.file === queries && finding.ruleId === 'db-missing-index');
  assert.deepEqual(
    statements.map(({ line, column }) => [line, column]),
    [
      [1, 1],
      [1, first.length + 2],
    ],
  );
  assert.ok(statements.every((statement) => statement.id));
  assert.notEqual(statements[0].id, statements[1].id);
});

test('JSON output, --ignore and the contextual count', async () => {
  const { code, stdout } = await runDb([
    '--json',
    '--ignore',
    'db-missing-index',
    '--ignore',
    'db-unindexed-foreign-key',
  ]);
  assert.equal(code, 0);
  const result = JSON.parse(stdout);
  assert.deepEqual(result.findings, []);
  assert.equal(result.engine, 'postgres');
  assert.equal(result.roundTrip.kind, 'measured');
});

test('missing extensions become notes, and no millisecond impact is printed without a measurement', async () => {
  const { code, stdout } = await runDb([], { responses: postgresResponses({ extensions: ['plpgsql'] }) });
  assert.equal(code, 1);
  assert.match(stdout, /^Note: HypoPG is not installed/m);
  assert.match(stdout, /^Note: pg_stat_statements is not installed/m);
  assert.ok(!/Impact:/.test(stdout));
});

test('MySQL reports expensive filesort and temporary-table findings at the query location', async (t) => {
  const queries = path.join(temporaryDirectory(t), 'queries.sql');
  const cases = [
    {
      sql: 'SELECT id FROM orders ORDER BY status',
      operator: 'ordering_operation',
      using_filesort: true,
      rows: 50_000,
    },
    {
      sql: 'SELECT DISTINCT status FROM orders',
      operator: 'duplicates_removal',
      using_temporary_table: true,
      rows: 50_000,
    },
    {
      sql: 'SELECT id FROM orders WHERE customer_id = 1 ORDER BY status',
      operator: 'ordering_operation',
      using_filesort: true,
      rows: 12,
    },
    {
      sql: 'SELECT id FROM orders ORDER BY id',
      operator: 'ordering_operation',
      using_filesort: false,
      rows: 50_000,
    },
    { sql: 'SELECT status FROM orders ORDER BY status', operator: 'ordering_operation', using_filesort: true },
  ];
  fs.writeFileSync(queries, '\n' + cases.map(({ sql }) => `  ${sql};\n`).join(''));

  const { code, stdout, stderr, adapter } = await runDb(['--json', '--queries', queries], {
    env: { DATABASE_URL: 'mysql://user:password@localhost/shop' },
    adapterEngine: 'mysql',
    responses: {
      serverInfo: [{ version: '8.4.0', database_name: 'shop' }],
      explain: (_params, text) => {
        const example = cases.find(({ sql }) => text === mysqlCatalog.explainPrefix + sql);
        assert.ok(example);
        const { operator, rows, using_filesort, using_temporary_table } = example;
        const table = { table_name: 'orders', access_type: 'index', rows_produced_per_join: rows };
        return [
          {
            EXPLAIN: JSON.stringify({ query_block: { [operator]: { table, using_filesort, using_temporary_table } } }),
          },
        ];
      },
    },
  });
  assert.equal(code, 1, stderr);
  assert.equal(adapter.sent.filter(({ text }) => text.startsWith(mysqlCatalog.explainPrefix)).length, cases.length);
  const { findings }: { findings: DbFinding[] } = JSON.parse(stdout);
  const planFindings = findings.filter(({ ruleId }) => ruleId === 'db-slow-query-plan');
  assert.deepEqual(
    planFindings.map(({ file, line, column }) => ({ file, line, column })),
    [
      { file: queries, line: 2, column: 3 },
      { file: queries, line: 3, column: 3 },
    ],
  );
  assert.match(planFindings[0].message, /filesort.*50,000 rows/);
  assert.match(planFindings[1].message, /temporary table.*50,000 rows/);
});

test('I5: connection failures never print the URL, user, password or host', async () => {
  const failures = [
    Object.assign(new Error(`connect ECONNREFUSED 10.9.8.7:5999`), { code: 'ECONNREFUSED', address: '10.9.8.7' }),
    Object.assign(new Error(`password authentication failed for user "${sentinel.user}"`), { code: '28P01' }),
    Object.assign(new Error(`getaddrinfo ENOTFOUND ${sentinel.host}`), { code: 'ENOTFOUND', hostname: sentinel.host }),
    Object.assign(new Error(`could not connect to ${sentinelUrl}`), { client: { password: sentinel.password } }),
  ];
  for (const env of [{ DATABASE_URL: sentinelUrl }, discreteEnv]) {
    for (const failure of failures) {
      failure.stack = `Error: ${sentinelUrl}\n    at connect (${sentinel.host})`;
      for (const json of [false, true]) {
        const { code, stdout, stderr } = await runDb(json ? ['--json'] : [], {
          env,
          connect: async () => {
            throw failure;
          },
        });
        assert.equal(code, 2);
        assert.match(stderr, /^db failed: /);
        assertNoSentinels(stdout, stderr);
      }
    }
  }
});

test('I5: errors raised after connecting are redacted too', async () => {
  const responses = {
    ...postgresResponses(),
    tables: () => {
      throw Object.assign(new Error(`permission denied for ${sentinel.user} on ${sentinel.host}`), { code: '42501' });
    },
  };
  const { code, stderr, adapter } = await runDb([], { env: discreteEnv, responses });
  assert.equal(code, 2);
  assert.match(stderr, /42501: permission denied for \[redacted\] on \[redacted\]/);
  assertNoSentinels(stderr);
  assert.equal(unbalancedTransactions(adapter.sent), false);
  assert.equal(adapter.destroyed, true);
});

test('a missing project driver is exit 2 with the install hint', async () => {
  const stderr: string[] = [];
  const code = await run([], {
    env: { DATABASE_URL: sentinelUrl },
    stdout: () => {},
    stderr: (line: string) => stderr.push(line),
    loadDriver: () => {
      throw new DbUsageError(
        "`pg` is not installed in this project. `db` uses the project's own driver; install it there or run from the project root.",
      );
    },
  });
  assert.equal(code, 2);
  assert.match(stderr.join('\n'), /`pg` is not installed in this project/);
});

test('--measure refusals happen before connecting', async (t) => {
  const queries = path.join(temporaryDirectory(t), 'queries.sql');
  fs.writeFileSync(queries, 'SELECT * FROM orders WHERE customer_id = 7;\n');
  const cases: MeasureRefusalCase[] = [
    { argv: ['--measure'], pattern: /--measure needs --queries/ },
    { argv: ['--measure', '--queries', queries], pattern: /--i-understand-this-locks-tables/ },
    {
      argv: ['--measure', '--i-understand-this-locks-tables', '--queries', queries, '--url-env', 'PROD_DATABASE_URL'],
      env: { PROD_DATABASE_URL: sentinelUrl },
      pattern: /`PROD_DATABASE_URL`, whose name looks like production/,
    },
    {
      argv: ['--measure', '--i-understand-this-locks-tables', '--queries', queries],
      env: { DATABASE_URL: 'postgres://u:p@h/shop_prod' },
      pattern: /database whose name looks like production/,
    },
    {
      argv: ['--measure', '--i-understand-this-locks-tables', '--queries', queries],
      env: { DATABASE_URL: 'mysql://u:p@h/shop' },
      pattern: /PostgreSQL only/,
    },
  ];
  for (const { argv, env, pattern } of cases) {
    const result = await runDb(argv, env ? { env } : {});
    assert.equal(result.code, 2, argv.join(' '));
    assert.match(result.stderr, pattern);
    assert.equal(result.connected(), 0);
  }
});

test('--measure refuses replicas and production databases reported by the server', async (t) => {
  const queries = path.join(temporaryDirectory(t), 'queries.sql');
  fs.writeFileSync(queries, 'SELECT * FROM orders WHERE customer_id = 7;\n');
  const argv = ['--measure', '--i-understand-this-locks-tables', '--queries', queries];
  const refusals: [Partial<ServerInfoRow>, RegExp][] = [
    [{ in_recovery: true }, /replica/],
    [{ database_name: 'production_copy' }, /production/],
  ];
  for (const [serverInfo, pattern] of refusals) {
    const { code, stderr, adapter } = await runDb(argv, { responses: postgresResponses({ serverInfo }) });
    assert.equal(code, 2);
    assert.match(stderr, pattern);
    assert.ok(adapter.sent.every(({ text }) => !text.startsWith('CREATE') && !text.includes('READ WRITE')));
  }
});

test('--measure times the query before and after and reports a measured Impact', async (t) => {
  const queries = path.join(temporaryDirectory(t), 'queries[orders]+.sql');
  fs.writeFileSync(queries, '-- hot path\nSELECT * FROM orders WHERE customer_id = 7;\nDELETE FROM orders;\n');
  const responses = postgresResponses({ extensions: ['plpgsql'] });
  let indexBuilt = false;
  responses.explain = (params: readonly unknown[] | undefined, text: string) => {
    if (text.startsWith('EXPLAIN (ANALYZE')) {
      const plan = indexBuilt ? indexScan : seqScan;
      return [
        {
          'QUERY PLAN': [
            {
              ...plan[0],
              Plan: { ...plan[0].Plan, 'Actual Rows': 3, 'Actual Loops': 1 },
              'Execution Time': indexBuilt ? 0.4 : 40,
            },
          ],
        },
      ];
    }
    return [{ 'QUERY PLAN': [{ Plan: { ...seqScan[0].Plan, Filter: '(customer_id = 7)' } }] }];
  };
  responses['BEGIN TRANSACTION READ WRITE'] = () => {
    indexBuilt = true;
    return [];
  };
  responses.ROLLBACK = () => {
    indexBuilt = false;
    return [];
  };
  const result = await runDb(['--measure', '--i-understand-this-locks-tables', '--queries', queries, '--runs', '3'], {
    responses,
  });
  assert.equal(result.code, 1, result.stderr);
  assert.match(result.stderr, /SHARE lock on `public\.orders` that blocks writes/);
  assert.match(
    result.stdout,
    new RegExp(
      `^${queries.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&')}:2:1 \\[db-missing-index #[0-9a-f]{12}\\] This query plans`,
      'm',
    ),
  );
  assert.match(
    result.stdout,
    /^ {2}Impact: 40 ms measured -> 0\.4 ms measured; method: median of 3 EXPLAIN ANALYZE runs, index built inside a rolled-back transaction\.$/m,
  );
  assert.match(result.stdout, /^ {2}Measured: rows examined/m);
  assert.match(result.stdout, /:3 is not a SELECT and was skipped/);
  assert.deepEqual(await disallowedPostgresStatements(result.adapter.sent, { allowMeasure: true }), []);
  assert.equal(unbalancedTransactions(result.adapter.sent), false);
  assert.ok(result.adapter.sent.some(({ text }) => text.includes('pg_class WHERE relkind')));
});

test('an unreadable --env-file is a usage error that names no values', async () => {
  const { code, stderr, connected } = await runDb(['--env-file', 'missing.env'], { env: {} });
  assert.equal(code, 2);
  assert.equal(stderr, 'Could not read the --env-file.');
  assert.equal(connected(), 0);
});

test('a failed --measure step keeps the findings, notes the failure and measures nothing more', async (t) => {
  const firstIndex = indexDefinition({
    schema: 'public',
    table: 'orders',
    columns: ['customer_id'],
    name: createIndexNamer()(),
  });
  for (const failingStatement of [measureControl.localLockTimeout, firstIndex]) {
    const queries = path.join(temporaryDirectory(t), 'queries.sql');
    fs.writeFileSync(
      queries,
      'SELECT * FROM orders WHERE customer_id = 7;\nSELECT * FROM orders WHERE customer_id = 8;\n',
    );
    const responses = postgresResponses({ extensions: ['plpgsql'] });
    responses.explain = (params: readonly unknown[] | undefined, text: string) => {
      if (text.startsWith('EXPLAIN (ANALYZE')) {
        const plan = { ...seqScan[0].Plan, 'Actual Rows': 3, 'Actual Loops': 1 };
        return [{ 'QUERY PLAN': [{ ...seqScan[0], Plan: plan, 'Execution Time': 40 }] }];
      }
      return [{ 'QUERY PLAN': [{ Plan: { ...seqScan[0].Plan, Filter: '(customer_id = 7)' } }] }];
    };
    responses[failingStatement] = () => {
      throw Object.assign(new Error('canceling statement due to lock timeout'), { code: '55P03' });
    };
    const result = await runDb(['--measure', '--i-understand-this-locks-tables', '--queries', queries], {
      responses,
    });
    const sent = result.adapter.sent.map(({ text }) => text);
    assert.equal(result.code, 1, failingStatement + '\n' + result.stderr);
    assert.equal(result.stdout.match(/\[db-slow-query-plan #/g)?.length, 2, result.stdout);
    assert.match(
      result.stdout + result.stderr,
      /Measuring stopped at .*queries\.sql:1 \(.*lock timeout.*\); the remaining/,
    );
    assert.equal(sent.filter((text) => text === measureControl.begin).length, 1);
    assert.ok(sent.includes('EXPLAIN (FORMAT JSON) SELECT * FROM orders WHERE customer_id = 8'), failingStatement);
    assert.ok(
      sent.some((text) => text.includes('pg_class WHERE relkind')),
      failingStatement,
    );
    assert.equal(unbalancedTransactions(result.adapter.sent), false);
    assert.equal(result.adapter.destroyed, false);
  }
});

// The engine reads many statements per request: one it cannot read must cost only itself.
test('statements the parser cannot read are skipped without costing their neighbours', async (context) => {
  const tooDeep = [
    'SELECT ' + '('.repeat(20_000) + '1' + ')'.repeat(20_000),
    'SELECT 1' + ' + 1'.repeat(20_000),
    'SELECT 1' + ' UNION SELECT 1'.repeat(20_000),
  ];
  const unreadable = [...tooDeep, 'SELECT 1\u0000'];
  const readable = ['SELECT * FROM orders WHERE id = 1', "SELECT '\ud800', '" + 'x'.repeat(3_000_000) + "'"];
  const queries = path.join(temporaryDirectory(context), 'queries.sql');
  fs.writeFileSync(queries, [readable[0], ...unreadable, 'SELECT 2'].join(';\n') + ';');
  const topStatements = [readable[0], ...unreadable, readable[1]].map((query, position) => ({
    query_id: String(position),
    query,
    calls: '10',
    total_exec_time: 400,
    mean_exec_time: 40,
  }));
  const { code, stdout, stderr, adapter } = await runDb(['--json', '--queries', queries], {
    responses: { ...postgresResponses(), topStatements },
  });
  assert.equal(code, 1, stderr);
  const { notes }: { notes: string[] } = JSON.parse(stdout);
  assert.ok(
    notes.includes(
      `${unreadable.length} statement(s) from pg_stat_statements could not be explained and were skipped.`,
    ),
  );
  for (let line = 2; line < 2 + unreadable.length; line++) {
    assert.ok(notes.includes(`${queries}:${line} does not parse and was skipped.`), `line ${line}`);
  }
  const explained = adapter.sent.map(({ text }) => text).filter((text) => text.startsWith('EXPLAIN'));
  for (const sql of [...readable, 'SELECT 2']) assert.ok(explained.some((text) => text.endsWith(sql)));
  assert.ok(explained.every((text) => !unreadable.some((sql) => text.endsWith(sql))));
  assert.deepEqual(await disallowedPostgresStatements(adapter.sent), []);
});
